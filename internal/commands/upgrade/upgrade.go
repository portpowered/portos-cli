// Package upgrade implements `port upgrade` and the notice that a newer release exists.
package upgrade

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"runtime"
	"time"

	"github.com/portpowered/portos-cli/internal/config"
	"github.com/portpowered/portos-cli/internal/exitcode"
	"github.com/portpowered/portos-cli/internal/host"
	"github.com/portpowered/portos-cli/internal/hostclient"
	"github.com/portpowered/portos-cli/internal/output"
	"github.com/portpowered/portos-cli/internal/upgrade"
)

// holdCountTimeout keeps a session host that does not answer from holding up the upgrade.
const holdCountTimeout = 2 * time.Second

// releaseFinder looks releases up.
type releaseFinder interface {
	upgrade.LatestFinder
	// Confirm fails with upgrade.ErrNoRelease for a version that was never released.
	Confirm(ctx context.Context, version upgrade.Version) error
}

var _ releaseFinder = (*upgrade.Releases)(nil)

// swapper replaces the binary at path with that of a release.
type swapper interface {
	Swap(ctx context.Context, path string, version upgrade.Version) error
}

var _ swapper = (*upgrade.Swapper)(nil)

// UpgradeCommand handles `port upgrade`.
type UpgradeCommand struct {
	formatter output.Formatter
	releases  releaseFinder
	swapper   swapper
	install   func(stamped string) (upgrade.Install, error)
	// openHolds counts the holds of a running session host, which keeps its old version.
	openHolds func(ctx context.Context) int
}

// NewUpgradeCommand creates the upgrade command.
func NewUpgradeCommand(formatter output.Formatter, client *http.Client, configProvider *config.ManagerProvider) *UpgradeCommand {
	releases := upgrade.NewReleases(client)
	return &UpgradeCommand{
		formatter: formatter,
		releases:  releases,
		swapper:   upgrade.NewSwapper(releases),
		install:   upgrade.CurrentInstall,
		openHolds: func(ctx context.Context) int { return countHolds(ctx, configProvider) },
	}
}

func countHolds(ctx context.Context, configProvider *config.ManagerProvider) int {
	ctx, cancel := context.WithTimeout(ctx, holdCountTimeout)
	defer cancel()
	manager, err := configProvider.GetManager()
	if err != nil {
		return 0
	}
	client, err := hostclient.Dial(ctx, manager.ConfigDir())
	if err != nil {
		return 0
	}
	holds, err := client.ListHolds(ctx)
	if err != nil {
		return 0
	}
	open := 0
	for _, hold := range holds {
		if hold.State != host.StateEnded {
			open++
		}
	}
	return open
}

// Params are the parameters of `port upgrade`.
type Params struct {
	// Current is the version the running binary was built as.
	Current string
	// Target is the release to install; empty is the latest.
	Target string
	// Check only reports.
	Check bool
}

// Result is what `port upgrade --json` prints. CurrentVersion is the version before the upgrade, and is
// empty for a development build. TargetVersion is the latest release unless the user named one.
type Result struct {
	CurrentVersion  string         `json:"currentVersion"`
	TargetVersion   string         `json:"targetVersion"`
	UpdateAvailable bool           `json:"updateAvailable"`
	Upgraded        bool           `json:"upgraded"`
	InstallMethod   upgrade.Method `json:"installMethod"`
	Path            string         `json:"path"`
	// Command moves this install to TargetVersion. It is empty when there is nothing to do.
	Command string `json:"command,omitempty"`
}

// Run checks for a release and, unless params.Check is set, swaps it in for the running binary.
func (c *UpgradeCommand) Run(ctx context.Context, params Params) error {
	var named upgrade.Version
	if params.Target != "" {
		version, ok := upgrade.ParseVersion(params.Target)
		if !ok {
			return exitcode.NewInvalidArgument(fmt.Errorf("%q is not a release version; write it like v0.1.29", params.Target))
		}
		named = version
	}
	install, err := c.install(params.Current)
	if err != nil {
		return err
	}
	target := named
	if target.IsZero() {
		if target, err = c.releases.Latest(ctx); err != nil {
			return err
		}
	} else if params.Check {
		if err := c.releases.Confirm(ctx, target); err != nil {
			return lookupError(err)
		}
	}
	result := Result{
		CurrentVersion: install.Version.String(),
		TargetVersion:  target.String(),
		// A version the user names may be older; the latest is only ever a step up.
		UpdateAvailable: needed(install.Version, target, !named.IsZero()),
		InstallMethod:   install.Method,
		Path:            install.Path,
	}
	if result.UpdateAvailable {
		result.Command = install.Command(named)
	}
	if params.Check || (!result.UpdateAvailable && install.Method != upgrade.MethodDevelopment) {
		return c.print(result, checkText(result))
	}
	if install.Method != upgrade.MethodBinary {
		return managedError(install, target, result.Command)
	}
	return c.swap(ctx, install, target, params.Target, result)
}

func needed(current, target upgrade.Version, named bool) bool {
	if current.IsZero() {
		return false
	}
	if named {
		return target.Compare(current) != 0
	}
	return target.Compare(current) > 0
}

func (c *UpgradeCommand) swap(ctx context.Context, install upgrade.Install, target upgrade.Version, named string, result Result) error {
	holds := c.openHolds(ctx)
	if err := c.swapper.Swap(ctx, install.Path, target); err != nil {
		return swapError(err, install, named)
	}
	result.Upgraded, result.UpdateAvailable, result.Command = true, false, ""
	text := fmt.Sprintf("Replaced port %s with %s at %s", install.Version, target, install.Path)
	if holds > 0 {
		text += fmt.Sprintf("\nOpen session holds: %d. They keep running on %s until you release them.", holds, install.Version)
	}
	return c.print(result, text)
}

func (c *UpgradeCommand) print(result Result, text string) error {
	if c.formatter.IsJSON() {
		return c.formatter.Print(result)
	}
	return c.formatter.Print(text)
}

func checkText(result Result) string {
	switch {
	case result.InstallMethod == upgrade.MethodDevelopment:
		return fmt.Sprintf("This is a development build of port. The release is %s.", result.TargetVersion)
	case result.UpdateAvailable:
		return fmt.Sprintf("port %s is available (you have %s). To install it, run: %s", result.TargetVersion, result.CurrentVersion, result.Command)
	default:
		return fmt.Sprintf("port %s is up to date", result.CurrentVersion)
	}
}

// managedError says who replaces a binary that port did not install by itself.
func managedError(install upgrade.Install, target upgrade.Version, command string) error {
	switch install.Method {
	case upgrade.MethodPackage:
		return fmt.Errorf("a package manager installed this copy of port, so it has to install %s. Run: %s", target, command)
	case upgrade.MethodGo:
		return fmt.Errorf("go install built this copy of port. To move to %s, run: %s", target, command)
	default:
		return errors.New("this is a development build of port, which has no release to upgrade from. Build it again, or install a release")
	}
}

// lookupError marks a version that was never released as a wrong argument.
func lookupError(err error) error {
	if errors.Is(err, upgrade.ErrNoRelease) {
		return exitcode.NewInvalidArgument(err)
	}
	return err
}

func swapError(err error, install upgrade.Install, named string) error {
	if errors.Is(err, upgrade.ErrNoRelease) {
		return lookupError(err)
	}
	if !errors.Is(err, fs.ErrPermission) {
		return fmt.Errorf("port was not changed: %w", err)
	}
	if runtime.GOOS == "windows" {
		return fmt.Errorf("port was not changed: %s needs administrator rights. Run port upgrade again from a terminal opened as administrator", install.Path)
	}
	command := fmt.Sprintf("sudo %q upgrade", install.Path)
	if named != "" {
		command += " " + named
	}
	return fmt.Errorf("port was not changed: %s needs administrator rights. Run: %s", install.Path, command)
}

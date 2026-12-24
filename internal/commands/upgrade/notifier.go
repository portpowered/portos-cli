package upgrade

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/portpowered/portos-cli/internal/config"
	"github.com/portpowered/portos-cli/internal/output"
	"github.com/portpowered/portos-cli/internal/upgrade"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// Notifier tells a person at a terminal, after a command, that a newer release exists.
type Notifier struct {
	formatter      output.Formatter
	writer         output.Writer
	configProvider *config.ManagerProvider
	releases       upgrade.LatestFinder
	install        func(stamped string) (upgrade.Install, error)
	isTerminal     func(w io.Writer) bool
	now            func() time.Time
}

// NewNotifier creates the notifier.
func NewNotifier(formatter output.Formatter, writer output.Writer, client *http.Client, configProvider *config.ManagerProvider) *Notifier {
	return &Notifier{
		formatter:      formatter,
		writer:         writer,
		configProvider: configProvider,
		releases:       upgrade.NewReleases(client),
		install:        upgrade.CurrentInstall,
		isTerminal:     isTerminal,
		now:            time.Now,
	}
}

func isTerminal(w io.Writer) bool {
	file, ok := w.(*os.File)
	return ok && term.IsTerminal(int(file.Fd()))
}

// Notify prints at most one line to stderr, after ran's own output. It keeps every failure to itself: the
// command that ran is what the user asked for.
func (n *Notifier) Notify(ctx context.Context, ran *cobra.Command) {
	if ctx.Err() != nil || !n.wanted(ran) {
		return
	}
	manager, err := n.configProvider.GetManager()
	if err != nil {
		return
	}
	install, err := n.install(ran.Root().Version)
	if err != nil {
		return
	}
	if line := upgrade.Notice(ctx, n.releases, install, manager.ConfigDir(), n.now()); line != "" {
		_, _ = fmt.Fprintln(n.writer.Stderr(), line)
	}
}

// wanted leaves out scripts, CI, the output modes that programs read, `port upgrade` itself and the
// hidden commands, such as the session host.
func (n *Notifier) wanted(ran *cobra.Command) bool {
	if n.formatter.IsJSON() || n.formatter.IsQuiet() || os.Getenv(config.EnvNoUpdateCheck) != "" || os.Getenv("CI") != "" {
		return false
	}
	if ran.Name() == "upgrade" || strings.HasPrefix(ran.Name(), "__") {
		return false
	}
	return n.isTerminal(n.writer.Stdout()) && n.isTerminal(n.writer.Stderr())
}

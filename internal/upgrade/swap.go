package upgrade

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

const (
	// startTimeout is how long the new binary may take to print its version.
	startTimeout = 30 * time.Second
	// replacedPattern names the copies that Windows leaves beside the binary, after the binary's own name.
	replacedPattern = ".*.old"
)

// Downloader writes the checked binary of a release to out.
type Downloader interface {
	Download(ctx context.Context, version Version, out io.Writer) error
}

var _ Downloader = (*Releases)(nil)

// Swapper replaces a port binary with that of another release.
type Swapper struct {
	downloads Downloader
	// goos selects how a running file is replaced.
	goos string
	// start runs a binary with --version and returns what it prints.
	start func(ctx context.Context, path string) (string, error)
}

// NewSwapper returns a Swapper for the running system.
func NewSwapper(downloads Downloader) *Swapper {
	return &Swapper{downloads: downloads, goos: runtime.GOOS, start: printVersion}
}

// Swap puts the binary of version in place of the file at path. The new file is downloaded beside the old
// one, checked and started first, so any failure leaves the old file as it was.
func (s *Swapper) Swap(ctx context.Context, path string, version Version) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if s.goos == windows {
		removeReplaced(path)
	}
	next, err := s.fetch(ctx, filepath.Dir(path), version, info.Mode().Perm())
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(next) }() // gone already once it is swapped in
	if err := s.check(ctx, next, version); err != nil {
		return err
	}
	if s.goos == windows {
		return replaceRunning(path, next)
	}
	return os.Rename(next, path)
}

// fetch downloads the binary into a new file in dir and returns its path.
func (s *Swapper) fetch(ctx context.Context, dir string, version Version, mode os.FileMode) (path string, err error) {
	// Windows runs only files that end in .exe.
	file, err := os.CreateTemp(dir, ".port-upgrade-*.exe")
	if err != nil {
		return "", err
	}
	defer func() {
		err = errors.Join(err, file.Close())
		if err != nil {
			_ = os.Remove(file.Name())
		}
	}()
	if err := s.downloads.Download(ctx, version, file); err != nil {
		return "", err
	}
	if err := file.Chmod(mode); err != nil && s.goos != windows {
		return "", err
	}
	return file.Name(), file.Sync()
}

func (s *Swapper) check(ctx context.Context, path string, version Version) error {
	ctx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	printed, err := s.start(ctx, path)
	if err != nil {
		return fmt.Errorf("the downloaded %s does not start on this system: %w", version, err)
	}
	if !slices.Contains(strings.Fields(printed), version.String()) {
		return fmt.Errorf("the downloaded %s says it is %q", version, strings.TrimSpace(printed))
	}
	return nil
}

func printVersion(ctx context.Context, path string) (string, error) {
	out, err := exec.CommandContext(ctx, path, "--version").Output()
	return string(out), err
}

// replaceRunning swaps next in on Windows, which lets a running program be renamed but not overwritten.
// The old file stays beside it until a later upgrade, since it cannot be deleted while it runs.
func replaceRunning(path, next string) error {
	old := fmt.Sprintf("%s.%d.old", path, os.Getpid())
	if err := os.Rename(path, old); err != nil {
		return err
	}
	if err := os.Rename(next, path); err != nil {
		if restoreErr := os.Rename(old, path); restoreErr != nil {
			return fmt.Errorf("%w; the old version could not be put back, rename %s to %s: %w", err, old, path, restoreErr)
		}
		return err
	}
	return nil
}

// removeReplaced deletes the files earlier upgrades left. One that still runs, such as a session host's,
// cannot be deleted yet and waits for the next upgrade.
func removeReplaced(path string) {
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		return
	}
	for _, entry := range entries {
		if rest, ok := strings.CutPrefix(entry.Name(), filepath.Base(path)); ok {
			if matched, _ := filepath.Match(replacedPattern, rest); matched {
				_ = os.Remove(filepath.Join(filepath.Dir(path), entry.Name()))
			}
		}
	}
}

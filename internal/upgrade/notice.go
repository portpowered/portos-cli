package upgrade

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const (
	noticeInterval = 24 * time.Hour
	noticeTimeout  = time.Second
	// noticeFile is empty; its modification time is when the last check ran.
	noticeFile = "update-check"
)

// LatestFinder looks up the newest release.
type LatestFinder interface {
	Latest(ctx context.Context) (Version, error)
}

var _ LatestFinder = (*Releases)(nil)

// Notice returns a line saying that a newer release exists, or "" when there is nothing to say. It looks
// at most once a day for each config directory and gives up after a second. It never creates configDir, and
// where it cannot record the check it does not look at all.
func Notice(ctx context.Context, releases LatestFinder, install Install, configDir string, now time.Time) string {
	if install.Version.IsZero() || !claimCheck(filepath.Join(configDir, noticeFile), now) {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, noticeTimeout)
	defer cancel()
	latest, err := releases.Latest(ctx)
	if err != nil || latest.Compare(install.Version) <= 0 {
		return ""
	}
	return fmt.Sprintf("port %s is available (you have %s). To upgrade, run: %s", latest, install.Version, install.Command(Version{}))
}

// claimCheck reports whether a check is due, and records it before it runs so that a failing one also
// waits a day.
func claimCheck(path string, now time.Time) bool {
	if info, err := os.Stat(path); err == nil {
		if age := now.Sub(info.ModTime()); age >= 0 && age < noticeInterval {
			return false
		}
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		return false
	}
	return os.Chtimes(path, now, now) == nil
}

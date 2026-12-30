package flows

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/portpowered/portos-cli/internal/exitcode"
)

var isoPattern = regexp.MustCompile(`^P(?:(\d+)D)?(?:T(?:(\d+)H)?(?:(\d+)M)?(?:(\d+)S)?)?$`)

// parseISODuration reads a duration in whole days, hours, minutes and seconds, such as PT5M.
func parseISODuration(value string) (time.Duration, error) {
	parts := isoPattern.FindStringSubmatch(value)
	if parts == nil || value == "P" || strings.HasSuffix(value, "T") {
		return 0, fmt.Errorf("%q is not a duration", value)
	}
	var total time.Duration
	for i, unit := range []time.Duration{24 * time.Hour, time.Hour, time.Minute, time.Second} {
		if parts[i+1] == "" {
			continue
		}
		count, err := strconv.ParseInt(parts[i+1], 10, 32)
		if err != nil {
			return 0, err
		}
		total += time.Duration(count) * unit
	}
	return total, nil
}

// isoDuration writes 3m as PT3M.
func isoDuration(d time.Duration) string { return "PT" + strings.ToUpper(shortDuration(d)) }

// shortDuration writes 3m, and not 3m0s.
func shortDuration(d time.Duration) string {
	text := d.String()
	if strings.HasSuffix(text, "m0s") {
		text = strings.TrimSuffix(text, "0s")
	}
	if strings.HasSuffix(text, "h0m") {
		text = strings.TrimSuffix(text, "0m")
	}
	return text
}

// durationFlag reads a flag such as 3m or 24h.
func durationFlag(name, value string, least time.Duration) (time.Duration, error) {
	d, err := time.ParseDuration(value)
	if err != nil || d < least || d%time.Second != 0 {
		return 0, exitcode.NewInvalidArgument(fmt.Errorf("--%s must be a duration in whole seconds, such as 90s, 3m or 24h, not %q", name, value))
	}
	return d, nil
}

// computerTimezone returns the IANA name of this computer's time zone, which Go itself doesn't tell.
func computerTimezone() (string, error) {
	if name, set := os.LookupEnv("TZ"); set {
		if name = strings.TrimPrefix(name, ":"); name == "" {
			return "UTC", nil
		}
		if !strings.HasPrefix(name, "/") {
			return name, nil
		}
	}
	if target, err := os.Readlink("/etc/localtime"); err == nil {
		if _, name, found := strings.Cut(target, "zoneinfo/"); found {
			return name, nil
		}
	}
	if name, err := os.ReadFile("/etc/timezone"); err == nil && strings.TrimSpace(string(name)) != "" {
		return strings.TrimSpace(string(name)), nil
	}
	return "", exitcode.NewInvalidArgument(errors.New("this computer's time zone has no name that Port OS knows. Add --timezone, such as --timezone America/Los_Angeles"))
}

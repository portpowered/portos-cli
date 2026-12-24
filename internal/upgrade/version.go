// Package upgrade finds newer releases of the port binary and swaps one in for the running file.
package upgrade

import (
	"cmp"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var releaseVersion = regexp.MustCompile(`^v?(\d{1,9})\.(\d{1,9})\.(\d{1,9})$`)

// Version is a release version, such as v0.1.29. Its zero value is no version.
type Version struct {
	major, minor, patch int
	set                 bool
}

// ParseVersion reads "0.1.29" or "v0.1.29". Anything else, such as "dev" or the git description of a
// local build, is not a release.
func ParseVersion(text string) (Version, bool) {
	match := releaseVersion.FindStringSubmatch(strings.TrimSpace(text))
	if match == nil {
		return Version{}, false
	}
	var parts [3]int
	for i := range parts {
		n, err := strconv.Atoi(match[i+1])
		if err != nil {
			return Version{}, false
		}
		parts[i] = n
	}
	return Version{major: parts[0], minor: parts[1], patch: parts[2], set: true}, true
}

// IsZero reports whether v names no version.
func (v Version) IsZero() bool { return !v.set }

// String is the release tag, with its v.
func (v Version) String() string {
	if !v.set {
		return ""
	}
	return fmt.Sprintf("v%d.%d.%d", v.major, v.minor, v.patch)
}

// Compare is negative when v is older than other, and positive when it is newer.
func (v Version) Compare(other Version) int {
	return cmp.Or(cmp.Compare(v.major, other.major), cmp.Compare(v.minor, other.minor), cmp.Compare(v.patch, other.patch))
}

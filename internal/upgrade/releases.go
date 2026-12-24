package upgrade

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"regexp"
	"runtime"
)

const (
	releasesURL   = "https://github.com/portpowered/portos-cli/releases"
	checksumsFile = "SHA256SUMS"

	maxChecksumsBytes = 64 << 10
	maxBinaryBytes    = 512 << 20
)

// ErrNoRelease means the version asked for was never released for this system.
var ErrNoRelease = errors.New("no such release")

var checksumLine = regexp.MustCompile(`^([0-9a-f]{64})\s+\*?(\S+)$`)

// Releases reads the public release downloads. It uses the download addresses, not the GitHub API, so it
// needs no token and has no API rate limit.
type Releases struct {
	client *http.Client
	asset  string
}

// NewReleases returns the releases for the running system.
func NewReleases(client *http.Client) *Releases {
	return &Releases{client: client, asset: assetName(runtime.GOOS, runtime.GOARCH)}
}

func assetName(goos, goarch string) string {
	name := "port-" + goos + "-" + goarch
	if goos == windows {
		name += ".exe"
	}
	return name
}

// Latest returns the newest release: the tag in the address that a latest-release download redirects to,
// such as /releases/download/v0.1.29/SHA256SUMS.
func (r *Releases) Latest(ctx context.Context) (Version, error) {
	client := *r.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := get(ctx, &client, releasesURL+"/latest/download/"+checksumsFile)
	if err != nil {
		return Version{}, fmt.Errorf("could not look up the latest release: %w", err)
	}
	defer resp.Body.Close()
	target, err := resp.Location()
	if err != nil {
		return Version{}, fmt.Errorf("could not look up the latest release: GitHub answered %s", resp.Status)
	}
	version, ok := ParseVersion(path.Base(path.Dir(target.Path)))
	if !ok {
		return Version{}, fmt.Errorf("could not look up the latest release: unexpected address %s", target.Redacted())
	}
	return version, nil
}

// Confirm fails with ErrNoRelease unless version was released for this system.
func (r *Releases) Confirm(ctx context.Context, version Version) error {
	_, err := r.checksum(ctx, version)
	return err
}

// Download writes the binary of a release to out and fails unless it matches the release's SHA256SUMS.
func (r *Releases) Download(ctx context.Context, version Version, out io.Writer) error {
	want, err := r.checksum(ctx, version)
	if err != nil {
		return err
	}
	resp, err := r.file(ctx, version, r.asset)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	hash := sha256.New()
	if _, err := io.Copy(io.MultiWriter(out, hash), io.LimitReader(resp.Body, maxBinaryBytes)); err != nil {
		return fmt.Errorf("could not download %s: %w", r.asset, err)
	}
	if got := hex.EncodeToString(hash.Sum(nil)); got != want {
		return fmt.Errorf("the downloaded %s %s does not match its published checksum", r.asset, version)
	}
	return nil
}

func (r *Releases) checksum(ctx context.Context, version Version) (string, error) {
	resp, err := r.file(ctx, version, checksumsFile)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	lines := bufio.NewScanner(io.LimitReader(resp.Body, maxChecksumsBytes))
	for lines.Scan() {
		if match := checksumLine.FindStringSubmatch(lines.Text()); match != nil && match[2] == r.asset {
			return match[1], nil
		}
	}
	if err := lines.Err(); err != nil {
		return "", fmt.Errorf("could not read the checksums of %s: %w", version, err)
	}
	return "", fmt.Errorf("%w: %s has no %s", ErrNoRelease, version, r.asset)
}

func (r *Releases) file(ctx context.Context, version Version, name string) (*http.Response, error) {
	resp, err := get(ctx, r.client, releasesURL+"/download/"+version.String()+"/"+name)
	if err != nil {
		return nil, fmt.Errorf("could not download %s: %w", name, err)
	}
	if resp.StatusCode == http.StatusOK {
		return resp, nil
	}
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("%w: %s", ErrNoRelease, version)
	}
	return nil, fmt.Errorf("could not download %s: GitHub answered %s", name, resp.Status)
}

func get(ctx context.Context, client *http.Client, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	return client.Do(req)
}

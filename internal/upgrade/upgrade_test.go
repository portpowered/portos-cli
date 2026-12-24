package upgrade

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func version(t *testing.T, text string) Version {
	t.Helper()
	v, ok := ParseVersion(text)
	if !ok {
		t.Fatalf("%q did not parse", text)
	}
	return v
}

func TestOnlyReleaseVersionsParse(t *testing.T) {
	if got := version(t, "0.1.29").String(); got != "v0.1.29" {
		t.Errorf("0.1.29 reads as %s", got)
	}
	for _, text := range []string{"", "dev", "v1.2", "v0.1.29-3-gabc123", "v0.1.29-dirty", "e3f6dbf6c", "../v1.2.3"} {
		if v, ok := ParseVersion(text); ok {
			t.Errorf("%q reads as the release %s", text, v)
		}
	}
	if version(t, "v0.1.9").Compare(version(t, "v0.1.10")) >= 0 {
		t.Error("v0.1.9 is not older than v0.1.10")
	}
}

func TestInstallIsRecognizedAndNamesItsUpgradeCommand(t *testing.T) {
	const npm = "/node_modules/@portpowered/cli-linux-x64/bin/port"
	for name, tc := range map[string]struct {
		path, stamped, module string
		method                Method
		latest, exact         string
	}{
		"downloaded":  {"/usr/local/bin/port", "v0.1.29", "v0.1.29", MethodBinary, "port upgrade", "port upgrade v0.1.28"},
		"npm":         {"/usr/lib" + npm, "v0.1.29", "", MethodPackage, "npm install -g @portpowered/cli@latest", "npm install -g @portpowered/cli@0.1.28"},
		"npx":         {"/home/a/.npm/_npx/1f" + npm, "v0.1.29", "", MethodPackage, "npx @portpowered/cli@latest", "npx @portpowered/cli@0.1.28"},
		"pnpm":        {"/home/a/.local/share/pnpm/global/5/.pnpm/x" + npm, "v0.1.29", "", MethodPackage, "pnpm add -g @portpowered/cli@latest", "pnpm add -g @portpowered/cli@0.1.28"},
		"bun":         {"/home/a/.bun/install/global" + npm, "v0.1.29", "", MethodPackage, "bun add -g @portpowered/cli@latest", "bun add -g @portpowered/cli@0.1.28"},
		"yarn":        {"/home/a/.config/yarn/global" + npm, "v0.1.29", "", MethodPackage, "yarn global add @portpowered/cli@latest", "yarn global add @portpowered/cli@0.1.28"},
		"go install":  {"/home/a/go/bin/port", "dev", "v0.1.29", MethodGo, "go install github.com/portpowered/portos-cli/cmd/port@latest", "go install github.com/portpowered/portos-cli/cmd/port@v0.1.28"},
		"local build": {"/src/cli/port", "v0.1.29-3-gabc123", "v0.1.29", MethodDevelopment, "", ""},
		"go run":      {"/tmp/port", "dev", "(devel)", MethodDevelopment, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			install := describeInstall(tc.path, tc.stamped, tc.module)
			if install.Method != tc.method {
				t.Errorf("method %s, want %s", install.Method, tc.method)
			}
			if install.Version.IsZero() != (tc.method == MethodDevelopment) {
				t.Errorf("version %q for %s", install.Version, install.Method)
			}
			if got := install.Command(Version{}); got != tc.latest {
				t.Errorf("latest: %q, want %q", got, tc.latest)
			}
			if got := install.Command(version(t, "v0.1.28")); got != tc.exact {
				t.Errorf("exact: %q, want %q", got, tc.exact)
			}
		})
	}
}

// github answers with the given files by address, and redirects the latest-release address to a tag.
type github struct {
	latest string
	files  map[string]string
	short  bool // cut every download off
}

func (g github) RoundTrip(req *http.Request) (*http.Response, error) {
	resp := &http.Response{StatusCode: http.StatusNotFound, Status: "404 Not Found", Header: http.Header{}, Body: http.NoBody, Request: req}
	path := strings.TrimPrefix(req.URL.String(), releasesURL)
	if path == "/latest/download/SHA256SUMS" && g.latest != "" {
		resp.StatusCode, resp.Status = http.StatusFound, "302 Found"
		resp.Header.Set("Location", releasesURL+"/download/"+g.latest+"/SHA256SUMS")
		return resp, nil
	}
	if body, ok := g.files[path]; ok {
		resp.StatusCode, resp.Status = http.StatusOK, "200 OK"
		var reader io.Reader = strings.NewReader(body)
		if g.short && !strings.HasSuffix(path, "SHA256SUMS") {
			reader = io.MultiReader(strings.NewReader(body[:len(body)/2]), failingReader{})
		}
		resp.Body = io.NopCloser(reader)
	}
	return resp, nil
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

const newBinary = "the v0.1.29 binary"

func publish(sum string) github {
	return github{latest: "v0.1.29", files: map[string]string{
		"/download/v0.1.29/port-linux-amd64": newBinary,
		"/download/v0.1.29/SHA256SUMS":       strings.Repeat("0", 64) + "  port-darwin-amd64\n" + sum + "  port-linux-amd64\n",
	}}
}

func sumOf(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func releases(g github) *Releases {
	return &Releases{client: &http.Client{Transport: g}, asset: assetName("linux", "amd64")}
}

func TestLatestIsTheTagGitHubRedirectsTo(t *testing.T) {
	got, err := releases(github{latest: "v0.1.29"}).Latest(t.Context())
	if err != nil || got.String() != "v0.1.29" {
		t.Errorf("latest = %s, %v", got, err)
	}
	for _, g := range []github{{}, {latest: "nightly"}} {
		if got, err := releases(g).Latest(t.Context()); err == nil {
			t.Errorf("latest of %+v = %s, want an error", g, got)
		}
	}
}

func startsAs(printed string, err error) func(context.Context, string) (string, error) {
	return func(context.Context, string) (string, error) { return printed, err }
}

func TestSwapReplacesTheBinaryOrLeavesItAsItWas(t *testing.T) {
	good := startsAs("port version v0.1.29\n", nil)
	cut := publish(sumOf(newBinary))
	cut.short = true
	for name, tc := range map[string]struct {
		github  github
		start   func(context.Context, string) (string, error)
		version string
		wantErr string
	}{
		"good release":     {github: publish(sumOf(newBinary)), start: good},
		"wrong checksum":   {github: publish(sumOf("something else")), start: good, wantErr: "does not match its published checksum"},
		"cut off":          {github: cut, start: good, wantErr: "unexpected EOF"},
		"does not start":   {github: publish(sumOf(newBinary)), start: startsAs("", errors.New("exec format error")), wantErr: "does not start on this system"},
		"another version":  {github: publish(sumOf(newBinary)), start: startsAs("port version v0.1.2\n", nil), wantErr: "says it is"},
		"unknown version":  {github: publish(sumOf(newBinary)), start: good, version: "v9.9.9", wantErr: "no such release: v9.9.9"},
		"no such platform": {github: github{files: map[string]string{"/download/v0.1.29/SHA256SUMS": ""}}, start: good, wantErr: "has no port-linux-amd64"},
	} {
		for _, goos := range []string{"linux", windows} {
			t.Run(name+" on "+goos, func(t *testing.T) {
				dir := t.TempDir()
				path := filepath.Join(dir, "port")
				if err := os.WriteFile(path, []byte("old"), 0o755); err != nil {
					t.Fatal(err)
				}
				target := "v0.1.29"
				if tc.version != "" {
					target = tc.version
				}
				swapper := &Swapper{downloads: releases(tc.github), goos: goos, start: tc.start}
				err := swapper.Swap(t.Context(), path, version(t, target))
				want, left := newBinary, 1
				if tc.wantErr != "" {
					want = "old"
					if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
						t.Errorf("error %v, want %q", err, tc.wantErr)
					}
				} else if err != nil {
					t.Fatal(err)
				} else if goos == windows {
					left = 2 // the renamed old file
				}
				wantFile(t, path, want)
				if entries, _ := os.ReadDir(dir); len(entries) != left {
					t.Errorf("%d files left beside the binary, want %d: %v", len(entries), left, entries)
				}
			})
		}
	}
}

func wantFile(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != want {
		t.Errorf("%s holds %q (%v), want %q", path, got, err, want)
	}
}

func TestReplaceRunningPutsTheOldFileBackWhenTheNewOneCannotMove(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "port.exe")
	if err := os.WriteFile(path, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := replaceRunning(path, filepath.Join(dir, "missing")); err == nil {
		t.Error("no error")
	}
	wantFile(t, path, "old")
}

func TestWindowsUpgradeDeletesOnlyTheFilesEarlierOnesLeft(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "port.exe")
	for _, name := range []string{"port.exe", "port.exe.41.old", "port.exe.old", "other.exe.41.old", "port.exe.config"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	removeReplaced(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 4 {
		t.Errorf("left %v, want everything but port.exe.41.old", entries)
	}
	if _, err := os.Stat(path + ".41.old"); !os.IsNotExist(err) {
		t.Errorf("port.exe.41.old is still there: %v", err)
	}
}

type countingFinder struct {
	latest Version
	err    error
	calls  int
}

func (f *countingFinder) Latest(context.Context) (Version, error) {
	f.calls++
	return f.latest, f.err
}

func TestNoticeLooksAtMostOnceADay(t *testing.T) {
	dir, start := t.TempDir(), time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	install := Install{Method: MethodBinary, Version: version(t, "v0.1.28")}
	finder := &countingFinder{latest: version(t, "v0.1.29")}
	notice := func(after time.Duration) string {
		return Notice(t.Context(), finder, install, dir, start.Add(after))
	}
	if got, want := notice(0), "port v0.1.29 is available (you have v0.1.28). To upgrade, run: port upgrade"; got != want {
		t.Errorf("notice %q, want %q", got, want)
	}
	if got := notice(23 * time.Hour); got != "" || finder.calls != 1 {
		t.Errorf("within a day: %q after %d lookups", got, finder.calls)
	}
	finder.err = errors.New("offline")
	if got := notice(25 * time.Hour); got != "" || finder.calls != 2 {
		t.Errorf("offline: %q after %d lookups", got, finder.calls)
	}
	if got := notice(26 * time.Hour); got != "" || finder.calls != 2 {
		t.Errorf("a failed lookup was repeated the same day: %q after %d lookups", got, finder.calls)
	}
}

func TestNoticeStaysQuiet(t *testing.T) {
	current := version(t, "v0.1.29")
	for name, tc := range map[string]struct {
		install Install
		dir     string
		calls   int
	}{
		"up to date":          {install: Install{Method: MethodBinary, Version: current}, dir: t.TempDir(), calls: 1},
		"development build":   {install: Install{Method: MethodDevelopment}, dir: t.TempDir()},
		"no config directory": {install: Install{Method: MethodBinary, Version: version(t, "v0.1.1")}, dir: filepath.Join(t.TempDir(), "none")},
	} {
		t.Run(name, func(t *testing.T) {
			finder := &countingFinder{latest: current}
			if got := Notice(t.Context(), finder, tc.install, tc.dir, time.Now()); got != "" || finder.calls != tc.calls {
				t.Errorf("notice %q after %d lookups, want none after %d", got, finder.calls, tc.calls)
			}
		})
	}
}

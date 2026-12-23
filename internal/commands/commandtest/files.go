package commandtest

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
)

// OggClip encodes seconds of a tone as Ogg/Opus with ffmpeg's default paging (many packets a page).
func OggClip(t *testing.T, seconds float64) []byte {
	t.Helper()
	NeedFFmpeg(t)
	path := filepath.Join(t.TempDir(), "clip.ogg")
	args := []string{"-hide_banner", "-loglevel", "error", "-y", "-f", "lavfi", "-i",
		"sine=frequency=440:sample_rate=48000:d=" + strconv.FormatFloat(seconds, 'f', -1, 64), "-ac", "2", "-c:a", "libopus", path}
	if out, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v\n%s", err, out)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func WriteFile(t *testing.T, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func NeedFFmpeg(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not on PATH; the muxed-file check needs it", tool)
		}
	}
}

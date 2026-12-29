package flags

import (
	"path/filepath"
	"testing"
)

func TestConfigDirExpandsHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for given, want := range map[string]string{
		"": "", "~": home, "~/.portos-events": filepath.Join(home, ".portos-events"),
		"~other/x": "~other/x", "dir/~": "dir/~",
		"~" + string(filepath.Separator) + "x": filepath.Join(home, "x"),
	} {
		if got := (&GlobalFlags{ConfigDirPath: given}).ConfigDir(); got != want {
			t.Errorf("%q: got %q, want %q", given, got, want)
		}
	}
}

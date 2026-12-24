package config

import (
	"os"
	"path/filepath"
	"testing"
)

// A second port process can read config.yaml while this one saves it, so the save replaces the file
// whole. A hard link to the old file shows the difference: an in-place write would change it too.
func TestConfigSaveReplacesTheFileWhole(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	const old = "api_base_url: https://old.example.test\n"
	if err := os.WriteFile(path, []byte(old), 0600); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "old")
	if err := os.Link(path, link); err != nil {
		t.Fatal(err)
	}
	if err := NewConfigStorage(path).Save(&Config{APIBaseURL: "https://new.example.test"}); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if content, err := os.ReadFile(link); err != nil || string(content) != old {
		t.Errorf("config.yaml was rewritten in place: %q, %v", content, err)
	}
	if after.Mode() != before.Mode() {
		t.Errorf("mode = %v, want %v", after.Mode(), before.Mode())
	}
	if cfg, err := NewConfigStorage(path).Load(); err != nil || cfg.APIBaseURL != "https://new.example.test" {
		t.Errorf("saved config = %+v, %v", cfg, err)
	}
	if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 1 {
		t.Errorf("left %d files behind", len(entries)-1)
	}
}

func TestConfigSaveKeepsASymlink(t *testing.T) {
	dir := t.TempDir()
	target, link := filepath.Join(dir, "dotfiles.yaml"), filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(target, nil, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skip("cannot create a symlink here:", err)
	}
	if err := NewConfigStorage(link).Save(&Config{APIBaseURL: "https://new.example.test"}); err != nil {
		t.Fatal(err)
	}
	if cfg, err := NewConfigStorage(target).Load(); err != nil || cfg.APIBaseURL != "https://new.example.test" {
		t.Errorf("config behind the link = %+v, %v", cfg, err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the link was replaced: %v, %v", info, err)
	}
}

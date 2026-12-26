package core

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestColdStartMetadata(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir, "p", "工作区", "test", "UTC")
	check(t, err)
	check(t, s.Close())
	file := filepath.Join(dir, "project.json")
	want, err := os.ReadFile(file)
	check(t, err)
	previous, err := os.Stat(file)
	check(t, err)
	reopen := func() {
		t.Helper()
		p, err := Open(dir)
		check(t, err)
		check(t, p.Close())
		data, err := os.ReadFile(file)
		check(t, err)
		fi, err := os.Lstat(file)
		check(t, err)
		if !bytes.Equal(data, want) || !fi.Mode().IsRegular() || fi.Mode().Perm() != 0600 {
			t.Fatal("invalid project metadata after reopen", fi.Mode())
		}
	}
	reopen()
	now, err := os.Stat(file)
	check(t, err)
	if !os.SameFile(previous, now) {
		t.Error("unchanged metadata was rewritten")
	}
	bad := bytes.Repeat([]byte{'x'}, len(want))
	check(t, os.WriteFile(file, bad, 0600))
	reopen()
	check(t, os.Chmod(file, 0644))
	reopen()
	target := filepath.Join(dir, "external")
	check(t, os.Rename(file, target))
	check(t, os.Symlink(target, file))
	reopen()
}

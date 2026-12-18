package paths

import (
	"path/filepath"
	"runtime"
	"testing"
)

func TestDirs(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("LOCALAPPDATA", tmp)
	t.Setenv("XDG_STATE_HOME", tmp)
	t.Setenv("XDG_CACHE_HOME", tmp)
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	s, err := StateDir()
	if err != nil {
		t.Fatal(err)
	}
	c, err := CacheDir()
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		if want := filepath.Join(tmp, "deployer", "state"); s != want {
			t.Fatalf("state %s want %s", s, want)
		}
	}
	if filepath.Base(c) != "deployer" || filepath.Dir(c) == "." {
		t.Fatalf("cache %s", c)
	}
	if !filepath.IsAbs(s) || !filepath.IsAbs(c) {
		t.Fatal("not absolute")
	}
}

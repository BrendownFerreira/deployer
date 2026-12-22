package paths

import (
	"os"
	"path/filepath"
	"testing"
)

func TestUnder(t *testing.T) {
	d := t.TempDir()
	if err := os.MkdirAll(filepath.Join(d, "a", "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		parent, child, rel string
		ok                 bool
	}{
		{"a", "a/b", "b", true},
		{"a", "a/b/novo/x", "b/novo/x", true},
		{"a", "a", ".", true},
		{"a", "ab", "", false},
		{"a/b", "a", "", false},
		{"n/s", "n/s/.st/id", ".st/id", true}, // parent inexistente
		{"n/s", "n/s2", "", false},
		{"n/s", "n", "", false},
		{"n/s", "a", "", false},
	} {
		rel, ok := Under(filepath.Join(d, c.parent), filepath.Join(d, c.child))
		if ok != c.ok || filepath.ToSlash(rel) != c.rel {
			t.Errorf("Under(%s, %s) = %q, %v", c.parent, c.child, rel, ok)
		}
	}
}

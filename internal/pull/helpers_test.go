package pull

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

var bg = context.Background()

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// link cria um link de pasta que dispensa privilégio: junction no Windows, symlink no resto.
func link(t *testing.T, target, name string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		if err := os.Symlink(target, name); err != nil {
			t.Fatal(err)
		}
		return
	}
	if o, err := exec.Command("cmd", "/c", "mklink", "/J", name, target).CombinedOutput(); err != nil {
		t.Fatal(string(o))
	}
}

package paths

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestRemote(t *testing.T) {
	base := t.TempDir()
	other := t.TempDir()
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", filepath.Join(base, "j"), other).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v %s", err, out)
	}
	for _, c := range []struct {
		base, p string
		want    bool
	}{
		{base, base, false},
		{base, filepath.Join(base, "nao", "existe"), false},
		{base, filepath.Join(base, "j", "x"), false},
		{base, `C:\outra\pasta`, false},
		{base, "//host/share/x", true},
		{base, `\\host\share`, true},
		{base, `\\?\UNC\host\share\x`, true},
		{base, `\??\UNC\host\share\x`, true},
		{base, "//./pipe/x", true},
		{`\\localhost\nao-existe\app`, `\\LOCALHOST\nao-existe\app\dist`, false}, // o projeto já mora no compartilhamento
		{`\\localhost\nao-existe\app`, `\\outro\nao-existe\app`, true},
	} {
		if got := Remote(c.base, c.p); got != c.want {
			t.Errorf("Remote(%q, %q) = %v", c.base, c.p, got)
		}
	}
	// link do repositório que leva a outra máquina, direto ou por outro link
	if err := os.Symlink(`\\host.invalid\share`, filepath.Join(base, "rede")); err != nil {
		t.Skip("symlink não permitido:", err)
	}
	if err := os.Symlink("rede", filepath.Join(base, "volta")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"rede", `rede\x`, `volta\x`} {
		if !Remote(base, filepath.Join(base, p)) {
			t.Errorf("Remote(%q) = false", p)
		}
	}
}

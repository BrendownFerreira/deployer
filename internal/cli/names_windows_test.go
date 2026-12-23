package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Um "dump." no destino, que só se cria por \\?\, é outro arquivo: o --mirror não pode apagar o "dump" recém-enviado.
func TestMirrorTrailingDotKeepsNeighbour(t *testing.T) {
	f := setup(t, nil)
	write(t, filepath.Join(f.src, "dump"), "meu")
	odd := `\\?\` + filepath.Join(filepath.FromSlash(f.dst), "dump.")
	write(t, filepath.Join(filepath.FromSlash(f.dst), "velho"), "x")
	if err := os.WriteFile(odd, []byte("outro"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(odd) }) // sem o \\?\ o RemoveAll do TempDir não o alcança
	code, _, errs := run(t, false, "push", "local", "--yes", "--mirror", "-c", f.cfg)
	if code != 1 || !strings.Contains(errs, "falha (delete) dump.: ") {
		t.Fatalf("código %d\n%s", code, errs)
	}
	if b, err := os.ReadFile(filepath.Join(f.dst, "dump")); err != nil || string(b) != "meu" {
		t.Fatalf("dump = %q, %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(f.dst, "velho")); !os.IsNotExist(err) {
		t.Fatalf("a falha é só daquele arquivo: %v", err)
	}
}

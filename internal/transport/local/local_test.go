package local

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Br3n0k/deployer/internal/transport"
	"github.com/Br3n0k/deployer/internal/transport/contract"
)

func TestContract(t *testing.T) {
	contract.Run(t, func(t *testing.T) (transport.Transport, string) {
		return New(1), filepath.ToSlash(t.TempDir())
	})
}

func TestWriteIgnoresPlantedSymlink(t *testing.T) {
	dir := t.TempDir()
	victim := filepath.Join(dir, "victim")
	if err := os.WriteFile(victim, []byte("intacto"), 0o644); err != nil {
		t.Fatal(err)
	}
	// um symlink no nome antigo do temporário não pode redirecionar a escrita
	if err := os.Symlink(victim, filepath.Join(dir, "f.deployer-tmp")); err != nil {
		t.Skipf("sem symlink neste ambiente: %v", err)
	}
	if err := New(1).Write(context.Background(), filepath.ToSlash(filepath.Join(dir, "f")), strings.NewReader("novo"), 0); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(victim); string(b) != "intacto" {
		t.Fatalf("symlink seguido: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "f")); string(b) != "novo" {
		t.Fatalf("destino = %q", b)
	}
}

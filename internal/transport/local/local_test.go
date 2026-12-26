package local

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/BrendownFerreira/deployer/internal/transport"
	"github.com/BrendownFerreira/deployer/internal/transport/contract"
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

func TestModeKeepsSpecialBits(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sem bits de modo no Windows")
	}
	ctx := context.Background()
	dir := t.TempDir()
	tr := New(1)
	// sticky em arquivo comum é recusado em alguns sistemas: fica no teste de pasta
	for _, m := range []uint32{0o2775, 0o4755} {
		p := filepath.ToSlash(filepath.Join(dir, "f"))
		if err := tr.Write(ctx, p, strings.NewReader("x"), m); err != nil {
			t.Fatal(err)
		}
		if i, err := tr.Stat(ctx, p); err != nil || i.Mode != m {
			t.Fatalf("Write %o: Stat = %o, %v", m, i.Mode, err)
		}
		if err := tr.Chmod(ctx, p, 0o640); err != nil {
			t.Fatal(err)
		}
		if err := tr.Chmod(ctx, p, m); err != nil {
			t.Fatal(err)
		}
		if i, err := tr.Stat(ctx, p); err != nil || i.Mode != m {
			t.Fatalf("Chmod %o: Stat = %o, %v", m, i.Mode, err)
		}
	}
}

func TestStickyDirKeepsSpecialBit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sem bits de modo no Windows")
	}
	ctx := context.Background()
	d := filepath.ToSlash(filepath.Join(t.TempDir(), "d"))
	tr := New(1)
	if err := tr.Mkdir(ctx, d); err != nil {
		t.Fatal(err)
	}
	if err := tr.Chmod(ctx, d, 0o1777); err != nil {
		t.Fatal(err)
	}
	if i, err := tr.Stat(ctx, d); err != nil || !i.Dir || i.Mode != 0o1777 {
		t.Fatalf("Stat = %o, %v", i.Mode, err)
	}
}

// Write e List do transporte local resolvem um alvo UNC na mesma raiz: List lê FromSlash(root) e
// Write grava em FromSlash(Join(root, rel)). Raiz fictícia: nenhum compartilhamento é acessado.
func TestUNCWriteUnderListRoot(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("caminho UNC só existe no Windows")
	}
	root := "//nas/sites/app"
	listBase := filepath.FromSlash(root)
	writeDst := filepath.FromSlash(transport.Join(root, "config.php"))
	if filepath.Dir(writeDst) != listBase || filepath.VolumeName(writeDst) != `\\nas\sites` {
		t.Fatalf("Write em %q, List em %q", writeDst, listBase)
	}
}

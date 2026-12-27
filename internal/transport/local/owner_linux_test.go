package local

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BrendownFerreira/deployer/internal/transport"
)

func TestOwnerLinux(t *testing.T) {
	ctx, l := context.Background(), New(1)
	f := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(f, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	i, err := l.Stat(ctx, f)
	if err != nil || !i.HasOwner || i.UID != os.Getuid() {
		t.Fatal(i, err)
	}
	o, ok := l.(transport.Owner)
	if !ok {
		t.Fatal("o local não implementa transport.Owner")
	}
	root := filepath.ToSlash(filepath.Dir(f))
	if err := o.Chown(ctx, root, "f", -1, i.GID); err != nil {
		t.Fatal(err)
	}
	// a raiz pode ser um link
	link := filepath.Join(t.TempDir(), "raiz")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	if err := o.Chown(ctx, link, "f", -1, i.GID); err != nil {
		t.Error(err)
	}
	// nem o item nem uma pasta do meio podem ser um link
	fora := t.TempDir()
	if err := errors.Join(os.WriteFile(filepath.Join(fora, "shadow"), nil, 0o600), os.Symlink(f, f+".l"), os.Symlink(fora, filepath.Join(root, "meio"))); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"f.l", "meio/shadow"} {
		if err := o.Chown(ctx, root, rel, -1, i.GID); err == nil {
			t.Error("link seguido:", rel)
		}
	}
	// o envio não passa por pasta do meio que é link, e o que há em fora não muda
	if _, err := o.WriteAs(ctx, root, "meio/shadow", strings.NewReader("x"), 0o644, -1, i.GID); err == nil {
		t.Error("envio seguiu o link")
	}
	if b, err := os.ReadFile(filepath.Join(fora, "shadow")); err != nil || len(b) != 0 {
		t.Error("alvo escrito:", b, err)
	}
	// o chmod não segue o link, nem no item nem no meio, e não precisa ler o arquivo
	c := o.(transport.RootChmoder)
	for _, rel := range []string{"f.l", "meio/shadow"} {
		if err := c.ChmodIn(ctx, root, rel, 0o777); err == nil {
			t.Error("chmod seguiu o link:", rel)
		}
	}
	if fi, err := os.Stat(filepath.Join(fora, "shadow")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Error("modo do alvo:", fi.Mode(), err)
	}
	for _, mode := range []uint32{0o200, 0o000, 0o4755} {
		if err := c.ChmodIn(ctx, root, "f", mode); err != nil {
			t.Error(mode, err)
		}
		if i, err := l.Stat(ctx, f); err != nil || i.Mode != mode {
			t.Error(i.Mode, mode, err)
		}
	}
	refused, err := o.WriteAs(ctx, root, "f.s", strings.NewReader("x"), 0o4755, -1, i.GID)
	if i, serr := l.Stat(ctx, f+".s"); refused != nil || err != nil || serr != nil || i.Mode != 0o4755 {
		t.Error(refused, err, serr, i.Mode)
	}
}

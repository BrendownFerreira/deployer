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
	refused, err := o.WriteAs(ctx, f+".s", strings.NewReader("x"), 0o4755, -1, i.GID)
	if i, serr := l.Stat(ctx, f+".s"); refused != nil || err != nil || serr != nil || i.Mode != 0o4755 {
		t.Error(refused, err, serr, i.Mode)
	}
}

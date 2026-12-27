package local

import (
	"context"
	"os"
	"path/filepath"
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
	if err := o.Chown(ctx, f, -1, i.GID); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(f, f+".l"); err != nil {
		t.Fatal(err)
	}
	if err := o.Chown(ctx, f+".l", -1, i.GID); err == nil {
		t.Error("link seguido")
	}
}

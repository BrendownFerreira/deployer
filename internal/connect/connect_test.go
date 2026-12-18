package connect

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BrendownFerreira/deployer/internal/config"
)

func TestOpenLocal(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	tg := &config.Target{Type: "local", Path: filepath.ToSlash(dir)}
	tr, err := Open(context.Background(), tg, false)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer tr.Close()
	infos, err := tr.List(context.Background(), tg.Path, nil)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(infos) != 1 || infos[0].Path != "a.txt" {
		t.Fatalf("List = %+v, quer um único a.txt", infos)
	}
}

func TestOpenUnknownType(t *testing.T) {
	tg := &config.Target{Type: "webdav", Path: "/x"}
	tr, err := Open(context.Background(), tg, false)
	if err == nil {
		tr.Close()
		t.Fatal("Open: quer erro para tipo desconhecido")
	}
	if !strings.Contains(err.Error(), "webdav") {
		t.Fatalf("erro não nomeia o tipo: %v", err)
	}
}

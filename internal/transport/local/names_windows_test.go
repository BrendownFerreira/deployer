package local

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BrendownFerreira/deployer/internal/transport"
)

// O Windows tira o ponto e o espaço do fim de cada nome: por "dump." o sistema apaga e grava "dump".
func TestWritesRefuseTrailingDotOrSpace(t *testing.T) {
	ctx, tr := context.Background(), New(1)
	ops := map[string]func(p string) error{
		"Write":   func(p string) error { return tr.Write(ctx, p, strings.NewReader("x"), 0) },
		"Create":  func(p string) error { return tr.Create(ctx, p, []byte("x")) },
		"Rewrite": func(p string) error { return tr.Rewrite(ctx, p, []byte("x"), func([]byte) bool { return true }) },
		"Mkdir":   func(p string) error { return tr.Mkdir(ctx, p) },
		"Remove":  func(p string) error { return tr.Remove(ctx, p) },
	}
	for name, op := range ops {
		for _, bad := range []string{"dump.", "dump ", "d./novo", "d /dump", "novo."} {
			dir := t.TempDir()
			for _, f := range []string{"dump", "d/dump"} {
				p := filepath.Join(dir, filepath.FromSlash(f))
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte("vizinho"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			seg := bad
			if strings.HasPrefix(bad, "d.") || strings.HasPrefix(bad, "d ") {
				seg = bad[:2]
			}
			for _, root := range []string{dir, filepath.ToSlash(dir)} { // o path do alvo chega com as barras do sistema
				if err := op(root + "/" + bad); err == nil || !strings.Contains(err.Error(), `"`+seg+`"`) {
					t.Errorf("%s(%q): %v", name, bad, err)
				}
			}
			infos, err := tr.List(ctx, filepath.ToSlash(dir), nil)
			if err != nil || len(infos) != 3 {
				t.Errorf("%s(%q): sobrou %+v, %v", name, bad, infos, err)
			}
			for _, f := range []string{"dump", "d/dump"} {
				if b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(f))); err != nil || string(b) != "vizinho" {
					t.Errorf("%s(%q) atingiu %s: %q, %v", name, bad, f, b, err)
				}
			}
		}
	}
	// "." e ".." são navegação, e não nomes
	dir := filepath.ToSlash(t.TempDir())
	if err := tr.Mkdir(ctx, dir+"/a/./b/../c"); err != nil {
		t.Fatal(err)
	}
	if i, err := tr.Stat(ctx, transport.Join(dir, "a/c")); err != nil || !i.Dir {
		t.Fatal(i, err)
	}
}

// Só o que sumiu sai da lista: outro erro da consulta não pode virar uma listagem menor.
func TestRefreshFailsOnOtherErrors(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := New(1).(*local).Refresh(context.Background(), dir, []transport.Info{{Path: "a"}, {Path: "b\x00"}}) // nome que o sistema recusa
	if err == nil || errors.Is(err, fs.ErrNotExist) || got != nil {
		t.Fatalf("Refresh = %+v, %v", got, err)
	}
}

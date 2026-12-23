package local

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/BrendownFerreira/deployer/internal/transport"
)

// A origem pode ser um link de pasta: Follow diz que é pasta, e o List a percorre.
func TestFollowAndListLinkedDir(t *testing.T) {
	dir := t.TempDir()
	real, name := filepath.Join(dir, "real"), filepath.Join(dir, "atalho")
	os.MkdirAll(filepath.Join(real, "s"), 0o755)
	os.WriteFile(filepath.Join(real, "s", "f"), []byte("x"), 0o644)
	if runtime.GOOS == "windows" {
		if o, err := exec.Command("cmd", "/c", "mklink", "/J", name, real).CombinedOutput(); err != nil {
			t.Fatal(string(o))
		}
	} else if err := os.Symlink(real, name); err != nil {
		t.Fatal(err)
	}
	tr := New(1).(*local)
	if i, err := tr.Follow(context.Background(), name); err != nil || !i.Dir || i.Special {
		t.Fatalf("Follow = %+v, %v", i, err)
	}
	is, err := tr.List(context.Background(), name, nil)
	if err != nil || len(is) != 2 {
		t.Fatalf("List = %+v, %v", is, err)
	}
	is, err = tr.List(context.Background(), dir, nil) // de fora, o link aparece e não é percorrido
	for _, i := range is {
		if i.Path == "atalho" && (i.Dir || !i.Symlink || i.Special != (runtime.GOOS == "windows")) {
			t.Fatalf("atalho = %+v", i)
		}
	}
	if err != nil || len(is) != 4 {
		t.Fatalf("List = %+v, %v", is, err)
	}
	os.RemoveAll(real)
	if i, err := tr.Follow(context.Background(), name); err == nil {
		t.Fatalf("link quebrado: %+v", i)
	}
}

// refreshed lista dir e consulta cada entrada, como faz o pull.
func refreshed(t *testing.T, dir string, prune func(string, bool) bool) []transport.Info {
	t.Helper()
	tr := New(4).(*local)
	is, err := tr.List(context.Background(), dir, prune)
	if err != nil {
		t.Fatal(err)
	}
	if is, err = tr.Refresh(context.Background(), dir, is); err != nil {
		t.Fatal(err)
	}
	return is
}

// No Windows os dados da pasta atrasam enquanto outro programa mantém o arquivo aberto.
func TestRefreshSeesOpenFileSize(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "f")
	os.WriteFile(p, nil, 0o644)
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	f.WriteString("123")
	if is := refreshed(t, dir, nil); len(is) != 1 || is[0].Path != "f" || is[0].Size != 3 {
		t.Fatalf("Refresh = %+v", is)
	}
}

// A ordem fica, a pasta continua pasta, e a consulta interrompida é erro, e não uma lista menor.
func TestRefreshKeepsList(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "o")
	for i := range 50 {
		os.MkdirAll(filepath.Join(dir, fmt.Sprintf("d%02d", i)), 0o755)
		os.WriteFile(filepath.Join(dir, fmt.Sprintf("d%02d", i), "f"), []byte("12"), 0o644)
	}
	tr := New(4).(*local)
	is, err := tr.List(context.Background(), dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	same := func(a, b transport.Info) bool { return a.Path == b.Path && a.Dir == b.Dir && a.Size == b.Size }
	if got := refreshed(t, dir, nil); len(got) != 100 || !slices.EqualFunc(got, is, same) {
		t.Fatalf("Refresh mudou a lista: %d entradas", len(got))
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := tr.Refresh(ctx, dir, slices.Clone(is)); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelado: %v", err)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		return // ali o List já consultou cada um, e o Refresh não faz nada
	}
	if got, err := tr.Refresh(context.Background(), dir, is); err == nil {
		t.Fatalf("a origem sumiu: %+v sem erro", got)
	}
}

type fakeInfo struct {
	fs.FileInfo
	mode fs.FileMode
}

func (f fakeInfo) Mode() fs.FileMode { return f.mode }
func (f fakeInfo) IsDir() bool       { return f.mode.IsDir() }

// Irregular que não leva a uma pasta é arquivo comum (OneDrive sob demanda); o que leva é a junction.
func TestInfoIrregular(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "f")
	os.WriteFile(file, nil, 0o644)
	real, err := os.Lstat(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		p             string
		mode          fs.FileMode
		link, special bool
	}{
		{file, fs.ModeIrregular, false, false},
		{dir, fs.ModeIrregular, true, true},
		{file, fs.ModeNamedPipe, false, true},
	} {
		i := New(1).(*local).info(c.p, "x", fakeInfo{real, c.mode})
		if i.Symlink != c.link || i.Special != c.special {
			t.Errorf("%v em %s: %+v", c.mode, c.p, i)
		}
	}
}

// O Windows tira o ponto e o espaço do fim do caminho: a consulta por ele acharia o vizinho, ou nada.
func TestListTrailingDotAndSpace(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("só o Windows tira o ponto e o espaço do fim do nome")
	}
	dir := t.TempDir()
	raw := `\\?\` + dir + `\`
	t.Cleanup(func() { // antes da limpeza do TempDir, que não alcança estes nomes
		for _, n := range []string{"dump.", "x ", "d."} {
			if err := os.Remove(raw + n); err != nil {
				t.Error(err)
			}
		}
	})
	os.Mkdir(filepath.Join(dir, "d"), 0o755)
	for _, err := range []error{
		os.WriteFile(raw+"dump.", []byte("12345"), 0o644), os.WriteFile(raw+"x ", []byte("1234"), 0o644), os.Mkdir(raw+"d.", 0o755),
		os.WriteFile(filepath.Join(dir, "dump"), []byte("123"), 0o644), os.WriteFile(filepath.Join(dir, "d", "f"), []byte("1"), 0o644),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	is := refreshed(t, dir, nil)
	got := map[string]int64{}
	for _, i := range is {
		got[i.Path] = i.Size
		if i.Dir {
			got[i.Path] = -1
		}
	}
	want := map[string]int64{"dump.": 5, "dump": 3, "x ": 4, "d": -1, "d.": -1, "d/f": 1}
	if !maps.Equal(got, want) {
		t.Fatalf("List e Refresh = %v; quero %v", got, want)
	}
}

// O que some entre a leitura da pasta e a consulta é pulado, e o resto da listagem fica.
func TestRefreshSkipsVanished(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "pasta", "s"), 0o755)
	os.WriteFile(filepath.Join(dir, "arquivo"), nil, 0o644)
	os.WriteFile(filepath.Join(dir, "z"), nil, 0o644)
	is := refreshed(t, dir, func(rel string, _ bool) bool {
		if rel != "z" {
			os.RemoveAll(filepath.Join(dir, rel))
		}
		return false
	})
	if len(is) != 1 || is[0].Path != "z" {
		t.Fatalf("Refresh = %+v", is)
	}
}

// A origem que some no meio não pode sair como listagem parcial e sem erro.
func TestListRootVanishes(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "o")
	os.MkdirAll(filepath.Join(dir, "a"), 0o755)
	os.MkdirAll(filepath.Join(dir, "b"), 0o755)
	is, err := New(1).List(context.Background(), dir, func(rel string, _ bool) bool {
		if rel == "a" {
			if err := os.Rename(dir, dir+"x"); err != nil {
				t.Fatal(err)
			}
		}
		return false
	})
	if err == nil {
		t.Fatalf("List = %+v sem erro", is)
	}
}

func TestFetchFollowsFileLink(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "ultimo")
	os.WriteFile(filepath.Join(dir, "a"), []byte("12345"), 0o644)
	if err := os.Symlink(filepath.Join(dir, "a"), p); err != nil {
		t.Skip("o sistema não deixa criar symlink")
	}
	tr := New(1).(*local)
	want, err := tr.Follow(context.Background(), p)
	if err != nil || want.Size != 5 || want.Symlink {
		t.Fatalf("Follow = %+v, %v", want, err)
	}
	d, _ := os.Create(filepath.Join(dir, "d"))
	defer d.Close()
	if grew, err := tr.Fetch(context.Background(), p, want, d); grew || err != nil {
		t.Fatalf("Fetch = %v, %v", grew, err)
	}
}

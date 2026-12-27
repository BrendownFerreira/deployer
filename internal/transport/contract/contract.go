// Package contract é a suíte que todo transporte precisa passar.
// Fica fora de _test.go para que os pacotes sftp e ftp a reutilizem.
package contract

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BrendownFerreira/deployer/internal/transport"
)

// Opts ajusta a suíte para servidores que não cumprem tudo (ex.: o handler em memória do sftp).
type Opts struct {
	SkipChmod bool
	AbsLinks  bool // só segue link com alvo absoluto
}

// Run executa a suíte. Cada subteste recebe um transporte novo e uma raiz de teste
// existente e vazia, ambos de newT. O contrato é exercitado só pela interface.
func Run(t *testing.T, newT func(t *testing.T) (transport.Transport, string)) {
	RunWith(t, newT, Opts{})
}

// RunWith é Run com ajustes. Run continua exigindo tudo.
func RunWith(t *testing.T, newT func(t *testing.T) (transport.Transport, string), o Opts) {
	cases := []struct {
		name string
		fn   func(t *testing.T, tr transport.Transport, root string)
	}{
		{"WriteReadRoundTrip", writeReadRoundTrip},
		{"WriteIsAtomicName", writeIsAtomicName},
		{"WriteOverwrites", writeOverwrites},
		{"MkdirNested", mkdirNested},
		{"RemoveFileAndEmptyDir", removeFileAndEmptyDir},
		{"RemoveNonEmptyDirFails", removeNonEmptyDirFails},
		{"StatNotExist", statNotExist},
		{"ListRecursiveRelPaths", listRecursiveRelPaths},
		{"ListPrunesExcludedDirs", listPrunesExcludedDirs},
		{"ListMissingRootEmpty", listMissingRootEmpty},
		{"ChmodWhenSupported", chmodWhenSupported},
		{"CreateIsExclusive", createIsExclusive},
		{"RewriteInPlace", rewriteInPlace},
		{"FetchCopiesListedBytes", fetchCopiesListedBytes},
		{"FollowFindsFileAndDir", followFindsFileAndDir},
		{"Links", func(t *testing.T, tr transport.Transport, root string) { links(t, tr, root, o.AbsLinks) }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if o.SkipChmod && c.name == "ChmodWhenSupported" {
				t.Skip("servidor não persiste modo")
			}
			tr, root := newT(t)
			t.Cleanup(func() { tr.Close() })
			c.fn(t, tr, root)
		})
	}
}

var ctx = context.Background()

func put(t *testing.T, tr transport.Transport, p, content string) {
	t.Helper()
	if err := tr.Write(ctx, p, strings.NewReader(content), 0); err != nil {
		t.Fatalf("Write(%s): %v", p, err)
	}
}

func get(t *testing.T, tr transport.Transport, p string) string {
	t.Helper()
	rc, err := tr.Read(ctx, p)
	if err != nil {
		t.Fatalf("Read(%s): %v", p, err)
	}
	defer rc.Close()
	b, err := io.ReadAll(rc)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func list(t *testing.T, tr transport.Transport, root string, prune func(string, bool) bool) map[string]transport.Info {
	t.Helper()
	infos, err := tr.List(ctx, root, prune)
	if err != nil {
		t.Fatalf("List(%s): %v", root, err)
	}
	m := make(map[string]transport.Info, len(infos))
	for _, i := range infos {
		m[i.Path] = i
	}
	return m
}

func writeReadRoundTrip(t *testing.T, tr transport.Transport, root string) {
	p := transport.Join(root, "a.txt")
	put(t, tr, p, "olá")
	if got := get(t, tr, p); got != "olá" {
		t.Fatalf("got %q", got)
	}
	i, err := tr.Stat(ctx, p)
	if err != nil || i.Dir || i.Size != int64(len("olá")) {
		t.Fatalf("Stat = %+v, %v", i, err)
	}
}

func writeIsAtomicName(t *testing.T, tr transport.Transport, root string) {
	put(t, tr, transport.Join(root, "a.txt"), "x")
	for p := range list(t, tr, root, nil) {
		if strings.HasSuffix(p, ".deployer-tmp") {
			t.Fatalf("sobrou temporário %s", p)
		}
	}
}

func writeOverwrites(t *testing.T, tr transport.Transport, root string) {
	p := transport.Join(root, "a.txt")
	put(t, tr, p, "primeiro, mais longo")
	put(t, tr, p, "2")
	if got := get(t, tr, p); got != "2" {
		t.Fatalf("got %q", got)
	}
}

func mkdirNested(t *testing.T, tr transport.Transport, root string) {
	d := transport.Join(root, "a/b/c")
	if err := tr.Mkdir(ctx, d); err != nil {
		t.Fatal(err)
	}
	if err := tr.Mkdir(ctx, d); err != nil { // repetir não é erro
		t.Fatalf("Mkdir repetido: %v", err)
	}
	if i, err := tr.Stat(ctx, d); err != nil || !i.Dir {
		t.Fatalf("Stat = %+v, %v", i, err)
	}
}

func removeFileAndEmptyDir(t *testing.T, tr transport.Transport, root string) {
	f, d := transport.Join(root, "f"), transport.Join(root, "d")
	put(t, tr, f, "x")
	if err := tr.Mkdir(ctx, d); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{f, d} {
		if err := tr.Remove(ctx, p); err != nil {
			t.Fatalf("Remove(%s): %v", p, err)
		}
		if _, err := tr.Stat(ctx, p); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("Stat após Remove(%s) = %v", p, err)
		}
	}
}

func removeNonEmptyDirFails(t *testing.T, tr transport.Transport, root string) {
	d := transport.Join(root, "d")
	if err := tr.Mkdir(ctx, d); err != nil {
		t.Fatal(err)
	}
	put(t, tr, transport.Join(d, "f"), "x")
	if err := tr.Remove(ctx, d); err == nil {
		t.Fatal("Remove de pasta não vazia deveria falhar")
	}
	if _, err := tr.Stat(ctx, transport.Join(d, "f")); err != nil {
		t.Fatalf("conteúdo não deveria sumir: %v", err)
	}
}

func statNotExist(t *testing.T, tr transport.Transport, root string) {
	if _, err := tr.Stat(ctx, transport.Join(root, "nada")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("err = %v", err)
	}
}

func seedTree(t *testing.T, tr transport.Transport, root string) {
	put(t, tr, transport.Join(root, "a"), "a")
	if err := tr.Mkdir(ctx, transport.Join(root, "d")); err != nil {
		t.Fatal(err)
	}
	put(t, tr, transport.Join(root, "d/b"), "b")
}

func listRecursiveRelPaths(t *testing.T, tr transport.Transport, root string) {
	seedTree(t, tr, root)
	got := list(t, tr, root, nil)
	if len(got) != 3 {
		t.Fatalf("got %v", got)
	}
	if i, ok := got["a"]; !ok || i.Dir {
		t.Fatalf("a = %+v", i)
	}
	if i, ok := got["d"]; !ok || !i.Dir {
		t.Fatalf("d = %+v", i)
	}
	if i, ok := got["d/b"]; !ok || i.Dir || i.Size != 1 {
		t.Fatalf("d/b = %+v", i)
	}
}

func listPrunesExcludedDirs(t *testing.T, tr transport.Transport, root string) {
	seedTree(t, tr, root)
	var visitedBelow bool
	got := list(t, tr, root, func(rel string, dir bool) bool {
		if strings.HasPrefix(rel, "d/") {
			visitedBelow = true
		}
		return dir && rel == "d"
	})
	if _, ok := got["d"]; ok {
		t.Fatal("d deveria ser podada")
	}
	if _, ok := got["d/b"]; ok {
		t.Fatal("d/b não deveria aparecer")
	}
	if visitedBelow {
		t.Fatal("o transporte desceu numa pasta podada")
	}
	if _, ok := got["a"]; !ok || len(got) != 1 {
		t.Fatalf("got %v", got)
	}
}

func listMissingRootEmpty(t *testing.T, tr transport.Transport, root string) {
	infos, err := tr.List(ctx, transport.Join(root, "nao/existe"), nil)
	if err != nil || len(infos) != 0 {
		t.Fatalf("got %v, %v", infos, err)
	}
}

func chmodWhenSupported(t *testing.T, tr transport.Transport, root string) {
	p := transport.Join(root, "f")
	put(t, tr, p, "x")
	err := tr.Chmod(ctx, p, 0o640)
	if !tr.Caps().Chmod {
		if !errors.Is(err, transport.ErrUnsupported) {
			t.Fatalf("sem suporte deveria dar ErrUnsupported, deu %v", err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	i, err := tr.Stat(ctx, p)
	if err != nil || !i.HasMode || i.Mode != 0o640 {
		t.Fatalf("Stat = %+v, %v", i, err)
	}
}

func createIsExclusive(t *testing.T, tr transport.Transport, root string) {
	p := transport.Join(root, "x")
	err := tr.Create(ctx, p, []byte("um"))
	if errors.Is(err, transport.ErrUnsupported) {
		t.Skip("sem criação exclusiva")
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := tr.Create(ctx, p, []byte("dois")); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("segundo Create = %v, quero ErrExist", err)
	}
	if got := get(t, tr, p); got != "um" {
		t.Fatalf("conteúdo %q", got)
	}
}

func rewriteInPlace(t *testing.T, tr transport.Transport, root string) {
	p := transport.Join(root, "x")
	yes := func([]byte) bool { return true }
	err := tr.Rewrite(ctx, p, []byte("um"), yes)
	if errors.Is(err, transport.ErrUnsupported) {
		t.Skip("sem regravação no lugar")
	}
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Rewrite do que não existe = %v, quero ErrNotExist", err)
	}
	if _, err := tr.Stat(ctx, p); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Rewrite criou o arquivo: %v", err)
	}
	put(t, tr, p, "um")
	seen := ""
	if err := tr.Rewrite(ctx, p, []byte("ab"), func(b []byte) bool { seen = string(b); return true }); err != nil || seen != "um" {
		t.Fatalf("Rewrite = %v, check viu %q", err, seen)
	}
	if err := tr.Rewrite(ctx, p, []byte("cd"), func([]byte) bool { return false }); !errors.Is(err, transport.ErrChanged) {
		t.Fatalf("check recusou e Rewrite = %v, quero ErrChanged", err)
	}
	if got := get(t, tr, p); got != "ab" {
		t.Fatalf("conteúdo %q", got)
	}
	// Outro apaga e recria p entre a conferência e a gravação: o arquivo dele não pode ser tocado.
	swapped := false
	tr.Rewrite(ctx, p, []byte("ef"), func([]byte) bool {
		swapped = tr.Remove(ctx, p) == nil && tr.Create(ctx, p, []byte("zz")) == nil
		return true
	})
	if got := ""; swapped {
		if got = get(t, tr, p); got != "zz" {
			t.Fatalf("gravou por cima do arquivo novo: %q", got)
		}
	}
}

func fetchCopiesListedBytes(t *testing.T, tr transport.Transport, root string) {
	p := transport.Join(root, "x")
	put(t, tr, p, "0123456789")
	want := list(t, tr, root, nil)["x"]
	f, err := os.Create(filepath.Join(t.TempDir(), "d"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	fetch := func(size int64) (string, bool, error) {
		t.Helper()
		f.WriteString("resto de uma tentativa anterior, mais longo que o arquivo")
		w := want
		w.Size = size
		grew, err := tr.Fetch(ctx, p, w, f)
		b, rerr := os.ReadFile(f.Name())
		if rerr != nil {
			t.Fatal(rerr)
		}
		return string(b), grew, err
	}
	if got, grew, err := fetch(10); got != "0123456789" || grew || err != nil {
		t.Fatalf("Fetch = %q, %v, %v", got, grew, err)
	}
	if got, grew, err := fetch(4); got != "0123" || !grew || err != nil { // cresceu depois da listagem
		t.Fatalf("listado com 4: %q, %v, %v", got, grew, err)
	}
	if _, _, err := fetch(20); !errors.Is(err, transport.ErrChanged) { // encolheu
		t.Fatalf("listado com 20: %v, quero ErrChanged", err)
	}
	if _, err := tr.Fetch(ctx, transport.Join(root, "nada"), want, f); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("arquivo ausente: %v, quero ErrNotExist", err)
	}
}

func followFindsFileAndDir(t *testing.T, tr transport.Transport, root string) {
	seedTree(t, tr, root)
	if i, err := tr.Follow(ctx, transport.Join(root, "d/b")); err != nil || i.Dir || i.Size != 1 {
		t.Fatalf("d/b = %+v, %v", i, err)
	}
	if i, err := tr.Follow(ctx, transport.Join(root, "d")); err != nil || !i.Dir {
		t.Fatalf("d = %+v, %v", i, err)
	}
	if _, err := tr.Follow(ctx, transport.Join(root, "nada")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("ausente: %v", err)
	}
}

func links(t *testing.T, tr transport.Transport, root string, abs bool) {
	lk, ok := tr.(transport.Linker)
	if !ok {
		t.Skip("sem links")
	}
	at := func(p string) string { return transport.Join(root, p) }
	for _, d := range []string{"um", "dois"} {
		if err := tr.Mkdir(ctx, at(d)); err != nil {
			t.Fatal(err)
		}
		put(t, tr, at(d+"/f"), d)
	}
	if err := os.Symlink("x", filepath.Join(t.TempDir(), "l")); err != nil {
		t.Skipf("sem permissão para criar links: %v", err)
	}
	for _, name := range []string{"um", "dois", "dois"} { // cria, troca, repete
		to := name + "/f"
		if abs {
			to = at(to)
		}
		if err := lk.Link(ctx, to, at("l")); err != nil {
			t.Fatalf("Link(%s): %v", to, err)
		}
		if got, err := lk.Readlink(ctx, at("l")); err != nil || got != to {
			t.Fatalf("Readlink = %q, %v; quero %q", got, err, to)
		}
		if got := get(t, tr, at("l")); got != name {
			t.Fatalf("pelo link: %q", got)
		}
	}
	if err := lk.Link(ctx, "um", at("dois")); !errors.Is(err, fs.ErrExist) || get(t, tr, at("dois/f")) != "dois" {
		t.Fatalf("Link sobre pasta = %v, quero ErrExist", err)
	}
	if err := lk.Link(ctx, "um", at("dois/f")); !errors.Is(err, fs.ErrExist) || get(t, tr, at("dois/f")) != "dois" {
		t.Fatalf("Link sobre arquivo = %v, quero ErrExist", err)
	}
	if err := lk.Rename(ctx, at("um"), at("dois")); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("Rename para nome ocupado = %v, quero ErrExist", err)
	}
	if err := lk.Rename(ctx, at("um"), at("tres")); err != nil || get(t, tr, at("tres/f")) != "um" {
		t.Fatalf("Rename = %v", err)
	}
	if err := lk.Rename(ctx, at("um"), at("quatro")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Rename do que não existe = %v, quero ErrNotExist", err)
	}
	if got := list(t, tr, root, nil); len(got) != 5 { // dois, dois/f, tres, tres/f, l: nenhum temporário
		t.Fatalf("sobrou algo: %v", got)
	}
}

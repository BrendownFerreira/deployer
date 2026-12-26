package pull

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/BrendownFerreira/deployer/internal/transport"
	"github.com/BrendownFerreira/deployer/internal/transport/local"
)

// during roda act no meio do Fetch: é a pessoa mexendo no arquivo enquanto ele baixa.
type during struct {
	transport.Transport
	act func()
	err error
}

func (d during) Fetch(ctx context.Context, p string, want transport.Info, dst transport.Sink) (bool, error) {
	if d.act != nil {
		d.act()
	}
	if d.err != nil {
		return false, d.err
	}
	return d.Transport.Fetch(ctx, p, want, dst)
}

type destFx struct {
	proj string
	d    *Dest
	from string
	tr   transport.Transport
}

// destFixture: o servidor é uma pasta local com "f" = "novo"; o destino é proj/in.
func destFixture(t *testing.T) destFx {
	t.Helper()
	dir := t.TempDir()
	write(t, filepath.Join(dir, "srv", "f"), "novo")
	x := destFx{proj: filepath.Join(dir, "proj"), from: filepath.ToSlash(filepath.Join(dir, "srv", "f")), tr: local.New(1)}
	if err := os.MkdirAll(x.proj, 0o755); err != nil {
		t.Fatal(err)
	}
	var err error
	if x.d, err = OpenDest(x.proj, "in"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { x.d.Close() })
	return x
}

func (x destFx) item(t *testing.T, name string, a Action) Item {
	t.Helper()
	r, err := x.tr.Stat(bg, x.from)
	if err != nil {
		t.Fatal(err)
	}
	it := Item{Remote: r, Action: a}
	if fi, err := os.Lstat(filepath.Join(x.proj, "in", name)); err == nil {
		it.Local = fi
	}
	return it
}

func (x destFx) noTemp(t *testing.T) {
	t.Helper()
	filepath.WalkDir(x.proj, func(p string, _ fs.DirEntry, _ error) error {
		if transport.IsTemp(filepath.ToSlash(p)) {
			t.Errorf("sobrou %s", p)
		}
		return nil
	})
}

func TestGetWritesNewFile(t *testing.T) {
	x := destFixture(t)
	name := "a/" + strings.Repeat("n", 250) // o temporário não leva o nome: ele passaria do limite
	g, err := x.d.Get(bg, x.tr, x.from, name, x.item(t, name, Download))
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(x.proj, "in", filepath.FromSlash(name))
	fi, _ := os.Lstat(p)
	if read(t, p) != "novo" || g.Local.Size() != fi.Size() || !g.Local.ModTime().Equal(fi.ModTime()) || g.Same || g.Grew {
		t.Fatalf("%+v x %v", g, fi)
	}
	if dir, _ := os.Stat(filepath.Dir(p)); runtime.GOOS != "windows" && (fi.Mode().Perm() != 0o600 || dir.Mode().Perm() != 0o700) {
		t.Fatalf("modos %v %v", fi.Mode(), dir.Mode())
	}
	x.noTemp(t)
}

func TestGetKeepsFileChangedMeanwhile(t *testing.T) {
	for name, before := range map[string]string{"apareceu": "", "mudou": "velho"} {
		x := destFixture(t)
		p := filepath.Join(x.proj, "in", "f")
		if before != "" {
			write(t, p, before)
		}
		it := x.item(t, "f", Download)
		it.Force = true // nem --force cobre o que mudou depois do plano
		tr := during{Transport: x.tr, act: func() { write(t, p, "editado aqui") }}
		if _, err := x.d.Get(bg, tr, x.from, "f", it); !errors.Is(err, ErrLocalChanged) {
			t.Fatalf("%s: err = %v", name, err)
		}
		if got := read(t, p); got != "editado aqui" {
			t.Fatalf("%s: sobrescreveu: %q", name, got)
		}
		x.noTemp(t)
	}
}

// A edição que não muda o tamanho só aparece na data.
func TestGetKeepsSameSizeEdit(t *testing.T) {
	x := destFixture(t)
	p := filepath.Join(x.proj, "in", "f")
	write(t, p, "velho")
	old := time.Now().Add(-time.Hour)
	os.Chtimes(p, old, old)
	tr := during{Transport: x.tr, act: func() { write(t, p, "VELHO") }}
	if _, err := x.d.Get(bg, tr, x.from, "f", x.item(t, "f", Download)); !errors.Is(err, ErrLocalChanged) || read(t, p) != "VELHO" {
		t.Fatalf("err = %v, %q", err, read(t, p))
	}
}

// Nem a que restaura a data: aí só o tamanho a denuncia.
func TestGetKeepsEditWithSameDate(t *testing.T) {
	x := destFixture(t)
	p := filepath.Join(x.proj, "in", "f")
	write(t, p, "velho")
	it := x.item(t, "f", Download)
	tr := during{Transport: x.tr, act: func() {
		write(t, p, "editado aqui")
		if err := os.Chtimes(p, it.Local.ModTime(), it.Local.ModTime()); err != nil {
			t.Error(err)
		}
	}}
	if _, err := x.d.Get(bg, tr, x.from, "f", it); !errors.Is(err, ErrLocalChanged) || read(t, p) != "editado aqui" {
		t.Fatalf("err = %v, %q", err, read(t, p))
	}
}

func TestGetVerify(t *testing.T) {
	x := destFixture(t)
	p := filepath.Join(x.proj, "in", "f")
	old := time.Now().Add(-time.Hour)

	write(t, p, "novo")
	os.Chtimes(p, old, old)
	g, err := x.d.Get(bg, x.tr, x.from, "f", x.item(t, "f", Verify))
	if err != nil || !g.Same || !g.Local.ModTime().Equal(x.item(t, "f", Verify).Local.ModTime()) || time.Since(g.Local.ModTime()) < time.Minute {
		t.Fatalf("igual: %+v, %v", g, err) // o arquivo local não pode ter sido trocado
	}

	write(t, p, "meu!")
	if _, err := x.d.Get(bg, x.tr, x.from, "f", x.item(t, "f", Verify)); !errors.Is(err, ErrDiffers) || !strings.Contains(err.Error(), "--force e a origem escrita") || read(t, p) != "meu!" {
		t.Fatalf("diferente: %v, %q", err, read(t, p))
	}
	it := x.item(t, "f", Verify)
	it.Force = true
	if g, err := x.d.Get(bg, x.tr, x.from, "f", it); err != nil || g.Same || read(t, p) != "novo" {
		t.Fatalf("com force: %+v, %v, %q", g, err, read(t, p))
	}

	write(t, p, "meu!")
	tr := during{Transport: x.tr, act: func() { os.Remove(p) }}
	if g, err := x.d.Get(bg, tr, x.from, "f", x.item(t, "f", Verify)); err != nil || g.Same || g.Local == nil || read(t, p) != "novo" {
		t.Fatalf("sumiu no meio: %+v, %v", g, err)
	}
	x.noTemp(t)
}

// O local que sumiu durante a cópia e voltou antes do rename não foi comparado: fica como está, ainda que
// pareça o mesmo. A volta tem de cair entre a comparação e o rename; o laço repete até acertar essa janela.
func TestGetVerifyKeepsFileThatCameBack(t *testing.T) {
	x := destFixture(t)
	p, away := filepath.Join(x.proj, "in", "f"), filepath.Join(x.proj, "fora")
	var wait time.Duration
	lost := 0
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); {
		write(t, p, "meu!")
		it := x.item(t, "f", Verify)
		back := make(chan bool)
		tr := during{Transport: x.tr, act: func() {
			if err := os.Rename(p, away); err != nil {
				t.Error(err)
			}
			go func() {
				for s := time.Now(); time.Since(s) < wait; {
					runtime.Gosched()
				}
				if _, err := os.Lstat(p); err == nil { // o baixado já chegou
					back <- false
					return
				}
				back <- os.Rename(away, p) == nil
			}()
		}}
		_, err := x.d.Get(bg, tr, x.from, "f", it)
		came := <-back
		if came && errors.Is(err, ErrLocalChanged) {
			if got := read(t, p); got != "meu!" {
				t.Fatalf("mexeu no que voltou: %q", got)
			}
			x.noTemp(t)
			return
		}
		if came && err == nil && read(t, p) == "novo" {
			lost++
		}
		// A janela anda com o disco: voltou antes da comparação, espera mais; senão, menos.
		if step := wait/16 + 5*time.Microsecond; errors.Is(err, ErrDiffers) {
			wait += step
		} else {
			wait = max(0, wait-step)
		}
		os.Remove(p)
		os.Remove(away)
	}
	// Alguns perdidos são a corrida aceita entre a conferência e o rename; a regressão perde centenas.
	if lost >= 100 {
		t.Fatalf("o arquivo que voltou foi sobrescrito %d vez(es) e nunca preservado", lost)
	}
	t.Skip("disco instável demais: a volta nunca caiu entre a comparação e o rename")
}

func TestGetFailureLeavesNothing(t *testing.T) {
	x := destFixture(t)
	for _, want := range []error{transport.ErrSink, transport.ErrShort} {
		if _, err := x.d.Get(bg, during{Transport: x.tr, err: want}, x.from, "f", x.item(t, "f", Download)); !errors.Is(err, want) {
			t.Fatalf("err = %v, quero %v", err, want)
		}
	}
	if _, err := os.Lstat(filepath.Join(x.proj, "in", "f")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("criou o arquivo: %v", err)
	}
	x.noTemp(t)
}

func TestDestRefusesLinks(t *testing.T) {
	x := destFixture(t)
	out := t.TempDir()
	link(t, out, filepath.Join(x.proj, "fora"))
	if d, err := OpenDest(x.proj, "fora/logs"); err == nil {
		d.Close()
		t.Fatal("abriu um destino que sai da pasta do projeto")
	}
	git := filepath.Join(x.proj, ".git")
	os.Mkdir(git, 0o755)
	link(t, git, filepath.Join(x.proj, "in", "g"))
	if _, err := x.d.Get(bg, x.tr, x.from, "g/hooks/pre-commit", x.item(t, "f", Download)); err == nil {
		t.Fatal("gravou por um link que sai do destino")
	}
	for _, d := range []string{out, git} {
		if es, _ := os.ReadDir(d); len(es) != 0 {
			t.Fatalf("%s recebeu %v", d, es)
		}
	}
}

func TestLook(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "in", "f"), "1")
	link(t, t.TempDir(), filepath.Join(dir, "fora"))
	r, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if fi, err := Look(r, "in", "f"); err != nil || fi == nil || fi.Size() != 1 {
		t.Fatalf("%v, %v", fi, err)
	}
	for _, rel := range []string{"nada", "nada/x", "f/x"} { // f é arquivo: "f/x" não existe, e não é erro
		if fi, err := Look(r, "in", rel); fi != nil || err != nil {
			t.Fatalf("%s: %v, %v", rel, fi, err)
		}
	}
	if _, err := Look(r, "fora", "x"); err == nil {
		t.Fatal("seguiu um link que sai da pasta")
	}
}

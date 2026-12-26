package pull

import (
	"context"
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/transport"
	"github.com/BrendownFerreira/deployer/internal/transport/local"
)

// srvFx: o servidor é uma pasta local, o projeto é outra, vazia.
type srvFx struct {
	root, project string
	reg           *Registry
}

func srv(t *testing.T) srvFx {
	t.Helper()
	return srvFx{t.TempDir(), t.TempDir(), OpenRegistry(t.TempDir(), Key{})}
}

// put grava um arquivo no servidor, em src/, com a data do dia day.
func (f srvFx) put(t *testing.T, rel string, day int) {
	t.Helper()
	p := filepath.Join(f.root, "src", filepath.FromSlash(rel))
	write(t, p, "abc")
	mt := time.Date(2026, 1, day, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(p, mt, mt); err != nil {
		t.Fatal(err)
	}
}

// asks monta Params a partir de ParseAsks; sem args, a origem inteira.
func (f srvFx) asks(args ...string) Params {
	_, a := ParseAsks(args)
	return Params{T: local.New(1), Root: filepath.ToSlash(f.root), Project: f.project, Ask: a["db"], Reg: f.reg}
}

func db(opts ...func(*config.PullSource)) *config.PullSource {
	s := &config.PullSource{Name: "db", Path: "src", To: "in"}
	for _, o := range opts {
		o(s)
	}
	return s
}

func latest(n int) func(*config.PullSource) { return func(s *config.PullSource) { s.Latest = n } }
func exclude(p ...string) func(*config.PullSource) {
	return func(s *config.PullSource) { s.Exclude = p }
}
func before(s *config.PullSource) { s.Hooks.Local.Before = []string{"x"} }

// listed troca a listagem (e a data) do transporte local.
type listed struct {
	transport.Transport
	infos   []transport.Info
	noMTime bool
}

func (l listed) List(_ context.Context, _ string, prune func(string, bool) bool) ([]transport.Info, error) {
	var out []transport.Info
	for _, i := range l.infos {
		i.HasMTime = !l.noMTime
		if prune == nil || !prune(i.Path, i.Dir) {
			out = append(out, i)
		}
	}
	return out, nil
}

// twice é o SFTP que reconecta: varre duas vezes com o mesmo prune.
type twice struct{ transport.Transport }

func (w twice) List(ctx context.Context, root string, prune func(string, bool) bool) ([]transport.Info, error) {
	if _, err := w.Transport.List(ctx, root, prune); err != nil {
		return nil, err
	}
	return w.Transport.List(ctx, root, prune)
}

func read1(t *testing.T, p Params, src *config.PullSource) *Source {
	t.Helper()
	s := Read(bg, p, src)
	if s.State != StateOK {
		t.Fatalf("state %s: %v", s.State, s.Err)
	}
	return s
}

func relsOf(s *Source) []string {
	var out []string
	for _, i := range s.Items {
		out = append(out, i.Remote.Path)
	}
	return out
}

func want(t *testing.T, s *Source, rels ...string) {
	t.Helper()
	if !slices.Equal(relsOf(s), rels) {
		t.Fatalf("itens %q, queria %q", relsOf(s), rels)
	}
}

func all(t *testing.T, s *Source, a Action) {
	t.Helper()
	for _, i := range s.Items {
		if i.Action != a {
			t.Fatalf("%s: %s %s, queria %s", i.Remote.Path, i.Action, i.Reason, a)
		}
	}
}

func TestParseAsks(t *testing.T) {
	names, a := ParseAsks([]string{"logs/", "logs", "logs/a.log", "logs/a.log/", "db"})
	if !slices.Equal(names, []string{"logs", "db"}) {
		t.Fatal(names)
	}
	if !reflect.DeepEqual(a, map[string]Ask{"logs": {Whole: true, Paths: []string{"a.log"}}, "db": {Whole: true}}) {
		t.Fatalf("%+v", a)
	}
	_, a = ParseAsks([]string{"logs/a/b"})
	if !reflect.DeepEqual(a["logs"], Ask{Paths: []string{"a/b"}}) {
		t.Fatalf("%+v", a)
	}
}

func TestReadDir(t *testing.T) {
	f := srv(t)
	for _, n := range []string{"a.log", "s/b.log", "x.log.1f.deployer-tmp", "deployer.json", "velho.txt"} {
		f.put(t, n, 1)
	}
	s := read1(t, f.asks(), db(exclude("*.txt")))
	want(t, s, "a.log", "deployer.json", "s/b.log")
	all(t, s, Download)
	if s.AvailFiles != 3 || s.AvailBytes != 9 || s.File || s.ByPath {
		t.Fatalf("%+v", s)
	}
}

func TestReadFile(t *testing.T) {
	f := srv(t)
	f.put(t, "dump.sql", 1)
	s := read1(t, f.asks(), db(latest(1), exclude("dump.sql"), func(s *config.PullSource) { s.Path = "src/dump.sql" }))
	want(t, s, "dump.sql")
	all(t, s, Download)
	if !s.File {
		t.Fatal("File")
	}
}

func latestFx(t *testing.T) srvFx {
	t.Helper()
	f := srv(t)
	for n, day := range map[string]int{"a": 1, "b": 3, "c": 3, "d": 2} {
		f.put(t, n, day)
	}
	return f
}

func TestReadLatest(t *testing.T) {
	f := latestFx(t)
	s := read1(t, f.asks(), db(latest(2)))
	want(t, s, "b", "c")
	if s.Left != 2 || s.AvailFiles != 4 {
		t.Fatalf("Left %d, Avail %d", s.Left, s.AvailFiles)
	}
	want(t, read1(t, f.asks(), db(latest(1))), "c")
	p := f.asks()
	p.All = true
	want(t, read1(t, p, db(latest(1))), "a", "b", "c", "d")
}

func TestReadPathIgnoresLatest(t *testing.T) {
	f := latestFx(t)
	s := read1(t, f.asks("db/a"), db(latest(1)))
	want(t, s, "a")
	if !s.ByPath || s.Left != 0 {
		t.Fatalf("ByPath %v, Left %d", s.ByPath, s.Left)
	}
	s = read1(t, f.asks("db/a", "db"), db(latest(1)))
	want(t, s, "a", "c")
	if s.ByPath || s.Left != 2 {
		t.Fatalf("ByPath %v, Left %d", s.ByPath, s.Left)
	}
}

func TestReadPathBySegment(t *testing.T) {
	f := srv(t)
	for _, n := range []string{"a.log", "a.log.1", "a/b"} {
		f.put(t, n, 1)
	}
	want(t, read1(t, f.asks("db/a"), db()), "a/b")
}

func TestReadMissingPath(t *testing.T) {
	f := srv(t)
	f.put(t, "velho.txt", 1)
	f.put(t, "d/x.txt", 1)
	for ask, excluded := range map[string]bool{"nada": false, "velho.txt": true, "d": true} {
		s := Read(bg, f.asks("db/"+ask), db(exclude("*.txt")))
		if s.State != StateError || !strings.Contains(s.Err.Error(), "db/"+ask+" não está na origem") {
			t.Fatalf("%s: %s %v", ask, s.State, s.Err)
		}
		if strings.Contains(s.Err.Error(), "exclude") != excluded {
			t.Fatalf("%s: %v", ask, s.Err)
		}
	}
}

func TestReadLatestBeforeNameCheck(t *testing.T) {
	f := srv(t)
	f.put(t, "ok", 1)
	f.put(t, "HEAD", 2)
	s := read1(t, f.asks(), db(latest(1)))
	want(t, s, "HEAD")
	all(t, s, Refused)
}

func TestReadRefusedDirCountsOnce(t *testing.T) {
	f := srv(t)
	for _, n := range []string{".git/a", ".git/b", ".git/c"} {
		f.put(t, n, 3)
	}
	s := read1(t, f.asks(), db())
	want(t, s, ".git")
	all(t, s, Refused)
	want(t, read1(t, f.asks(), db(exclude(".git/"))))
	f.put(t, "novo", 2)
	f.put(t, "velho", 1)
	s = read1(t, f.asks(), db(latest(1)))
	want(t, s, ".git", "novo")
	if s.Items[0].Action != Refused || s.Left != 1 || s.AvailFiles != 2 {
		t.Fatalf("%+v", s)
	}
	want(t, read1(t, f.asks("db/novo"), db()), "novo")
	p := f.asks()
	p.T = twice{p.T}
	want(t, read1(t, p, db()), ".git", "novo", "velho")
}

func TestReadNegativeSize(t *testing.T) {
	f := srv(t)
	f.put(t, "x", 1)
	p := f.asks()
	p.T = listed{Transport: p.T, infos: []transport.Info{{Path: "a.log", Size: -1}, {Path: "b.log", Size: 3}}}
	p.Force = true
	s := read1(t, p, db())
	want(t, s, "a.log", "b.log")
	if s.Items[0].Action != Refused || s.Items[0].Reason != "tamanho inválido informado pelo servidor" {
		t.Fatalf("%+v", s.Items[0])
	}
	if s.AvailFiles != 2 || s.AvailBytes != 3 {
		t.Fatalf("%d %d", s.AvailFiles, s.AvailBytes)
	}
}

func TestReadCaseClash(t *testing.T) {
	f := srv(t)
	f.put(t, "x", 1)
	p := f.asks()
	p.T = listed{Transport: p.T, infos: []transport.Info{{Path: "A.log"}, {Path: "a.log"}}}
	s := read1(t, p, db())
	want(t, s, "A.log", "a.log")
	all(t, s, Refused)
	if s.Items[0].Reason != "outro nome só difere em maiúsculas ou em caracteres invisíveis" {
		t.Fatal(s.Items[0].Reason)
	}
}

func TestReadSkipsLinks(t *testing.T) {
	f := srv(t)
	f.put(t, "a", 1)
	link(t, t.TempDir(), filepath.Join(f.root, "src", "link"))
	s := read1(t, f.asks(), db())
	want(t, s, "a")
	if !slices.Equal(s.Skipped, []string{"link"}) || s.AvailFiles != 1 {
		t.Fatalf("%q %d", s.Skipped, s.AvailFiles)
	}
	if s := read1(t, f.asks("db/a"), db()); len(s.Skipped) != 0 {
		t.Fatal(s.Skipped)
	}
	f.put(t, "d/b", 1)
	link(t, t.TempDir(), filepath.Join(f.root, "src", "d", "link"))
	s = read1(t, f.asks("db/d"), db()) // dentro da pasta pedida segue só o aviso
	if want(t, s, "d/b"); !slices.Equal(s.Skipped, []string{"d/link"}) {
		t.Fatal(s.Skipped)
	}
	for _, ask := range [][]string{{"db/link"}, {"db/d", "db/d/link"}, {"db", "db/link"}} {
		s := Read(bg, f.asks(ask...), db())
		if s.State != StateError || !strings.Contains(s.Err.Error(), ask[len(ask)-1]+" é um link ou arquivo especial, que o pull não segue: peça o arquivo real") {
			t.Fatalf("%q: %s %v", ask, s.State, s.Err)
		}
	}
}

func TestReadMissingSource(t *testing.T) {
	f := srv(t)
	s := Read(bg, f.asks(), db())
	if s.State != StateError || !strings.Contains(s.Err.Error(), "não existe no servidor") {
		t.Fatal(s.State, s.Err)
	}
	for _, b := range []func(*config.PullSource){before, func(s *config.PullSource) { s.Hooks.Remote.Before = []string{"x"} }} {
		if s := Read(bg, f.asks(), db(b)); s.State != StateHook || s.Err != nil {
			t.Fatal(s.State, s.Err)
		}
	}
	gone := t.TempDir()
	link(t, gone, filepath.Join(f.root, "src"))
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	if s := Read(bg, f.asks(), db(before)); s.State != StateError {
		t.Fatal(s.State, s.Err)
	}
}

// cancelled é o SFTP cancelado no meio: devolve o erro cru da conexão.
type cancelled struct {
	transport.Transport
	stop context.CancelFunc
}

func (c cancelled) List(context.Context, string, func(string, bool) bool) ([]transport.Info, error) {
	c.stop()
	return nil, fs.ErrClosed
}

func TestReadCancelled(t *testing.T) {
	f := srv(t)
	f.put(t, "a", 1)
	ctx, stop := context.WithCancel(bg)
	p := f.asks()
	p.T = cancelled{p.T, stop}
	if s := Read(ctx, p, db()); s.State != StateError || !errors.Is(s.Err, context.Canceled) {
		t.Fatal(s.State, s.Err)
	}
}

func TestReadEmptyDir(t *testing.T) {
	f := srv(t)
	if err := os.MkdirAll(filepath.Join(f.root, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	want(t, read1(t, f.asks(), db()))
}

func TestReadNoMTime(t *testing.T) {
	f := srv(t)
	f.put(t, "x", 1)
	p := f.asks()
	p.T = listed{Transport: p.T, infos: []transport.Info{{Path: "a"}, {Path: "b"}}, noMTime: true}
	if s := Read(bg, p, db(latest(1))); s.State != StateError || !strings.Contains(s.Err.Error(), "--all") {
		t.Fatal(s.State, s.Err)
	}
	p.All = true
	want(t, read1(t, p, db(latest(1))), "a", "b")
}

func TestReadForce(t *testing.T) {
	f := srv(t)
	for _, n := range []string{"conflito", "pasta", "verifica", "igual"} {
		f.put(t, n, 1)
	}
	in := filepath.Join(f.project, "in")
	write(t, filepath.Join(in, "conflito"), "outro tamanho")
	write(t, filepath.Join(in, "pasta", "x"), "")
	write(t, filepath.Join(in, "verifica"), "xyz")
	write(t, filepath.Join(in, "igual"), "abc")
	fi, err := os.Lstat(filepath.Join(in, "igual"))
	if err != nil {
		t.Fatal(err)
	}
	f.reg.Set("igual", Rec{Size: 3, MTime: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), LocalSize: 3, LocalMTime: fi.ModTime()})
	p := f.asks()
	p.Force = true
	s := read1(t, p, db())
	want(t, s, "conflito", "igual", "pasta", "verifica")
	for i, w := range []struct {
		a     Action
		force bool
	}{{Download, true}, {Same, false}, {Conflict, false}, {Verify, true}} {
		if it := s.Items[i]; it.Action != w.a || it.Force != w.force {
			t.Fatalf("%s: %s %v", it.Remote.Path, it.Action, it.Force)
		}
	}
}

func TestReadDestLeavingProject(t *testing.T) {
	f := srv(t)
	f.put(t, "a", 1)
	out := t.TempDir()
	link(t, out, filepath.Join(f.project, "link"))
	for _, to := range []string{"link", "link/sub"} {
		s := Read(bg, f.asks(), db(func(s *config.PullSource) { s.To = to }))
		if s.State != StateError {
			t.Fatal(to, s.State, s.Err)
		}
	}
	if e, err := os.ReadDir(out); err != nil || len(e) != 0 {
		t.Fatal(e, err)
	}
}

func TestReadDestNotDir(t *testing.T) {
	f := srv(t)
	f.put(t, "a", 1)
	write(t, filepath.Join(f.project, "in"), "")
	for _, c := range [][2]string{{"src", "in"}, {"src", "in/x"}, {"src", "in/x/y"}, {"src/a", "in/x"}} {
		s := Read(bg, f.asks(), db(func(s *config.PullSource) { s.Path, s.To = c[0], c[1] }))
		if s.State != StateError || !strings.Contains(s.Err.Error(), "destino "+c[1]) || !strings.Contains(s.Err.Error(), "in existe e não é uma pasta") {
			t.Errorf("%v: %s %v", c, s.State, s.Err)
		}
	}
}

func TestReadPathInsideRefusedDir(t *testing.T) {
	f := srv(t)
	f.put(t, "s/.git/config", 1)
	s := Read(bg, f.asks("db/s/.git/config"), db())
	if s.State != StateError || !strings.Contains(s.Err.Error(), "a pasta s/.git foi recusada") ||
		!strings.Contains(s.Err.Error(), "nome reservado do git") || strings.Contains(s.Err.Error(), "não está na origem") {
		t.Fatal(s.State, s.Err)
	}
}

func TestReadRepeatedName(t *testing.T) {
	f := srv(t)
	f.put(t, "x", 1)
	p := f.asks()
	p.T = listed{Transport: p.T, infos: []transport.Info{
		{Path: "a", Size: 3}, {Path: "b", Size: 1}, {Path: "a", Size: 5}, {Path: "d", Dir: true}, {Path: "d", Size: 1},
		{Path: "l", Symlink: true}, {Path: "l", Symlink: true}}}
	s := read1(t, p, db())
	want(t, s, "a", "b", "d")
	for i, a := range []Action{Refused, Download, Refused} {
		if it := s.Items[i]; it.Action != a || (it.Reason == "nome repetido na listagem") != (a == Refused) {
			t.Fatalf("%+v", it)
		}
	}
	if s.AvailFiles != 3 || s.AvailBytes != 5 || !slices.Equal(s.Skipped, []string{"l"}) {
		t.Fatalf("%d %d %q", s.AvailFiles, s.AvailBytes, s.Skipped)
	}
	want(t, read1(t, p, db(latest(2))), "b", "d")
}

func TestAddBytesStopsAtMax(t *testing.T) {
	for _, c := range [][3]int64{{1, 2, 3}, {4, -1, 4}, {math.MaxInt64 - 1, 1, math.MaxInt64}, {math.MaxInt64, math.MaxInt64, math.MaxInt64}} {
		if got := AddBytes(c[0], c[1]); got != c[2] {
			t.Errorf("%d + %d = %d", c[0], c[1], got)
		}
	}
	f := srv(t)
	f.put(t, "x", 1)
	p := f.asks()
	p.T = listed{Transport: p.T, infos: []transport.Info{{Path: "a", Size: math.MaxInt64}, {Path: "b", Size: math.MaxInt64}}}
	if s := read1(t, p, db()); s.AvailBytes != math.MaxInt64 {
		t.Fatal(s.AvailBytes)
	}
}

func TestReadFileDestOccupied(t *testing.T) {
	f := srv(t)
	f.put(t, "a", 1)
	write(t, filepath.Join(f.project, "in"), "outro tamanho")
	all(t, read1(t, f.asks(), db(func(s *config.PullSource) { s.Path = "src/a" })), Conflict)
}

func TestReadLookError(t *testing.T) {
	f := srv(t)
	f.put(t, "sub/y", 1)
	if err := os.MkdirAll(filepath.Join(f.project, "in"), 0o755); err != nil {
		t.Fatal(err)
	}
	link(t, t.TempDir(), filepath.Join(f.project, "in", "sub"))
	if s := Read(bg, f.asks(), db()); s.State != StateError {
		t.Fatal(s.State, s.Err)
	}
}

// followed troca a resposta do Follow da raiz.
type followed struct {
	transport.Transport
	info transport.Info
}

func (f followed) Follow(context.Context, string) (transport.Info, error) { return f.info, nil }

func TestReadSpecial(t *testing.T) {
	f := srv(t)
	f.put(t, "x", 1)
	p := f.asks()
	p.T = listed{Transport: p.T, infos: []transport.Info{{Path: "a"}, {Path: "fifo", Special: true}}}
	s := read1(t, p, db())
	want(t, s, "a")
	if !slices.Equal(s.Skipped, []string{"fifo"}) || s.AvailFiles != 1 {
		t.Fatalf("%q %d", s.Skipped, s.AvailFiles)
	}
	p.T = followed{p.T, transport.Info{Special: true}}
	if s := Read(bg, p, db()); s.State != StateError || !strings.Contains(s.Err.Error(), "não é arquivo nem pasta") {
		t.Fatal(s.State, s.Err)
	}
}

func TestRecheck(t *testing.T) {
	f := t.TempDir()
	stat := func(name, content string) fs.FileInfo {
		write(t, filepath.Join(f, name), content)
		fi, err := os.Lstat(filepath.Join(f, name))
		if err != nil {
			t.Fatal(err)
		}
		return fi
	}
	a, bigger := stat("a", "x"), stat("maior", "xx")
	it := func(p string, local fs.FileInfo, act Action, force bool) Item {
		return Item{Remote: transport.Info{Path: p}, Local: local, Action: act, Force: force}
	}
	at := time.Unix(1, 0)
	if err := os.Chtimes(filepath.Join(f, "a"), at, at); err != nil {
		t.Fatal(err)
	}
	touched, err := os.Lstat(filepath.Join(f, "a"))
	if err != nil {
		t.Fatal(err)
	}
	plan := []Item{it("a", a, Download, true), it("v", a, Verify, true), it("w", a, Verify, true), it("sumido", nil, Download, false)}
	now := []Item{it("a", a, Download, true), it("novo", nil, Download, false), // cobertos, ou nada a cobrir
		it("v", a, Verify, true), it("w", touched, Verify, true), it("x", a, Verify, true), it("y", a, Verify, false),
		it("b", a, Download, true), it("a", bigger, Download, true), it("c", a, Conflict, false),
		it("a", touched, Download, true), it("sumido", a, Download, true)}
	Recheck(plan, now)
	if now[0].Action != Download || !now[0].Force || now[1].Action != Download {
		t.Fatalf("%+v", now[:2])
	}
	for n, i := range now[2:6] { // o verify que o plano não mostrou, ou de outro arquivo local, compara como sem --force
		if i.Action != Verify || i.Force != (n == 0) || i.Reason != "" {
			t.Fatalf("%+v", i)
		}
	}
	for _, i := range now[6:] {
		if i.Action != Conflict || i.Force || !strings.Contains(i.Reason, "mova ou apague o arquivo local") || strings.Contains(i.Reason, "--force") {
			t.Fatalf("%+v", i)
		}
	}
}

func TestReadWritesNothing(t *testing.T) {
	f := srv(t)
	for _, n := range []string{"a", "s/b", ".git/c", "HEAD"} {
		f.put(t, n, 1)
	}
	for _, src := range []*config.PullSource{
		db(), db(latest(1)), db(exclude("a")),
		db(func(s *config.PullSource) { s.To = "novo/fundo" }),
		db(func(s *config.PullSource) { s.Path, s.To = "src/a", "novo/a" }),
	} {
		read1(t, f.asks(), src)
	}
	read1(t, f.asks("db/s"), db())
	if s := Read(bg, f.asks(), db(before, func(s *config.PullSource) { s.Path = "falta" })); s.State != StateHook {
		t.Fatal(s.State, s.Err)
	}
	if e, err := os.ReadDir(f.project); err != nil || len(e) != 0 {
		t.Fatal(e, err)
	}
}

// O que está aberto noutro programa vale como está agora, também para o latest, e só se consulta o que o exclude deixou.
func TestReadSeesOpenFile(t *testing.T) {
	f := srv(t)
	for i, n := range []string{"a", "b", "c.tmp"} {
		f.put(t, n, i+1)
	}
	w, err := os.OpenFile(filepath.Join(f.root, "src", "a"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if _, err := w.WriteString("def"); err != nil {
		t.Fatal(err)
	}
	s := read1(t, f.asks(), db(latest(1), exclude("*.tmp")))
	if want(t, s, "a"); s.Items[0].Remote.Size != 6 || s.AvailBytes != 9 {
		t.Fatalf("%+v, %d bytes", s.Items[0].Remote, s.AvailBytes)
	}
}

// refresher é um transporte que consulta de novo o que listou.
type refresher struct {
	transport.Transport
	do func([]transport.Info) ([]transport.Info, error)
}

func (r refresher) Refresh(_ context.Context, _ string, in []transport.Info) ([]transport.Info, error) {
	return r.do(in)
}

func TestReadRefreshes(t *testing.T) {
	f := srv(t)
	for _, n := range []string{"a", "b", "c.tmp"} {
		f.put(t, n, 1)
	}
	p, asked := f.asks(), []string{}
	p.T = refresher{p.T, func(in []transport.Info) ([]transport.Info, error) {
		for _, i := range in {
			asked = append(asked, i.Path)
		}
		return in[1:], nil // "a" sumiu
	}}
	if s := read1(t, p, db(exclude("*.tmp"))); !slices.Equal(asked, []string{"a", "b"}) || !slices.Equal(relsOf(s), []string{"b"}) || s.AvailFiles != 1 {
		t.Fatalf("consultou %q, itens %q", asked, relsOf(s))
	}
	p.T = refresher{f.asks().T, func([]transport.Info) ([]transport.Info, error) { return nil, os.ErrPermission }}
	if s := Read(bg, p, db()); s.State != StateError || !errors.Is(s.Err, os.ErrPermission) {
		t.Fatal(s.State, s.Err)
	}
}

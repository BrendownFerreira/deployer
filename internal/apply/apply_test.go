package apply

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BrendownFerreira/deployer/internal/manifest"
	"github.com/BrendownFerreira/deployer/internal/plan"
	"github.com/BrendownFerreira/deployer/internal/transport"
	"github.com/BrendownFerreira/deployer/internal/transport/local"
)

// flaky injeta falhas e mede o paralelismo; o resto vai para o transporte local.
type flaky struct {
	transport.Transport
	failWrite, failRemove, failMkdir map[string]bool
	chmodErr                         error
	cur, max                         atomic.Int32
	delay                            time.Duration
	chmods                           atomic.Int32
	failStat                         bool
	noHasMode                        bool // simula FTP: Caps.Chmod true, mas a listagem não traz o modo
	degradeOnWrite                   bool // simula o SITE CHMOD que cai durante o Write: Caps.Chmod vira false
	chmodOff                         atomic.Bool
}

func (f *flaky) Caps() transport.Caps {
	c := f.Transport.Caps()
	if f.noHasMode {
		c.Chmod = true
	}
	if f.chmodOff.Load() {
		c.Chmod = false
	}
	return c
}

func (f *flaky) List(ctx context.Context, root string, prune func(string, bool) bool) ([]transport.Info, error) {
	l, err := f.Transport.List(ctx, root, prune)
	if f.noHasMode {
		for i := range l {
			l[i].HasMode, l[i].Mode = false, 0
		}
	}
	return l, err
}

func (f *flaky) Stat(ctx context.Context, p string) (transport.Info, error) {
	if f.failStat {
		return transport.Info{}, errBoom
	}
	return f.Transport.Stat(ctx, p)
}

var errBoom = errors.New("boom")

func (f *flaky) Write(ctx context.Context, p string, r io.Reader, mode uint32) error {
	n := f.cur.Add(1)
	defer f.cur.Add(-1)
	for {
		m := f.max.Load()
		if n <= m || f.max.CompareAndSwap(m, n) {
			break
		}
	}
	time.Sleep(f.delay)
	if f.degradeOnWrite {
		f.chmodOff.Store(true)
	}
	if f.failWrite[filepath.Base(p)] {
		return errBoom
	}
	return f.Transport.Write(ctx, p, r, mode)
}

func (f *flaky) Remove(ctx context.Context, p string) error {
	if f.failRemove[filepath.Base(p)] {
		return errBoom
	}
	return f.Transport.Remove(ctx, p)
}

func (f *flaky) Mkdir(ctx context.Context, p string) error {
	if f.failMkdir[filepath.Base(p)] {
		return errBoom
	}
	return f.Transport.Mkdir(ctx, p)
}

func (f *flaky) Chmod(ctx context.Context, p string, mode uint32) error {
	f.chmods.Add(1)
	if f.chmodErr != nil {
		return f.chmodErr
	}
	if f.noHasMode { // o FTP simulado aceita o chmod sem a ajuda do SO (no Windows o local recusa)
		return nil
	}
	return f.Transport.Chmod(ctx, p, mode)
}

// fixture grava os arquivos em src e devolve as entradas locais (hash = conteúdo, para ficar legível).
func fixture(t *testing.T, files map[string]string) (string, []manifest.Entry) {
	t.Helper()
	src := t.TempDir()
	dirs := map[string]bool{}
	var out []manifest.Entry
	for p, c := range files {
		full := filepath.Join(src, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
		out = append(out, manifest.Entry{Path: p, Kind: manifest.File, Size: int64(len(c)), Hash: c, Mode: "0644"})
		for d := filepath.ToSlash(filepath.Dir(p)); d != "."; d = filepath.ToSlash(filepath.Dir(d)) {
			dirs[d] = true
		}
	}
	for d := range dirs {
		out = append(out, manifest.Entry{Path: d, Kind: manifest.Dir, Mode: "0755"})
	}
	// ordem fixa: testes que fatiam a lista (loc[:1]) não podem depender da ordem do map.
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return src, out
}

// push faz o que o CLI faz: lista o destino, monta o plano e aplica.
func push(t *testing.T, tr transport.Transport, root, src string, local []manifest.Entry, prev *manifest.Manifest, conc int, mirror bool) (Result, *manifest.Manifest, plan.Plan) {
	t.Helper()
	list, err := tr.List(context.Background(), root, nil)
	if err != nil {
		t.Fatal(err)
	}
	remote := map[string]transport.Info{}
	for _, i := range list {
		remote[i.Path] = i
	}
	pl := plan.Build(plan.Input{Local: local, Prev: prev, Remote: remote, Caps: tr.Caps(), Mirror: mirror})
	res, m := Run(context.Background(), Params{T: tr, Root: root, Src: src, Plan: pl, Local: local, Prev: prev, Remote: remote, Concurrency: conc})
	return res, m, pl
}

func paths(m *manifest.Manifest) []string {
	var o []string
	for _, e := range m.Entries {
		o = append(o, e.Path)
	}
	return o
}

func root(t *testing.T) string { return filepath.ToSlash(filepath.Join(t.TempDir(), "site")) }

func TestApplyEndToEnd(t *testing.T) {
	src, local := fixture(t, map[string]string{"a.txt": "A", "d/b.txt": "BB"})
	dst := root(t)
	res, m, _ := push(t, local_(), dst, src, local, nil, 2, false)
	if len(res.Failed) != 0 || len(res.Uploaded) != 2 {
		t.Fatalf("res = %+v", res)
	}
	for p, want := range map[string]string{"a.txt": "A", "d/b.txt": "BB"} {
		b, err := os.ReadFile(filepath.Join(dst, filepath.FromSlash(p)))
		if err != nil || string(b) != want {
			t.Fatalf("%s: %q %v", p, b, err)
		}
	}
	if got := paths(m); !slices.Equal(got, []string{"a.txt", "d", "d/b.txt"}) {
		t.Fatalf("entries = %v", got)
	}
	if m.Format != 1 {
		t.Fatalf("format = %d", m.Format)
	}
	idx := m.Index()
	if idx["a.txt"].RSize != 1 || idx["a.txt"].RMTime.IsZero() || idx["d/b.txt"].RSize != 2 {
		t.Fatalf("stat não preenchido: %+v %+v", idx["a.txt"], idx["d/b.txt"])
	}
}

func local_() transport.Transport { return local.New(4) }

func TestApplyDeletes(t *testing.T) {
	src, loc := fixture(t, map[string]string{"a.txt": "A", "d/b.txt": "BB"})
	dst := root(t)
	tr := local_()
	_, m1, _ := push(t, tr, dst, src, loc, nil, 2, false)
	if err := os.Remove(filepath.Join(src, "a.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(src, "d")); err != nil {
		t.Fatal(err)
	}
	res, m2, _ := push(t, tr, dst, src, nil, m1, 2, false)
	if len(res.Failed) != 0 || !slices.Equal(res.Deleted, []string{"a.txt", "d/b.txt", "d"}) {
		t.Fatalf("res = %+v", res)
	}
	for _, p := range []string{"a.txt", "d"} {
		if _, err := os.Stat(filepath.Join(dst, p)); !os.IsNotExist(err) {
			t.Fatalf("%s ainda existe: %v", p, err)
		}
	}
	if len(m2.Entries) != 0 {
		t.Fatalf("entries = %v", paths(m2))
	}
}

func TestPartialFailureManifest(t *testing.T) {
	src, loc := fixture(t, map[string]string{"a.txt": "A", "b.txt": "B"})
	dst := root(t)
	tr := &flaky{Transport: local_(), failWrite: map[string]bool{"b.txt": true}}
	res, m, _ := push(t, tr, dst, src, loc, nil, 2, false)
	if len(res.Failed) != 1 || res.Failed[0].Path != "b.txt" || res.Failed[0].Op != "upload" {
		t.Fatalf("failed = %+v", res.Failed)
	}
	if got := paths(m); !slices.Equal(got, []string{"a.txt"}) {
		t.Fatalf("entries = %v", got)
	}
	// segundo Run, transporte normal: só b.txt é enviado.
	res2, m2, pl := push(t, tr.Transport, dst, src, loc, m, 2, false)
	if !slices.Equal(pl.Upload, []string{"b.txt"}) || !slices.Equal(res2.Uploaded, []string{"b.txt"}) || len(res2.Failed) != 0 {
		t.Fatalf("plan = %+v res = %+v", pl, res2)
	}
	if got := paths(m2); !slices.Equal(got, []string{"a.txt", "b.txt"}) {
		t.Fatalf("entries = %v", got)
	}
	// terceiro push: a.txt (não enviado) herdou RSize/RMTime do Prev, então nada muda.
	_, _, pl3 := push(t, tr.Transport, dst, src, loc, m2, 2, false)
	if !pl3.Empty() {
		t.Fatalf("plano do terceiro push devia ser vazio: %+v", pl3)
	}
}

func TestFailedUploadKeepsPrevEntry(t *testing.T) {
	src, loc := fixture(t, map[string]string{"a.txt": "A"})
	dst := root(t)
	tr := local_()
	_, m1, _ := push(t, tr, dst, src, loc, nil, 1, false)
	src2, loc2 := fixture(t, map[string]string{"a.txt": "A2"})
	res, m2, _ := push(t, &flaky{Transport: tr, failWrite: map[string]bool{"a.txt": true}}, dst, src2, loc2, m1, 1, false)
	if len(res.Failed) != 1 {
		t.Fatalf("res = %+v", res)
	}
	if e := m2.Index()["a.txt"]; e == nil || e.Hash != "A" {
		t.Fatalf("a entrada anterior devia ficar: %+v", e)
	}
}

func TestFailedDeleteKeepsEntry(t *testing.T) {
	src, loc := fixture(t, map[string]string{"a.txt": "A", "b.txt": "B"})
	dst := root(t)
	tr := local_()
	_, m1, _ := push(t, tr, dst, src, loc, nil, 1, false)
	os.Remove(filepath.Join(src, "a.txt"))
	os.Remove(filepath.Join(src, "b.txt"))
	res, m2, _ := push(t, &flaky{Transport: tr, failRemove: map[string]bool{"a.txt": true}}, dst, src, nil, m1, 1, false)
	if len(res.Failed) != 1 || res.Failed[0].Path != "a.txt" || res.Failed[0].Op != "delete" {
		t.Fatalf("res = %+v", res)
	}
	if got := paths(m2); !slices.Equal(got, []string{"a.txt"}) {
		t.Fatalf("entries = %v", got)
	}
}

func TestFailedRemoveDirIsWarningAndKeepsEntry(t *testing.T) {
	src, loc := fixture(t, map[string]string{"d/b.txt": "B"})
	dst := root(t)
	tr := local_()
	_, m1, _ := push(t, tr, dst, src, loc, nil, 1, false)
	os.RemoveAll(filepath.Join(src, "d"))
	res, m2, _ := push(t, &flaky{Transport: tr, failRemove: map[string]bool{"d": true}}, dst, src, nil, m1, 1, false)
	if len(res.Failed) != 0 || len(res.Warnings) != 1 {
		t.Fatalf("res = %+v", res)
	}
	if got := paths(m2); !slices.Equal(got, []string{"d"}) {
		t.Fatalf("entries = %v", got)
	}
}

func TestMkdirFailureSkipsChildren(t *testing.T) {
	src, loc := fixture(t, map[string]string{"a.txt": "A", "d/b.txt": "B", "d/e/c.txt": "C"})
	dst := root(t)
	tr := &flaky{Transport: local_(), noHasMode: true, failMkdir: map[string]bool{"d": true}} // chmod ligado em todo SO: no Unix o local já tem
	res, m, _ := push(t, tr, dst, src, loc, nil, 2, false)
	failed := map[string]string{}
	for _, f := range res.Failed {
		failed[f.Path] = f.Op
	}
	// d falha; d/e e os dois arquivos sob d são pulados (nada fica em silêncio).
	want := map[string]string{"d": "mkdir", "d/e": "skip", "d/b.txt": "skip", "d/e/c.txt": "skip"}
	if len(failed) != len(want) {
		t.Fatalf("failed = %+v", res.Failed)
	}
	for p, op := range want {
		if failed[p] != op {
			t.Fatalf("failed = %+v", res.Failed)
		}
	}
	if got := paths(m); !slices.Equal(got, []string{"a.txt"}) {
		t.Fatalf("entries = %v", got)
	}
}

func TestChmodUnsupportedWarnsOnce(t *testing.T) {
	src, loc := fixture(t, map[string]string{"a.txt": "A", "b.txt": "B"})
	dst := root(t)
	tr := &flaky{Transport: local_(), chmodErr: transport.ErrUnsupported}
	_, m1, _ := push(t, tr, dst, src, loc, nil, 1, false)
	p := plan.Plan{Chmod: []plan.Chmod{{Path: "a.txt", Mode: 0o600}, {Path: "b.txt", Mode: 0o600}}}
	res, _ := Run(context.Background(), Params{T: tr, Root: dst, Src: src, Plan: p, Local: loc, Prev: m1, Concurrency: 1})
	if len(res.Failed) != 0 || len(res.Warnings) != 1 || len(res.Chmodded) != 0 {
		t.Fatalf("res = %+v", res)
	}
	tr.chmodErr = errBoom
	res, _ = Run(context.Background(), Params{T: tr, Root: dst, Src: src, Plan: p, Local: loc, Prev: m1, Concurrency: 1})
	if len(res.Failed) != 2 || res.Failed[0].Op != "chmod" {
		t.Fatalf("res = %+v", res)
	}
}

func TestCancelledContextFailsRemaining(t *testing.T) {
	src, loc := fixture(t, map[string]string{"a.txt": "A", "b.txt": "B"})
	dst := root(t)
	tr := local_()
	remote := map[string]transport.Info{}
	pl := plan.Build(plan.Input{Local: loc, Remote: remote, Caps: tr.Caps()})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, m := Run(ctx, Params{T: tr, Root: dst, Src: src, Plan: pl, Local: loc, Concurrency: 2})
	if len(res.Failed) == 0 || len(res.Uploaded) != 0 {
		t.Fatalf("res = %+v", res)
	}
	if res.Failed[0].Path != dst || res.Failed[0].Op != "mkdir" {
		t.Fatalf("Mkdir(Root) não checou o ctx: %+v", res.Failed)
	}
	for _, f := range res.Failed {
		if f.Err != context.Canceled.Error() {
			t.Fatalf("failed = %+v", res.Failed)
		}
	}
	if len(m.Entries) != 0 {
		t.Fatalf("entries = %v", paths(m))
	}
}

func TestConcurrencyBound(t *testing.T) {
	files := map[string]string{}
	for _, n := range []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j"} {
		files[n+".txt"] = n
	}
	src, loc := fixture(t, files)
	tr := &flaky{Transport: local_(), delay: 20 * time.Millisecond}
	var mu sync.Mutex
	calls := 0
	remote := map[string]transport.Info{}
	pl := plan.Build(plan.Input{Local: loc, Remote: remote, Caps: tr.Caps()})
	res, _ := Run(context.Background(), Params{T: tr, Root: root(t), Src: src, Plan: pl, Local: loc, Concurrency: 3,
		Progress: func(op, path string) { mu.Lock(); calls++; mu.Unlock() }})
	if len(res.Uploaded) != 10 {
		t.Fatalf("res = %+v", res)
	}
	if m := tr.max.Load(); m > 3 || m < 2 {
		t.Fatalf("máximo simultâneo = %d, esperado 2..3", m)
	}
	if calls == 0 {
		t.Fatal("Progress não foi chamado")
	}
}

func TestRootMkdirFailureSkipsEverything(t *testing.T) {
	src, loc := fixture(t, map[string]string{"a.txt": "A", "d/b.txt": "B"})
	dst := root(t)
	tr := &flaky{Transport: local_(), noHasMode: true, failMkdir: map[string]bool{"site": true}} // chmod ligado em todo SO
	res, m, _ := push(t, tr, dst, src, loc, nil, 2, false)
	if len(res.Uploaded) != 0 || len(res.Failed) != 4 || len(m.Entries) != 0 {
		t.Fatalf("res = %+v entries = %v", res, paths(m))
	}
	if res.Failed[0].Path != dst || res.Failed[0].Op != "mkdir" {
		t.Fatalf("falha da raiz = %+v", res.Failed[0])
	}
}

func modes(m *manifest.Manifest) map[string]string {
	o := map[string]string{}
	for _, e := range m.Entries {
		o[e.Path] = e.Mode
	}
	return o
}

func TestFailedChmodIsNotRecorded(t *testing.T) {
	src, loc := fixture(t, map[string]string{"a.txt": "A"})
	dst := root(t)
	tr := &flaky{Transport: local_(), noHasMode: true}
	_, m1, _ := push(t, tr, dst, src, loc, nil, 1, false)

	// push 2: a.txt muda de modo (arquivo inalterado) e nasce a pasta n; todo chmod falha.
	src2, loc2 := fixture(t, map[string]string{"a.txt": "A", "n/x.txt": "X"})
	for i := range loc2 {
		if loc2[i].Path == "a.txt" {
			loc2[i].Mode = "0600"
		}
	}
	tr.chmodErr = errBoom
	res, m2, pl2 := push(t, tr, dst, src2, loc2, m1, 1, false)
	if len(pl2.Chmod) != 2 || len(res.Failed) != 2 {
		t.Fatalf("plan = %+v res = %+v", pl2, res)
	}
	md := modes(m2)
	if md["a.txt"] != "0644" || md["n"] == "0755" {
		t.Fatalf("modos não aplicados foram gravados: %v", md)
	}

	// push 3, chmod normal: o plano agenda os dois de novo (o destino não informa o modo).
	tr.chmodErr = nil
	res3, m3, pl3 := push(t, tr, dst, src2, loc2, m2, 1, false)
	if got := []string{pl3.Chmod[0].Path, pl3.Chmod[1].Path}; len(pl3.Chmod) != 2 || got[0] != "a.txt" || got[1] != "n" {
		t.Fatalf("plano 3 = %+v", pl3)
	}
	if len(res3.Chmodded) != 2 || modes(m3)["a.txt"] != "0600" || modes(m3)["n"] != "0755" {
		t.Fatalf("res = %+v modes = %v", res3, modes(m3))
	}
	_, _, pl4 := push(t, tr, dst, src2, loc2, m3, 1, false)
	if len(pl4.Chmod) != 0 {
		t.Fatalf("plano 4 = %+v", pl4)
	}
}

func TestGoneEntryIsDropped(t *testing.T) {
	// d era arquivo e vira pasta: Mkdir falha, o Delete do arquivo funciona. Não sobra nada em d.
	src, loc := fixture(t, map[string]string{"d": "F"})
	dst := root(t)
	tr := local_()
	_, m1, _ := push(t, tr, dst, src, loc, nil, 1, false)
	src2, loc2 := fixture(t, map[string]string{"d/x.txt": "X"})
	res, m2, _ := push(t, &flaky{Transport: tr, failMkdir: map[string]bool{"d": true}}, dst, src2, loc2, m1, 1, false)
	if !slices.Equal(res.Deleted, []string{"d"}) || len(m2.Entries) != 0 {
		t.Fatalf("res = %+v entries = %v", res, paths(m2))
	}
}

func TestSurvivingDirStaysInManifest(t *testing.T) {
	src, loc := fixture(t, map[string]string{"d/b.txt": "B"})
	dst := root(t)
	tr := local_()
	_, m1, _ := push(t, tr, dst, src, loc, nil, 1, false)
	if err := os.WriteFile(filepath.Join(dst, "d", "foreign.txt"), []byte("F"), 0o644); err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(filepath.Join(src, "d"))
	res, m2, pl := push(t, tr, dst, src, nil, m1, 1, false)
	if len(pl.RemoveDir) != 0 || len(res.Failed) != 0 || !slices.Equal(res.Deleted, []string{"d/b.txt"}) {
		t.Fatalf("plan = %+v res = %+v", pl, res)
	}
	if got := paths(m2); !slices.Equal(got, []string{"d"}) {
		t.Fatalf("entries = %v", got)
	}
}

func TestStatFailureAfterUploadWarns(t *testing.T) {
	src, loc := fixture(t, map[string]string{"a.txt": "A"})
	tr := &flaky{Transport: local_(), failStat: true}
	res, m, _ := push(t, tr, root(t), src, loc, nil, 1, false)
	if len(res.Failed) != 0 || len(res.Uploaded) != 1 || len(res.Warnings) != 1 {
		t.Fatalf("res = %+v", res)
	}
	if e := m.Index()["a.txt"]; e == nil || e.RSize != 0 {
		t.Fatalf("entrada = %+v", e)
	}
}

// I5: o chmod do Write degradou (FTP sem SITE CHMOD) e o envio seguiu sem modo. O manifesto não pode
// afirmar o modo desejado, senão o destino, que não informa modos, nunca recebe o chmod de novo.
func TestChmodDegradedDuringWriteIsNotRecorded(t *testing.T) {
	src, loc := fixture(t, map[string]string{"a.txt": "A", "b.txt": "B"})
	for i := range loc {
		loc[i].Mode = "0600"
	}
	dst := root(t)
	_, m0, _ := push(t, &flaky{Transport: local_(), noHasMode: true}, dst, src, loc[:1], nil, 1, false)
	if modes(m0)["a.txt"] != "0600" {
		t.Fatalf("modos = %v", modes(m0))
	}
	// a.txt muda de conteúdo e de modo (está no Prev); b.txt é novo. O chmod cai no primeiro Write.
	src2, loc2 := fixture(t, map[string]string{"a.txt": "A2", "b.txt": "B"})
	for i := range loc2 {
		loc2[i].Mode = "0640"
	}
	res, m1, _ := push(t, &flaky{Transport: local_(), noHasMode: true, degradeOnWrite: true}, dst, src2, loc2, m0, 1, false)
	if len(res.Uploaded) != 2 || len(res.Failed) != 0 {
		t.Fatalf("res = %+v", res)
	}
	if md := modes(m1); md["a.txt"] != "" || md["b.txt"] != "" {
		t.Fatalf("modos gravados = %v, quer os dois vazios: o arquivo novo não herda o modo do que ele substituiu", md)
	}
	// próxima sessão, com chmod funcionando: agenda o chmod dos dois e nada mais.
	_, _, pl := push(t, &flaky{Transport: local_(), noHasMode: true}, dst, src2, loc2, m1, 1, false)
	if len(pl.Chmod) != 2 || len(pl.Upload)+len(pl.Delete) != 0 {
		t.Fatalf("plano seguinte = %+v", pl)
	}
}

func TestManifestKeepsFilesEntries(t *testing.T) {
	src, _ := fixture(t, nil)
	prev := &manifest.Manifest{Entries: []manifest.Entry{{Path: ".env", Kind: manifest.File, Hash: "h", Mode: "0600", Files: true}}}
	_, m := Run(context.Background(), Params{T: local_(), Root: root(t), Src: src, Prev: prev, Concurrency: 1})
	if e := m.Index()[".env"]; e == nil || !e.Files {
		t.Fatalf("a entrada de files devia ficar: %+v", m.Entries)
	}
}

func TestUploadFromFilesSource(t *testing.T) {
	src, _ := fixture(t, nil)
	ext := filepath.Join(t.TempDir(), "segredo.env")
	if err := os.WriteFile(ext, []byte("SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	loc := []manifest.Entry{{Path: ".env", Kind: manifest.File, Hash: "h", Mode: "0600", Files: true}}
	run := func(dst string) Result {
		res, _ := Run(context.Background(), Params{T: local_(), Root: dst, Src: src, Local: loc, Files: map[string]string{".env": ext}, FilesKey: "send_as",
			Plan: plan.Plan{Upload: []string{".env"}}, Concurrency: 1})
		return res
	}
	dst := root(t)
	if res := run(dst); len(res.Failed) != 0 {
		t.Fatalf("res = %+v", res)
	}
	if b, err := os.ReadFile(filepath.Join(filepath.FromSlash(dst), ".env")); err != nil || string(b) != "SECRET" {
		t.Fatalf("destino = %q, %v", b, err)
	}
	os.Remove(ext)
	res := run(root(t))
	if len(res.Failed) != 1 || !strings.Contains(res.Failed[0].Err, `arquivo de send_as para ".env"`) || strings.Contains(res.Failed[0].Err, ext) {
		t.Fatalf("res = %+v", res)
	}
}

// A origem de files é uma pasta: Open passa e Read falha com *fs.PathError; o caminho local não pode sair.
func TestFilesReadErrorHidesLocalPath(t *testing.T) {
	src, _ := fixture(t, nil)
	ext := filepath.Join(t.TempDir(), "pasta-segredo")
	if err := os.Mkdir(ext, 0o755); err != nil {
		t.Fatal(err)
	}
	loc := []manifest.Entry{{Path: ".env", Kind: manifest.File, Hash: "h", Mode: "0600", Files: true}}
	res, _ := Run(context.Background(), Params{T: local_(), Root: root(t), Src: src, Local: loc, Files: map[string]string{".env": ext},
		Plan: plan.Plan{Upload: []string{".env"}}, Concurrency: 1})
	if len(res.Failed) != 1 || strings.Contains(res.Failed[0].Err, ext) || strings.Contains(res.Failed[0].Err, "pasta-segredo") {
		t.Fatalf("res = %+v", res)
	}
}

// O index antigo ainda aponta para app-1.js: com o envio do novo falhando, ele não pode sumir.
func TestFailedUploadPostponesDeletes(t *testing.T) {
	src, loc := fixture(t, map[string]string{"index.html": "1", "app-1.js": "1", "old/x.js": "x"})
	dst := root(t)
	tr := local_()
	_, m1, _ := push(t, tr, dst, src, loc, nil, 1, false)
	src2, loc2 := fixture(t, map[string]string{"index.html": "22", "app-2.js": "2"})
	res, m2, _ := push(t, &flaky{Transport: tr, failWrite: map[string]bool{"index.html": true}}, dst, src2, loc2, m1, 1, false)
	if len(res.Failed) != 1 || len(res.Deleted) != 0 || len(res.Warnings) != 1 {
		t.Fatalf("res = %+v", res)
	}
	if got := paths(m2); !slices.Equal(got, []string{"app-1.js", "app-2.js", "index.html", "old", "old/x.js"}) {
		t.Fatalf("entries = %v", got)
	}
	res, _, _ = push(t, tr, dst, src2, loc2, m2, 1, false) // o push seguinte conclui
	if len(res.Failed) != 0 || !slices.Equal(res.Deleted, []string{"app-1.js", "old/x.js", "old"}) {
		t.Fatalf("2º push = %+v", res)
	}
}

// Trocar arquivo por pasta (ou o inverso) falha no 1º push e só converge se o antigo sair.
func TestFileDirSwapStillConverges(t *testing.T) {
	for name, c := range map[string][2]map[string]string{
		"arquivo vira pasta": {{"x": "1"}, {"x/a": "2"}},
		"pasta vira arquivo": {{"x/a": "1"}, {"x": "2"}},
	} {
		src, loc := fixture(t, c[0])
		dst := root(t)
		tr := local_()
		_, m, _ := push(t, tr, dst, src, loc, nil, 1, false)
		src, loc = fixture(t, c[1])
		_, m, _ = push(t, tr, dst, src, loc, m, 1, false)
		res, _, _ := push(t, tr, dst, src, loc, m, 1, false)
		if len(res.Failed) != 0 || len(res.Uploaded) != 1 {
			t.Errorf("%s: %+v", name, res)
		}
	}
}

// Ctrl-C num deploy grande: decidir o que adiar não pode custar falhas × exclusões.
func TestPostponeScales(t *testing.T) {
	const n = 10000
	var pl plan.Plan
	for i := range n {
		pl.Upload = append(pl.Upload, fmt.Sprintf("novo/%d", i))
		pl.Delete = append(pl.Delete, fmt.Sprintf("velho/%d", i))
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	res, _ := Run(ctx, Params{T: local_(), Root: root(t), Plan: pl, Concurrency: 4})
	if d := time.Since(start); d > 3*time.Second || len(res.Warnings) != 1 {
		t.Fatalf("%v, avisos %v", d, res.Warnings)
	}
}

// Cota cheia: só apagar o antigo libera o espaço do novo, e ForceDelete é a saída.
func TestForceDeleteDespiteFailure(t *testing.T) {
	src, loc := fixture(t, map[string]string{"app-1.js": "1"})
	dst := root(t)
	tr := local_()
	_, m, _ := push(t, tr, dst, src, loc, nil, 1, false)
	src, loc = fixture(t, map[string]string{"app-2.js": "2"})
	remote := map[string]transport.Info{"app-1.js": {Path: "app-1.js", Size: 1}}
	pl := plan.Build(plan.Input{Local: loc, Prev: m, Remote: remote, Caps: tr.Caps()})
	res, _ := Run(context.Background(), Params{T: &flaky{Transport: tr, failWrite: map[string]bool{"app-2.js": true}},
		Root: dst, Src: src, Plan: pl, Local: loc, Prev: m, Remote: remote, Concurrency: 1, ForceDelete: true})
	if len(res.Failed) != 1 || !slices.Equal(res.Deleted, []string{"app-1.js"}) {
		t.Fatalf("res = %+v", res)
	}
}

// cancelMkdir cancela logo depois de criar a pasta d: a troca de dono dela nem é tentada.
type cancelMkdir struct {
	transport.Transport
	cancel context.CancelFunc
}

func (c cancelMkdir) Mkdir(ctx context.Context, p string) error {
	err := c.Transport.Mkdir(ctx, p)
	if strings.HasSuffix(p, "/d") {
		c.cancel()
	}
	return err
}

func TestChownCancelledStaysPending(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, man := Run(ctx, Params{T: cancelMkdir{local_(), cancel}, Root: root(t), Local: []manifest.Entry{{Path: "d", Kind: manifest.Dir, Mode: "0755"}},
		Plan: plan.Plan{Mkdir: []string{"d"}, Chown: []plan.Chown{{Path: "d", UID: 1, GID: -1}}}})
	if len(man.Entries) != 1 || !man.Entries[0].Chown {
		t.Errorf("%+v", man.Entries)
	}
}

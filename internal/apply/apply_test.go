package apply

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Br3n0k/deployer/internal/manifest"
	"github.com/Br3n0k/deployer/internal/plan"
	"github.com/Br3n0k/deployer/internal/transport"
	"github.com/Br3n0k/deployer/internal/transport/local"
)

// flaky injeta falhas e mede o paralelismo; o resto vai para o transporte local.
type flaky struct {
	transport.Transport
	failWrite, failRemove, failMkdir map[string]bool
	chmodErr                         error
	cur, max                         atomic.Int32
	delay                            time.Duration
	chmods                           atomic.Int32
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
	tr := &flaky{Transport: local_(), failMkdir: map[string]bool{"d": true}}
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
	tr := &flaky{Transport: local_(), failMkdir: map[string]bool{"site": true}}
	res, m, _ := push(t, tr, dst, src, loc, nil, 2, false)
	if len(res.Uploaded) != 0 || len(res.Failed) != 4 || len(m.Entries) != 0 {
		t.Fatalf("res = %+v entries = %v", res, paths(m))
	}
}

package pull

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/transport"
	"github.com/BrendownFerreira/deployer/internal/transport/local"
)

// byPath troca o Fetch do caminho (relativo à origem) que estiver em hook e anota o que foi pedido.
type byPath struct {
	transport.Transport
	root      string
	hook      map[string]func(ctx context.Context) (bool, error)
	mu        sync.Mutex
	asked     []string
	cur, most atomic.Int32
}

func (b *byPath) Fetch(ctx context.Context, p string, want transport.Info, dst transport.Sink) (bool, error) {
	rel := strings.TrimPrefix(p, b.root+"/srv/")
	b.mu.Lock()
	b.asked = append(b.asked, rel)
	b.mu.Unlock()
	n := b.cur.Add(1)
	defer b.cur.Add(-1)
	for m := b.most.Load(); n > m && !b.most.CompareAndSwap(m, n); m = b.most.Load() {
	}
	time.Sleep(10 * time.Millisecond)
	if h := b.hook[rel]; h != nil {
		return h(ctx)
	}
	return b.Transport.Fetch(ctx, p, want, dst)
}

type xferFx struct {
	dir string
	tr  *byPath
	s   *Source
	d   *Dest
	reg *Registry
}

// xfer: cada rel existe no servidor (dir/srv) com o próprio nome como conteúdo, para baixar em dir/in.
func xfer(t *testing.T, rels ...string) *xferFx {
	t.Helper()
	dir := t.TempDir()
	root := filepath.ToSlash(dir)
	x := &xferFx{dir: dir,
		tr:  &byPath{Transport: local.New(1), root: root, hook: map[string]func(context.Context) (bool, error){}},
		s:   &Source{Cfg: &config.PullSource{Path: "srv", To: "in"}},
		reg: OpenRegistry(t.TempDir(), Key{}),
	}
	for _, rel := range rels {
		p := filepath.Join(dir, "srv", filepath.FromSlash(rel))
		write(t, p, rel)
		info, err := x.tr.Stat(bg, filepath.ToSlash(p))
		if err != nil {
			t.Fatal(err)
		}
		info.Path = rel
		x.s.Items = append(x.s.Items, Item{Remote: info, Action: Download})
	}
	var err error
	if x.d, err = OpenDest(dir, "in"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { x.d.Close() })
	return x
}

func (x *xferFx) path(rel string) string { return filepath.Join(x.dir, "in", filepath.FromSlash(rel)) }

func (x *xferFx) run(ctx context.Context, concurrency int) ([]Outcome, error) {
	return Transfer(ctx, x.tr, x.tr.root, x.s, x.d, x.reg, concurrency, nil)
}

// arrived confere que os Outcome sem erro são want, que o registro tem só eles e que não sobrou temporário.
func (x *xferFx) arrived(t *testing.T, out []Outcome, want ...string) {
	t.Helper()
	var ok []string
	for _, o := range out {
		if o.Err == nil {
			ok = append(ok, o.Item.Remote.Path)
		}
	}
	if !slices.Equal(ok, want) {
		t.Fatalf("chegaram %v, quero %v (%+v)", ok, want, out)
	}
	for _, i := range x.s.Items {
		if rel := i.Remote.Path; (x.reg.Get(rel) != nil) != slices.Contains(want, rel) {
			t.Fatalf("registro de %s: %v", rel, x.reg.Get(rel))
		}
	}
	filepath.WalkDir(x.dir, func(p string, _ fs.DirEntry, _ error) error {
		if transport.IsTemp(filepath.ToSlash(p)) {
			t.Errorf("sobrou %s", p)
		}
		return nil
	})
}

func TestTransferDownloadsAndRecords(t *testing.T) {
	x := xfer(t, "a", "b", "c", "d/e", "f", "g", "h")
	x.s.Items[5].Action = Same
	x.s.Items[6].Action = Conflict
	var done []Outcome // sem trava de propósito: done é chamado em série
	out, err := Transfer(bg, x.tr, x.tr.root, x.s, x.d, x.reg, 3, func(o Outcome) { done = append(done, o) })
	if err != nil || len(out) != 5 || len(done) != 5 {
		t.Fatalf("%v, %d, %d", err, len(out), len(done))
	}
	x.arrived(t, out, "a", "b", "c", "d/e", "f")
	for _, o := range out {
		r, rec := o.Item.Remote, x.reg.Get(o.Item.Remote.Path)
		fi, err := os.Lstat(x.path(r.Path))
		if err != nil || rec.Size != r.Size || !rec.MTime.Equal(r.MTime) || rec.LocalSize != fi.Size() || !rec.LocalMTime.Equal(fi.ModTime()) {
			t.Fatalf("%s: %+v x %+v, %v", r.Path, rec, r, err)
		}
	}
	slices.Sort(x.tr.asked)
	if !slices.Equal(x.tr.asked, []string{"a", "b", "c", "d/e", "f"}) || x.tr.most.Load() > 3 || x.tr.most.Load() < 2 {
		t.Fatalf("pedidos %v, %d ao mesmo tempo", x.tr.asked, x.tr.most.Load())
	}
}

func TestTransferVerifySameIsRecorded(t *testing.T) {
	x := xfer(t, "a")
	write(t, x.path("a"), "a")
	it := &x.s.Items[0]
	it.Local, _ = os.Lstat(x.path("a"))
	it.Action = Verify
	out, err := x.run(bg, 1)
	if err != nil || len(out) != 1 || out[0].Err != nil || !out[0].Got.Same {
		t.Fatalf("%+v, %v", out, err)
	}
	if got := Classify(it.Remote, it.Local, x.reg.Get("a")); got.Action != Same {
		t.Fatalf("de novo: %v", got.Action)
	}
}

func TestTransferGrewKeepsListedSize(t *testing.T) {
	x := xfer(t, "a")
	r := x.s.Items[0].Remote
	x.tr.hook["a"] = func(context.Context) (bool, error) { return true, nil }
	out, err := x.run(bg, 1)
	if err != nil || len(out) != 1 || out[0].Err != nil || !out[0].Got.Grew {
		t.Fatalf("%+v, %v", out, err)
	}
	rec := x.reg.Get("a")
	if rec.Size != r.Size {
		t.Fatalf("registro %+v", rec)
	}
	r.Size++
	fi, _ := os.Lstat(x.path("a"))
	if got := Classify(r, fi, rec); got.Action != Download {
		t.Fatalf("maior no servidor: %v", got.Action)
	}
}

func TestTransferKeepsGoingAfterFileError(t *testing.T) {
	x := xfer(t, "a", "b", "c")
	x.tr.hook["b"] = func(context.Context) (bool, error) { return false, transport.ErrShort }
	out, err := x.run(bg, 1)
	if err != nil || len(out) != 3 || !errors.Is(out[1].Err, transport.ErrShort) {
		t.Fatalf("%+v, %v", out, err)
	}
	x.arrived(t, out, "a", "c")

	x = xfer(t, "a", "f/x", "g")
	write(t, x.path("f"), "arquivo no lugar da pasta")
	out, err = x.run(bg, 1)
	if err != nil || len(out) != 3 || out[1].Err == nil {
		t.Fatalf("pasta: %+v, %v", out, err)
	}
	x.arrived(t, out, "a", "g")

	if runtime.GOOS != "windows" {
		return
	}
	x = xfer(t, "a", "b", "c")
	write(t, x.path("b"), "velho")
	x.s.Items[1].Local, _ = os.Lstat(x.path("b"))
	f, err := os.Open(x.path("b"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	out, err = x.run(bg, 1)
	if err != nil || len(out) != 3 || out[1].Err == nil || read(t, x.path("b")) != "velho" {
		t.Fatalf("aberto: %+v, %v", out, err)
	}
	x.arrived(t, out, "a", "c")
}

func TestTransferStopsOnLostSinkAndCancel(t *testing.T) {
	for _, want := range []error{transport.ErrLost, transport.ErrSink, context.Canceled} {
		x := xfer(t, "a", "b", "c", "d")
		ctx, cancel := context.WithCancel(bg)
		defer cancel()
		x.tr.hook["b"] = func(context.Context) (bool, error) {
			if want == context.Canceled {
				cancel()
				return false, errors.New("conexão fechada") // o SFTP e o FTP nem sempre devolvem ctx.Err()
			}
			return false, want
		}
		out, err := x.run(ctx, 1)
		if !errors.Is(err, want) || !slices.Equal(x.tr.asked, []string{"a", "b"}) {
			t.Fatalf("%v: err = %v, pedidos %v", want, err, x.tr.asked)
		}
		if n := map[bool]int{true: 1, false: 2}[want == context.Canceled]; len(out) != n {
			t.Fatalf("%v: %+v", want, out)
		}
		x.arrived(t, out, "a")
	}
}

// Quem estava baixando quando a rede caiu não vira uma segunda falha.
func TestTransferDropsInterrupted(t *testing.T) {
	x := xfer(t, "a", "b")
	started := make(chan struct{})
	x.tr.hook["a"] = func(ctx context.Context) (bool, error) {
		close(started)
		<-ctx.Done()
		return false, errors.New("conexão fechada")
	}
	x.tr.hook["b"] = func(context.Context) (bool, error) {
		<-started
		return false, transport.ErrLost
	}
	out, err := x.run(bg, 2)
	if !errors.Is(err, transport.ErrLost) || len(out) != 1 || out[0].Item.Remote.Path != "b" {
		t.Fatalf("%+v, %v", out, err)
	}
}

// drop é uma queda cujo errors.Is passa por meet, para os workers chegarem juntos aonde a parada é decidida.
type drop struct{ meet func() }

func (d *drop) Error() string { return "caiu" }
func (d *drop) Is(target error) bool {
	d.meet()
	return target == transport.ErrLost
}

func TestTransferSameDropIsOneFailure(t *testing.T) {
	x := xfer(t, "a", "b")
	var both sync.WaitGroup
	both.Add(2)
	var n atomic.Int32
	// o mesmo valor nos dois, como o de transport.Lost sobre uma causa só
	same := &drop{func() {
		if n.Add(1) <= 2 {
			both.Done()
			both.Wait()
		}
	}}
	for _, rel := range []string{"a", "b"} {
		x.tr.hook[rel] = func(context.Context) (bool, error) { return false, same }
	}
	out, err := x.run(bg, 2)
	if !errors.Is(err, transport.ErrLost) || len(out) != 1 || !errors.Is(out[0].Err, transport.ErrLost) {
		t.Fatalf("%+v, %v", out, err)
	}
}

// O que chega inteiro depois da queda dos outros vale, e o próximo pull não o baixa de novo.
func TestTransferRecordsArrivalAfterStop(t *testing.T) {
	x := xfer(t, "a", "b")
	started := make(chan struct{})
	x.tr.hook["a"] = func(ctx context.Context) (bool, error) {
		close(started)
		<-ctx.Done()
		return false, nil
	}
	x.tr.hook["b"] = func(context.Context) (bool, error) {
		<-started
		return false, transport.ErrLost
	}
	out, err := x.run(bg, 2)
	if !errors.Is(err, transport.ErrLost) || len(out) != 2 {
		t.Fatalf("%+v, %v", out, err)
	}
	x.arrived(t, out, "a")
}

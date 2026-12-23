package sftp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	psftp "github.com/pkg/sftp"

	"github.com/BrendownFerreira/deployer/internal/transport"
)

// bigFile é um arquivo sintético: o servidor não guarda nenhum byte.
type bigFile struct {
	size  int64        // o que o stat mostra
	block int          // teto de bytes por leitura; 0 = sem teto
	stop  int64        // a leitura acaba aqui enquanto early > 0
	early atomic.Int32 // quantas aberturas ainda acabam antes da hora
	grown int64        // o arquivo já vai até aqui para quem lê a partir de size
	open  func()       // chamada a cada abertura
}

func bigByte(off int64) byte { return byte(off * 31 >> 7) }

type bigReader struct {
	size  int64
	block int
	grown int64
}

func (r bigReader) ReadAt(b []byte, off int64) (int, error) {
	if off >= r.size {
		r.size = r.grown
	}
	if off >= r.size {
		return 0, io.EOF
	}
	if r.block > 0 {
		b = b[:min(len(b), r.block)]
	}
	n := int(min(int64(len(b)), r.size-off))
	for i := range b[:n] {
		b[i] = bigByte(off + int64(i))
	}
	return n, nil
}

func (f *bigFile) Fileread(*psftp.Request) (io.ReaderAt, error) {
	if f.open != nil {
		f.open()
	}
	if f.early.Add(-1) >= 0 {
		return bigReader{size: f.stop, block: f.block}, nil
	}
	return bigReader{f.size, f.block, f.grown}, nil
}

type bigInfo struct{ size int64 }

func (bigInfo) Name() string       { return "big" }
func (i bigInfo) Size() int64      { return i.size }
func (bigInfo) Mode() os.FileMode  { return 0o644 }
func (bigInfo) ModTime() time.Time { return time.Unix(1700000000, 0) }
func (bigInfo) IsDir() bool        { return false }
func (bigInfo) Sys() any           { return nil }

func (i bigInfo) ListAt(o []os.FileInfo, off int64) (int, error) {
	if off > 0 {
		return 0, io.EOF
	}
	return copy(o, []os.FileInfo{i}), io.EOF
}

func (f *bigFile) Filelist(*psftp.Request) (psftp.ListerAt, error) { return bigInfo{f.size}, nil }

// bigVia serve /big atrás do proxy e devolve o transporte e o Info listado.
func bigVia(t *testing.T, f *bigFile, stall time.Duration) (*client, *proxy, transport.Info) {
	t.Helper()
	tr, px := viaProxy(t, srvOpts{big: f}, func(o *Options) { o.Stall = stall })
	return tr.(*client), px, transport.Info{Path: "big", Size: f.size, MTime: time.Unix(1700000000, 0), HasMTime: true}
}

func sink(t *testing.T) *os.File {
	t.Helper()
	d, err := os.Create(filepath.Join(t.TempDir(), "d"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func checkBig(d *os.File, size int64) error {
	b, err := os.ReadFile(d.Name())
	if err != nil {
		return err
	}
	if int64(len(b)) != size {
		return fmt.Errorf("%d bytes, quero %d", len(b), size)
	}
	for i := range b {
		if b[i] != bigByte(int64(i)) {
			return fmt.Errorf("byte %d errado", i)
		}
	}
	return nil
}

func TestFetchRestartsAfterDrop(t *testing.T) {
	tr, px, want := bigVia(t, &bigFile{size: 24 << 20}, 0)
	time.AfterFunc(60*time.Millisecond, px.cut)
	var wg sync.WaitGroup
	for range 4 {
		d := sink(t)
		wg.Go(func() {
			grew, err := tr.Fetch(bg, "/big", want, d)
			if err == nil {
				err = checkBig(d, want.Size)
			}
			if err != nil || grew {
				t.Errorf("grew=%v err=%v", grew, err)
			}
		})
	}
	wg.Wait()
	if n := px.dials.Load(); n != 2 {
		t.Errorf("conexões = %d, quero 2: a cópia terminou antes do corte?", n)
	}
}

func TestFetchLostWhenServerIsGone(t *testing.T) {
	tr, px := viaProxy(t, srvOpts{big: &bigFile{size: 200 << 20}}, func(o *Options) { o.Reconnect = 700 * time.Millisecond })
	time.AfterFunc(50*time.Millisecond, func() { px.ln.Close(); px.cut() })
	_, err := tr.(*client).Fetch(bg, "/big", transport.Info{Size: 200 << 20}, sink(t))
	if !errors.Is(err, transport.ErrLost) {
		t.Fatalf("err = %v, quero ErrLost", err)
	}
	if _, err := tr.List(bg, "/", nil); !errors.Is(err, transport.ErrLost) {
		t.Fatalf("List depois da queda = %v, quero ErrLost", err)
	}
}

// Um bloco por ida e volta levaria 256 idas (10 s).
func TestFetchAsksManyBlocksAtOnce(t *testing.T) {
	tr, px, want := bigVia(t, &bigFile{size: 8<<20 + 5}, 0)
	px.lag.Store(int64(20 * time.Millisecond))
	d := sink(t)
	t0 := time.Now()
	if _, err := tr.Fetch(bg, "/big", want, d); err != nil {
		t.Fatal(err)
	}
	if el := time.Since(t0); el > 5*time.Second {
		t.Fatalf("8 MB com 40 ms de ida e volta levaram %v", el)
	}
	if err := checkBig(d, want.Size); err != nil {
		t.Fatal(err)
	}
}

func TestFetchCancelFreesFrozenRead(t *testing.T) {
	tr, px, want := bigVia(t, &bigFile{size: 1 << 30}, time.Minute)
	ctx, cancel := context.WithCancel(bg)
	var t0 time.Time
	time.AfterFunc(50*time.Millisecond, px.freeze)
	time.AfterFunc(250*time.Millisecond, func() { t0 = time.Now(); cancel() })
	_, err := tr.Fetch(ctx, "/big", want, sink(t))
	if !errors.Is(err, context.Canceled) || time.Since(t0) > 2*time.Second {
		t.Fatalf("err = %v, voltou %v depois do cancelamento", err, time.Since(t0))
	}
}

func TestFetchInterruptedRepeatsOnSameConnection(t *testing.T) {
	for early, wantErr := range map[int32]error{2: nil, 3: transport.ErrShort} {
		f := &bigFile{size: 1 << 20, stop: 300 << 10}
		f.early.Store(early)
		tr, px, want := bigVia(t, f, 0)
		d := sink(t)
		_, err := tr.Fetch(bg, "/big", want, d)
		if !errors.Is(err, wantErr) || errors.Is(err, transport.ErrLost) {
			t.Fatalf("%d cópias interrompidas: %v, quero %v", early, err, wantErr)
		}
		if err == nil {
			if err := checkBig(d, want.Size); err != nil {
				t.Fatal(err)
			}
		}
		if n := px.dials.Load(); n != 1 {
			t.Fatalf("conexões = %d: a cópia interrompida derrubou a conexão de todos", n)
		}
	}
}

// Blocos de 16 KB: o WriteTo grava 1 MB de um arquivo de 2 MB, com buracos, e a contagem bate com o listado.
func TestFetchShortBlocksFail(t *testing.T) {
	tr, _, want := bigVia(t, &bigFile{size: 2 << 20, block: 16 << 10}, 0)
	want.Size = 1 << 20
	if grew, err := tr.Fetch(bg, "/big", want, sink(t)); err == nil {
		t.Fatalf("aceitou conteúdo com buracos (grew=%v)", grew)
	}
}

// O último bloco listado vem curto e, no pedido seguinte, o arquivo já cresceu: não é buraco.
func TestFetchGrowsAfterShortLastBlock(t *testing.T) {
	tr, _, want := bigVia(t, &bigFile{size: 40000, grown: 200000}, 0)
	d := sink(t)
	grew, err := tr.Fetch(bg, "/big", want, d)
	if err == nil {
		err = checkBig(d, want.Size)
	}
	if err != nil || !grew {
		t.Fatalf("grew=%v err=%v", grew, err)
	}
}

func TestFetchLostOnThirdDrop(t *testing.T) {
	var px *proxy
	f := &bigFile{size: 1 << 20, open: func() { px.cut() }}
	tr, px, want := bigVia(t, f, 0)
	_, err := tr.Fetch(bg, "/big", want, sink(t))
	if n := px.dials.Load(); !errors.Is(err, transport.ErrLost) || n != 3 {
		t.Fatalf("err = %v com %d conexões, quero ErrLost com 3", err, n)
	}
}

func TestListCanceledIsNotLost(t *testing.T) {
	tr, _, _ := bigVia(t, &bigFile{size: 1}, 0)
	ctx, cancel := context.WithCancel(bg)
	cancel()
	if _, err := tr.List(ctx, "/", nil); !errors.Is(err, context.Canceled) || errors.Is(err, transport.ErrLost) {
		t.Fatalf("err = %v", err)
	}
}

type pipeInfo struct{ bigInfo }

func (pipeInfo) Mode() os.FileMode { return os.ModeNamedPipe | 0o644 }

func TestInfoSpecial(t *testing.T) {
	if !info("p", pipeInfo{}).Special || info("f", bigInfo{}).Special {
		t.Fatal("só o pipe é Special")
	}
}

type fullDisk struct{ *os.File }

func (fullDisk) Write([]byte) (int, error) { return 0, io.ErrUnexpectedEOF } // o pior caso: parece queda de rede

func TestFetchSinkErrorIsNotNetwork(t *testing.T) {
	tr, px, want := bigVia(t, &bigFile{size: 1 << 20}, 0)
	_, err := tr.Fetch(bg, "/big", want, fullDisk{sink(t)})
	if !errors.Is(err, transport.ErrSink) || errors.Is(err, transport.ErrLost) || px.dials.Load() != 1 {
		t.Fatalf("err = %v, conexões = %d", err, px.dials.Load())
	}
}

// A origem pode ser um link para o arquivo ("ultimo.sql.gz"): a conferência do fim olha o alvo dele.
func TestFetchThroughLink(t *testing.T) {
	c, _ := viaProxy(t, srvOpts{}, nil)
	tr := c.(*client)
	if err := tr.Write(bg, "/w/a", strings.NewReader("conteúdo"), 0); err != nil {
		t.Fatal(err)
	}
	err := tr.do(bg, func(l *link) error { return l.c.Symlink("/w/a", "/w/ultimo") })
	if err != nil {
		t.Fatal(err)
	}
	if i, err := tr.Stat(bg, "/w/ultimo"); err != nil || !i.Symlink {
		t.Fatalf("Stat = %+v, %v", i, err)
	}
	want, err := tr.Follow(bg, "/w/ultimo")
	if err != nil || want.Symlink || want.Size != int64(len("conteúdo")) {
		t.Fatalf("Follow = %+v, %v", want, err)
	}
	if grew, err := tr.Fetch(bg, "/w/ultimo", want, sink(t)); grew || err != nil {
		t.Fatalf("Fetch = %v, %v", grew, err)
	}
}

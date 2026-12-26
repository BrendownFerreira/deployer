package sftp

import (
	"context"
	"errors"
	psftp "github.com/pkg/sftp"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BrendownFerreira/deployer/internal/state"
	"github.com/BrendownFerreira/deployer/internal/transport"
)

// proxy fica entre o cliente e o servidor de teste para derrubar ou congelar a rede.
type proxy struct {
	ln     net.Listener
	port   int
	dials  atomic.Int32
	delay  atomic.Int64 // atraso de cada sentido
	lag    atomic.Int64 // latência de cada sentido, sem limitar a banda
	mu     sync.Mutex
	conns  []net.Conn
	frozen []*atomic.Bool
}

func newProxy(t *testing.T, to string) *proxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &proxy{ln: ln, port: ln.Addr().(*net.TCPAddr).Port}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			s, err := net.Dial("tcp", to)
			if err != nil {
				c.Close()
				continue
			}
			p.dials.Add(1)
			fz := new(atomic.Bool)
			p.mu.Lock()
			p.conns, p.frozen = append(p.conns, c, s), append(p.frozen, fz)
			p.mu.Unlock()
			pipe := func(dst, src net.Conn) {
				type packet struct {
					b  []byte
					at time.Time
				}
				q := make(chan packet, 1<<14)
				defer close(q)
				go func() {
					defer dst.Close()
					for k := range q {
						time.Sleep(time.Until(k.at))
						dst.Write(k.b)
					}
				}()
				for {
					b := make([]byte, 32<<10)
					n, err := src.Read(b)
					if err != nil {
						return
					}
					time.Sleep(time.Duration(p.delay.Load()))
					if !fz.Load() { // congelada: engole tudo sem fechar
						q <- packet{b[:n], time.Now().Add(time.Duration(p.lag.Load()))}
					}
				}
			}
			go pipe(s, c)
			go pipe(c, s)
		}
	}()
	t.Cleanup(func() { ln.Close(); p.cut() })
	return p
}

// cut fecha as conexões de agora; as próximas funcionam.
func (p *proxy) cut() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range p.conns {
		c.Close()
	}
	p.conns = nil
}

// freeze congela as conexões de agora sem fechá-las; as próximas funcionam.
func (p *proxy) freeze() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, f := range p.frozen {
		f.Store(true)
	}
}

func viaProxy(t *testing.T, o srvOpts, adjust func(*Options)) (transport.Transport, *proxy) {
	t.Helper()
	if o.password == "" {
		o.password = "pw"
	}
	s := startServer(t, o)
	px := newProxy(t, s.addr)
	op, _ := env(t, &testServer{host: s.host, addr: net.JoinHostPort("127.0.0.1", strconv.Itoa(px.port))}, map[string]string{"PW": "pw"})
	op.Warn = nil
	if adjust != nil {
		adjust(&op)
	}
	tg := target(s)
	tg.Port, tg.PasswordEnv = px.port, "PW"
	tr, err := Dial(bg, tg, op)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tr.Close() })
	if o.big != nil { // servidor só de leitura
		return tr, px
	}
	if err := tr.Mkdir(bg, "/w"); err != nil {
		t.Fatal(err)
	}
	return tr, px
}

func content(t *testing.T, tr transport.Transport, p string) string {
	t.Helper()
	rc, err := tr.Read(bg, p)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	b, err := io.ReadAll(rc)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestReconnectsAfterDrop(t *testing.T) {
	tr, px := viaProxy(t, srvOpts{}, nil)
	ops := []struct {
		name string
		do   func() error
	}{
		{"Write", func() error { return tr.Write(bg, "/w/a", strings.NewReader("oi"), 0) }},
		{"Stat", func() error { _, err := tr.Stat(bg, "/w/a"); return err }},
		{"List", func() error { _, err := tr.List(bg, "/w", nil); return err }},
		{"Read", func() error {
			rc, err := tr.Read(bg, "/w/a")
			if err == nil {
				rc.Close()
			}
			return err
		}},
		{"Mkdir", func() error { return tr.Mkdir(bg, "/w/d") }},
		{"Home", func() error { _, err := tr.Home(bg); return err }},
		{"Remove", func() error { return tr.Remove(bg, "/w/a") }},
	}
	for _, o := range ops {
		px.cut()
		if err := o.do(); err != nil {
			t.Fatalf("%s depois da queda: %v", o.name, err)
		}
	}
	if w := tr.(*client).Warnings(); len(w) != 1 || !strings.Contains(w[0], "conexão") {
		t.Fatalf("avisos = %q", w)
	}
}

// cutReader derruba a rede quando a leitura chega ao meio.
type cutReader struct {
	*strings.Reader
	once sync.Once
	cut  func()
}

func (c *cutReader) Read(b []byte) (int, error) {
	if c.Len() < int(c.Size())/2 {
		c.once.Do(c.cut)
	}
	return c.Reader.Read(b)
}

func TestWriteRestartsAfterDropInTheMiddle(t *testing.T) {
	tr, px := viaProxy(t, srvOpts{}, nil)
	want := strings.Repeat("0123456789", 60_000)
	if err := tr.Write(bg, "/w/a", &cutReader{Reader: strings.NewReader(want), cut: px.cut}, 0); err != nil {
		t.Fatal(err)
	}
	if got := content(t, tr, "/w/a"); got != want {
		t.Fatalf("conteúdo com %d bytes, quero %d", len(got), len(want))
	}
	l, err := tr.List(bg, "/w", nil)
	if err != nil || len(l) != 1 {
		t.Fatalf("sobrou temporário: %+v, %v", l, err)
	}
}

func TestFrozenConnectionIsReplaced(t *testing.T) {
	tr, px := viaProxy(t, srvOpts{}, func(o *Options) { o.Stall = 400 * time.Millisecond })
	px.freeze()
	done := make(chan error, 1)
	go func() { done <- tr.Write(bg, "/w/a", strings.NewReader("oi"), 0) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("o envio ficou preso na conexão congelada")
	}
}

func TestIdleConnectionIsKept(t *testing.T) {
	tr, px := viaProxy(t, srvOpts{}, func(o *Options) { o.Stall = 400 * time.Millisecond })
	time.Sleep(1500 * time.Millisecond) // um hook longo e calado parece isto
	if _, err := tr.Stat(bg, "/w"); err != nil {
		t.Fatal(err)
	}
	if n := px.dials.Load(); n != 1 {
		t.Fatalf("a conexão ociosa e saudável foi refeita: %d conexões", n)
	}
}

func TestReconnectGivesUp(t *testing.T) {
	tr, px := viaProxy(t, srvOpts{}, func(o *Options) { o.Reconnect = 1200 * time.Millisecond })
	px.ln.Close()
	px.cut()
	start := time.Now()
	if _, err := tr.Stat(bg, "/w"); err == nil || !strings.Contains(err.Error(), "refazer") {
		t.Fatalf("err = %v", err)
	}
	if d := time.Since(start); d < time.Second {
		t.Fatalf("desistiu em %v sem insistir", d)
	}
	start = time.Now()
	if _, err := tr.Stat(bg, "/w"); err == nil || time.Since(start) > 500*time.Millisecond {
		t.Fatalf("depois de desistir, cada item devia falhar na hora: %v em %v", err, time.Since(start))
	}
}

func TestReconnectDoesNotInsistOnRefusedPassword(t *testing.T) {
	var tries atomic.Int32
	tr, px := viaProxy(t, srvOpts{onAuth: func() { tries.Add(1) }}, func(o *Options) { o.Reconnect = 3 * time.Second })
	tr.(*client).cfg.Auth = nil // a mesma conta deixa de ser aceita
	n := tries.Load()
	px.cut()
	start := time.Now()
	if _, err := tr.Stat(bg, "/w"); err == nil {
		t.Fatal("devia falhar")
	}
	if d := time.Since(start); d > 2*time.Second || tries.Load() != n {
		t.Fatalf("insistiu na recusa: %v, %d senhas", d, tries.Load()-n)
	}
}

func TestReconnectRespectsCancel(t *testing.T) {
	tr, px := viaProxy(t, srvOpts{}, nil)
	px.ln.Close()
	px.cut()
	ctx, cancel := context.WithTimeout(bg, 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := tr.Stat(ctx, "/w"); err == nil || time.Since(start) > 5*time.Second {
		t.Fatalf("err=%v em %v", err, time.Since(start))
	}
}

func TestRunIsNeverRepeated(t *testing.T) {
	var n atomic.Int32
	var px *proxy
	tr, p := viaProxy(t, srvOpts{onExec: func(string, io.Writer) int {
		if n.Add(1) == 1 {
			px.cut()
			return 1
		}
		return 0
	}}, nil)
	px = p
	run := tr.(transport.Runner)
	if _, err := run.Run(bg, "migrar", io.Discard, io.Discard); err == nil {
		t.Fatal("a queda no meio do comando devia ser erro")
	}
	if n.Load() != 1 {
		t.Fatalf("o comando rodou %d vezes", n.Load())
	}
	px.cut()
	if code, err := run.Run(bg, "outro", io.Discard, io.Discard); err != nil || code != 0 {
		t.Fatalf("um comando novo devia usar a conexão refeita: %d, %v", code, err)
	}
}

// Num push demorado por rede lenta, a trava não pode envelhecer até parecer abandonada.
func TestLockIsRenewedOnSlowNetwork(t *testing.T) {
	old := state.RenewEvery
	state.RenewEvery = time.Second
	defer func() { state.RenewEvery = old }()
	tr, px := viaProxy(t, srvOpts{}, nil)
	l := state.Location{T: tr, Dir: "/w"}
	lost := make(chan struct{})
	k, _, err := state.Acquire(bg, l, false, func() { close(lost) })
	if err != nil {
		t.Fatal(err)
	}
	px.delay.Store(int64(150 * time.Millisecond))
	first, err := state.Peek(bg, l)
	if err != nil || first == nil {
		t.Fatalf("%+v, %v", first, err)
	}
	time.Sleep(6 * time.Second)
	if now, err := state.Peek(bg, l); err != nil || now == nil || !now.Time.After(first.Time) {
		t.Errorf("não renovou: %+v -> %+v, %v", first, now, err)
	}
	if err := tr.Remove(bg, "/w/lock"); err != nil {
		t.Fatal(err)
	}
	if err := tr.Create(bg, "/w/lock", []byte(`{"token":"y"}`)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-lost:
	case <-time.After(15 * time.Second):
		t.Error("a perda da trava não foi notada")
	}
	k.Release()
	if got := content(t, tr, "/w/lock"); got != `{"token":"y"}` {
		t.Errorf("a trava do outro mudou: %q", got)
	}
}

func TestAlive(t *testing.T) {
	if err := alive(&psftp.StatusError{Code: 3}); err != nil {
		t.Errorf("uma recusa do servidor prova que a conexão vive: %v", err)
	}
	if alive(io.EOF) == nil {
		t.Error("queda tratada como conexão viva")
	}
}

// Sem abrir para ler e gravar, quem renova a trava precisa saber que deve usar o outro caminho.
func TestRewriteRefusedByServerIsUnsupported(t *testing.T) {
	tr, _ := viaProxy(t, srvOpts{noRDWR: true}, nil)
	yes := func([]byte) bool { return true }
	if err := tr.Write(bg, "/w/a", strings.NewReader("um"), 0); err != nil {
		t.Fatal(err)
	}
	if err := tr.Rewrite(bg, "/w/a", []byte("ab"), yes); !errors.Is(err, transport.ErrUnsupported) {
		t.Fatalf("err = %v, quero ErrUnsupported", err)
	}
}

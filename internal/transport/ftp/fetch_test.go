package ftp

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/textproto"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ftplib "github.com/jlaffaye/ftp"
	"github.com/spf13/afero"

	"github.com/BrendownFerreira/deployer/internal/transport"
)

// failFs corta (ou congela até hold fechar) as primeiras fails leituras de arquivo depois de after bytes.
type failFs struct {
	afero.Fs
	after int
	hold  chan struct{}
	fails *atomic.Int32
}

func (f failFs) Open(n string) (afero.File, error) { return f.OpenFile(n, os.O_RDONLY, 0) }

func (f failFs) OpenFile(n string, flag int, m os.FileMode) (afero.File, error) {
	h, err := f.Fs.OpenFile(n, flag, m)
	if err != nil || f.fails.Add(-1) < 0 {
		return h, err
	}
	return &failFile{File: h, fs: f}, nil
}

type failFile struct {
	afero.File
	fs failFs
	n  int
}

func (f *failFile) Read(p []byte) (int, error) {
	if f.n >= f.fs.after {
		if f.fs.hold != nil {
			<-f.fs.hold
		}
		return 0, errors.New("o disco do servidor falhou")
	}
	n, err := f.File.Read(p)
	f.n += n
	return n, err
}

// blinker repassa conexões ao servidor; cut derruba as de agora.
type blinker struct {
	ln    net.Listener
	mu    sync.Mutex
	conns []net.Conn
}

func blink(t *testing.T, port int) *blinker {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	b := &blinker{ln: ln}
	t.Cleanup(func() { ln.Close(); b.cut() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			up, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(port))
			if err != nil {
				c.Close()
				continue
			}
			b.mu.Lock()
			b.conns = append(b.conns, c, up)
			b.mu.Unlock()
			go func() { io.Copy(up, c); up.Close() }()
			go func() { io.Copy(c, up); c.Close() }()
		}
	}()
	return b
}

func (b *blinker) cut() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, c := range b.conns {
		c.Close()
	}
	b.conns = nil
}

func fastRetry(t *testing.T) {
	old := retryPause
	retryPause = 10 * time.Millisecond
	t.Cleanup(func() { retryPause = old })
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

func seed(t *testing.T, s *testSrv, size int) []byte {
	t.Helper()
	b := make([]byte, size)
	for i := range b {
		b[i] = byte(i * 31 >> 7)
	}
	if err := os.WriteFile(filepath.Join(s.dir, "a"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	return b
}

// A rede pisca com conexões ociosas no pool: elas não podem gastar as três tentativas.
func TestFetchSurvivesBlink(t *testing.T) {
	fastRetry(t)
	s := startServer(t, srvCfg{})
	want := seed(t, s, 1<<20)
	b := blink(t, s.port)
	tg := target(s, "none")
	tg.Port, tg.Concurrency = b.ln.Addr().(*net.TCPAddr).Port, 4
	tr, err := Dial(bg, tg, opts(s))
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()
	c := tr.(*client)
	var open []io.ReadCloser
	for range 5 { // enche o pool
		rc, err := tr.Read(bg, "/a")
		if err != nil {
			t.Fatal(err)
		}
		open = append(open, rc)
	}
	for _, rc := range open {
		io.Copy(io.Discard, rc)
		rc.Close()
	}
	i, err := tr.Stat(bg, "/a")
	if err != nil {
		t.Fatal(err)
	}
	b.cut()
	d := sink(t)
	if _, err := c.Fetch(bg, "/a", i, d); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(d.Name()); !bytes.Equal(got, want) {
		t.Fatal("conteúdo errado")
	}
}

func TestFetchLostWhenServerIsGone(t *testing.T) {
	fastRetry(t)
	s := startServer(t, srvCfg{})
	seed(t, s, 10)
	b := blink(t, s.port)
	tg := target(s, "none")
	tg.Port = b.ln.Addr().(*net.TCPAddr).Port
	tr, err := Dial(bg, tg, opts(s))
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()
	b.ln.Close()
	b.cut()
	if _, err := tr.(*client).Fetch(bg, "/a", transport.Info{Size: 10}, sink(t)); !errors.Is(err, transport.ErrLost) {
		t.Fatalf("err = %v, quero ErrLost", err)
	}
}

// O servidor corta a transferência no meio: repete; na terceira vez é falha só deste arquivo.
func TestFetchInterruptedRepeats(t *testing.T) {
	fastRetry(t)
	for _, mode := range []string{"none", "explicit"} {
		for fails, wantErr := range map[int32]error{2: nil, 3: transport.ErrShort} {
			s := startServer(t, srvCfg{mode: mode})
			want := seed(t, s, 3<<20)
			tr := dial(t, s, mode).(*client)
			i, err := tr.Stat(bg, "/a")
			if err != nil {
				t.Fatal(err)
			}
			left := new(atomic.Int32)
			left.Store(fails)
			s.fs.Fs = failFs{Fs: s.fs.Fs, after: 1 << 20, fails: left}
			d := sink(t)
			_, err = tr.Fetch(bg, "/a", i, d)
			if !errors.Is(err, wantErr) || errors.Is(err, transport.ErrLost) {
				t.Fatalf("%s, %d cortes: %v, quero %v", mode, fails, err, wantErr)
			}
			if got, _ := os.ReadFile(d.Name()); err == nil && !bytes.Equal(got, want) {
				t.Fatalf("%s: conteúdo errado", mode)
			}
		}
	}
}

func TestFetchCancelFreesFrozenRead(t *testing.T) {
	for _, mode := range []string{"none", "explicit"} {
		s := startServer(t, srvCfg{mode: mode})
		seed(t, s, 3<<20)
		tr := dial(t, s, mode).(*client)
		left, hold := new(atomic.Int32), make(chan struct{})
		left.Store(1)
		s.fs.Fs = failFs{Fs: s.fs.Fs, after: 1 << 20, hold: hold, fails: left}
		ctx, cancel := context.WithCancel(bg)
		var t0 time.Time
		time.AfterFunc(300*time.Millisecond, func() { t0 = time.Now(); cancel() })
		_, err := tr.Fetch(ctx, "/a", transport.Info{Size: 3 << 20}, sink(t))
		el := time.Since(t0)
		close(hold)
		if !errors.Is(err, context.Canceled) || el > 2*time.Second {
			t.Fatalf("%s: err = %v, voltou %v depois do cancelamento", mode, err, el)
		}
	}
}

// frozen é um FTP com MLST que para de responder em at, mantendo tudo aberto; reached avisa. A saudação
// ("220") e o PASS só param da segunda conexão em diante.
func frozen(t *testing.T, at string, reached chan<- struct{}) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	var busy atomic.Bool // at "421": só o primeiro MLST é recusado
	serve := func(c net.Conn, first bool) {
		defer c.Close()
		data, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return
		}
		defer data.Close()
		reply := func(on, msg string) {
			if on != at || first && (on == "220" || on == "PASS") {
				io.WriteString(c, msg+"\r\n")
				return
			}
			select {
			case reached <- struct{}{}:
			default:
			}
		}
		reply("220", "220 ola")
		for sc := bufio.NewScanner(c); sc.Scan(); {
			switch cmd, _, _ := strings.Cut(sc.Text(), " "); cmd {
			case "USER":
				reply("", "331 senha")
			case "PASS":
				reply(cmd, "230 ok")
			case "FEAT":
				reply("", "211-x\r\n MLST type*;size*;modify*;\r\n211 fim")
			case "EPSV":
				reply(cmd, fmt.Sprintf("229 ok (|||%d|)", data.Addr().(*net.TCPAddr).Port))
			case "RETR":
				if at == cmd {
					reply(cmd, "")
					continue
				}
				reply("", "150 ok")
				d, err := data.Accept()
				if err != nil {
					return
				}
				io.WriteString(d, "0123456789")
				d.Close()
				reply("226", "226 ok")
			case "MLST":
				if at == "421" && busy.CompareAndSwap(false, true) {
					reply("", "421 muitas conexoes")
					continue
				}
				reply(cmd, "250-x\r\n type=file;size=10;modify=20260101000000; /a\r\n250 fim")
			case "TYPE":
				reply("", "200 ok")
			case "NOOP":
				reply(cmd, "200 ok")
			default:
				reply("", "502 nao tem")
			}
		}
	}
	go func() {
		for first := true; ; first = false {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go serve(c, first)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

// Preso na conexão de controle, o Ctrl-C também solta na hora, e a conexão fechada não volta ao pool.
func TestFetchCancelFreesFrozenControl(t *testing.T) {
	for _, at := range []string{"EPSV", "RETR", "226", "MLST", "NOOP", "220", "PASS"} {
		reached := make(chan struct{}, 1)
		s := &testSrv{port: frozen(t, at, reached)}
		o := opts(s)
		o.Stall = 5 * time.Second
		tr, err := Dial(bg, target(s, "none"), o)
		if err != nil {
			t.Fatal(err)
		}
		c := tr.(*client)
		switch at {
		case "NOOP": // conexão parada há muito tempo
			c.pool.idle[0].last = time.Time{}
		case "220", "PASS": // obriga a reconectar
			c.pool.drop()
		}
		ctx, cancel := context.WithCancel(bg)
		var t0 time.Time
		go func() {
			<-reached
			time.Sleep(100 * time.Millisecond)
			t0 = time.Now()
			cancel()
		}()
		want := transport.Info{Size: 10, HasMTime: true, MTime: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
		_, err = c.Fetch(ctx, "/a", want, sink(t))
		if el := time.Since(t0); !errors.Is(err, context.Canceled) || el > 2*time.Second {
			t.Errorf("%s: err = %v, voltou %v depois do cancelamento", at, err, el)
		}
		if c.pool.live != 0 {
			t.Errorf("%s: %d conexões no pool, quero 0", at, c.pool.live)
		}
		tr.Close()
	}
}

// onDataDial troca a abertura das conexões de dados de s por f; as de controle seguem iguais.
func onDataDial(t *testing.T, s *testSrv, f func(ctx context.Context, open func() (net.Conn, error)) (net.Conn, error)) {
	real := netDial
	t.Cleanup(func() { netDial = real })
	netDial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		open := func() (net.Conn, error) { return real(ctx, network, addr) }
		if addr == net.JoinHostPort("127.0.0.1", strconv.Itoa(s.port)) {
			return open()
		}
		return f(ctx, open)
	}
}

// O cancelamento solta o connect da conexão de dados do Fetch, mas não mexe num Write em curso.
func TestCancelDuringDataDial(t *testing.T) {
	for _, mode := range []string{"none", "explicit"} {
		s := startServer(t, srvCfg{mode: mode})
		seed(t, s, 10)
		tr := dial(t, s, mode).(*client)
		var cancel context.CancelFunc
		var wait time.Duration
		var freed bool
		onDataDial(t, s, func(ctx context.Context, open func() (net.Conn, error)) (net.Conn, error) {
			cancel()
			select {
			case <-ctx.Done():
				freed = true
				return nil, ctx.Err()
			case <-time.After(wait):
				return open()
			}
		})
		var ctx context.Context
		ctx, cancel = context.WithCancel(bg)
		wait = 5 * time.Second
		if _, err := tr.Fetch(ctx, "/a", transport.Info{Size: 10}, sink(t)); !errors.Is(err, context.Canceled) || !freed {
			t.Errorf("%s: Fetch = %v, connect solto = %v", mode, err, freed)
		}
		cancel()
		ctx, cancel = context.WithCancel(bg)
		wait, freed = 200*time.Millisecond, false
		if err := tr.Write(ctx, "/b", strings.NewReader("x"), 0); !errors.Is(err, context.Canceled) || freed {
			t.Errorf("%s: Write = %v, connect solto = %v", mode, err, freed)
		}
		cancel()
	}
}

type resetConn struct{ net.Conn }

func (resetConn) Read([]byte) (int, error) {
	return 0, &net.OpError{Op: "read", Net: "tcp", Err: errors.New("connection reset")}
}

// countSink conta as tentativas: cada uma zera o destino uma vez.
type countSink struct {
	*os.File
	tries int
	full  bool
}

func (s *countSink) Truncate(n int64) error { s.tries++; return s.File.Truncate(n) }

func (s *countSink) Write(b []byte) (int, error) {
	if s.full {
		return 0, io.ErrUnexpectedEOF // o pior caso: parece queda de rede
	}
	return s.File.Write(b)
}

// Só a conexão de dados cai, com o servidor vivo: a falha é deste arquivo, e não para os outros.
func TestFetchDataCutsAreNotLost(t *testing.T) {
	fastRetry(t)
	s := startServer(t, srvCfg{})
	seed(t, s, 10)
	tr := dial(t, s, "none").(*client)
	onDataDial(t, s, func(_ context.Context, open func() (net.Conn, error)) (net.Conn, error) {
		c, err := open()
		return resetConn{c}, err
	})
	d := &countSink{File: sink(t)}
	var op *net.OpError
	if _, err := tr.Fetch(bg, "/a", transport.Info{Size: 10}, d); !errors.As(err, &op) || errors.Is(err, transport.ErrLost) || d.tries != 3 {
		t.Fatalf("err = %v em %d tentativas, quero o erro da rede em 3, sem ErrLost", err, d.tries)
	}
}

// 421 ao reconectar é o servidor que ainda não aceita: repete. Mas ele respondeu, então nunca é ErrLost.
func TestFetchRepeats421(t *testing.T) {
	fastRetry(t)
	for fails, tries := range map[int]int{2: 3, 99: 3} {
		s := startServer(t, srvCfg{})
		want := seed(t, s, 10)
		tr := dial(t, s, "none").(*client)
		real := tr.pool.dial
		left := fails
		tr.pool.dial = func(ctx context.Context) (*ftplib.ServerConn, error) {
			if left--; left >= 0 {
				return nil, fmt.Errorf("ftp: conectando: %w", &textproto.Error{Code: 421, Msg: "muitas conexões"})
			}
			return real(ctx)
		}
		tr.pool.drop()
		d := &countSink{File: sink(t)}
		_, err := tr.Fetch(bg, "/a", transport.Info{Size: 10}, d)
		if (err == nil) != (fails < tries) || errors.Is(err, transport.ErrLost) || d.tries != tries {
			t.Fatalf("%d recusas: %v em %d tentativas, quero %d", fails, err, d.tries, tries)
		}
		if got, _ := os.ReadFile(d.Name()); err == nil && !bytes.Equal(got, want) {
			t.Fatal("conteúdo errado")
		}
	}
}

// O 421 na consulta final, depois dos dados, também repete.
func TestFetchRepeats421AtFinalStat(t *testing.T) {
	fastRetry(t)
	s := &testSrv{port: frozen(t, "421", nil)}
	tr := dial(t, s, "none").(*client)
	d := &countSink{File: sink(t)}
	want := transport.Info{Size: 10, HasMTime: true, MTime: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	if _, err := tr.Fetch(bg, "/a", want, d); err != nil || d.tries != 2 {
		t.Fatalf("err = %v em %d tentativas, quero nil em 2", err, d.tries)
	}
}

// Sem MLST, o arquivo que sumiu vem da listagem sem resposta 550: não é o servidor que caiu.
func TestFetchGoneWithoutMLSTIsNotLost(t *testing.T) {
	fastRetry(t)
	s := startServer(t, srvCfg{noMLST: true})
	seed(t, s, 10)
	tr := dial(t, s, "none").(*client)
	dials := 0
	onDataDial(t, s, func(_ context.Context, open func() (net.Conn, error)) (net.Conn, error) {
		if dials++; dials > maxTries { // a consulta final
			if err := os.Remove(filepath.Join(s.dir, "a")); err != nil {
				t.Error(err)
			}
			return open()
		}
		c, err := open()
		return resetConn{c}, err
	})
	var op *net.OpError
	if _, err := tr.Fetch(bg, "/a", transport.Info{Size: 10}, sink(t)); !errors.As(err, &op) || errors.Is(err, transport.ErrLost) || dials != maxTries+1 {
		t.Fatalf("err = %v em %d conexões de dados, quero o erro da rede, sem ErrLost", err, dials)
	}
}

// replyConn mostra a seen cada resposta que o cliente lê.
type replyConn struct {
	net.Conn
	seen func([]byte)
}

func (c replyConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	c.seen(b[:n])
	return n, err
}

// O Ctrl-C que chega junto com a resposta não entrega como boa uma conexão já fechada.
func TestCancelWithReplyDeliversNoConn(t *testing.T) {
	var code string
	var cancel context.CancelFunc
	real := netDial
	t.Cleanup(func() { netDial = real })
	netDial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		c, err := real(ctx, network, addr)
		return replyConn{c, func(b []byte) {
			if code != "" && bytes.HasPrefix(b, []byte(code)) {
				cancel()
			}
		}}, err
	}
	tr := dial(t, startServer(t, srvCfg{}), "none").(*client)

	var ctx context.Context
	ctx, cancel = context.WithCancel(bg)
	code = "230" // fim do PASS
	if sc, err := tr.pool.dial(ctx); sc != nil || !errors.Is(err, context.Canceled) {
		t.Errorf("dial = %v, %v; quero nenhuma conexão e context.Canceled", sc, err)
	}
	cancel()

	code = ""
	a, err := tr.pool.get(bg)
	if err != nil {
		t.Fatal(err)
	}
	b, err := tr.pool.get(bg)
	if err != nil {
		t.Fatal(err)
	}
	tr.pool.put(a, nil) // fresca: não pode ser entregue depois do cancelamento
	tr.pool.put(b, nil)
	b.last = time.Time{}
	ctx, cancel = context.WithCancel(bg)
	code = "200" // resposta do NOOP
	if cn, err := tr.pool.get(ctx); cn != nil || !errors.Is(err, context.Canceled) {
		t.Errorf("get = %v, %v; quero nenhuma conexão e context.Canceled", cn, err)
	}
	cancel()
}

func TestFetchAttempts(t *testing.T) {
	fastRetry(t)
	for _, c := range []struct {
		name, path string
		full, gone bool
		tries      int
		err        error
	}{
		{"disco cheio", "/a", true, false, 1, transport.ErrSink},
		{"arquivo ausente", "/nada", false, false, 1, fs.ErrNotExist},
		{"caractere de controle", "/a\nDELE a", false, false, 1, errCtrlChar},
		{"queda contínua", "/a", false, true, 3, transport.ErrLost},
	} {
		s := startServer(t, srvCfg{})
		seed(t, s, 10)
		b := blink(t, s.port)
		tg := target(s, "none")
		tg.Port = b.ln.Addr().(*net.TCPAddr).Port
		tr, err := Dial(bg, tg, opts(s))
		if err != nil {
			t.Fatal(err)
		}
		if c.gone {
			b.ln.Close()
			b.cut()
		}
		d := &countSink{File: sink(t), full: c.full}
		_, err = tr.Fetch(bg, c.path, transport.Info{Size: 10}, d)
		if !errors.Is(err, c.err) || errors.Is(err, transport.ErrLost) != c.gone || d.tries != c.tries {
			t.Errorf("%s: %v em %d tentativas, quero %v em %d", c.name, err, d.tries, c.err, c.tries)
		}
		tr.Close()
	}
}

// scripted é um FTP sem MLST que só sabe listar: dirs[caminho] são as linhas do LIST.
func scripted(t *testing.T, dirs map[string]string) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	serve := func(c net.Conn) {
		defer c.Close()
		data, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return
		}
		defer data.Close()
		fmt.Fprint(c, "220 ola\r\n")
		for sc := bufio.NewScanner(c); sc.Scan(); {
			cmd, arg, _ := strings.Cut(sc.Text(), " ")
			switch cmd {
			case "USER":
				fmt.Fprint(c, "331 senha\r\n")
			case "PASS":
				fmt.Fprint(c, "230 ok\r\n")
			case "EPSV":
				fmt.Fprintf(c, "229 ok (|||%d|)\r\n", data.Addr().(*net.TCPAddr).Port)
			case "LIST":
				fmt.Fprint(c, "150 ok\r\n")
				if d, err := data.Accept(); err == nil {
					io.WriteString(d, dirs[arg])
					d.Close()
				}
				fmt.Fprint(c, "226 ok\r\n")
			case "TYPE", "NOOP":
				fmt.Fprint(c, "200 ok\r\n")
			default:
				fmt.Fprint(c, "502 nao tem\r\n")
			}
		}
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go serve(c)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

func TestFollowLinks(t *testing.T) {
	const file, link = "-rw-r--r-- 1 u u 3 Jan 01 2026 ", "lrwxrwxrwx 1 u u 3 Jan 01 2026 "
	port := scripted(t, map[string]string{
		"/":       file + "a.log\r\n" + link + "ultimo -> a.log\r\n" + link + "pasta -> real\r\n" + link + "quebrado -> nada\r\n",
		"/ultimo": link + "ultimo -> a.log\r\n",
		"/pasta":  file + "x\r\n" + file + "y\r\n",
	})
	s := &testSrv{port: port}
	tr, err := Dial(bg, target(s, "none"), opts(s))
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()
	c := tr.(*client)
	if i, err := c.Follow(bg, "/a.log"); err != nil || i.Dir || i.Size != 3 {
		t.Fatalf("a.log = %+v, %v", i, err)
	}
	if i, err := c.Follow(bg, "/pasta"); err != nil || !i.Dir {
		t.Fatalf("pasta = %+v, %v", i, err)
	}
	for _, p := range []string{"/ultimo", "/quebrado"} { // o LIST de um link quebrado vem vazio
		if i, err := c.Follow(bg, p); err == nil || !strings.Contains(err.Error(), "não dá para seguir") {
			t.Fatalf("%s = %+v, %v", p, i, err)
		}
	}
}

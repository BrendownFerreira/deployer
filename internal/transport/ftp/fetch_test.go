package ftp

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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

// frozen é um FTP com MLST que para de responder em at, mantendo tudo aberto; reached avisa.
func frozen(t *testing.T, at string, reached chan<- struct{}) int {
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
		reply := func(on, msg string) {
			if on != at {
				io.WriteString(c, msg+"\r\n")
				return
			}
			select {
			case reached <- struct{}{}:
			default:
			}
		}
		reply("", "220 ola")
		for sc := bufio.NewScanner(c); sc.Scan(); {
			switch cmd, _, _ := strings.Cut(sc.Text(), " "); cmd {
			case "USER":
				reply("", "331 senha")
			case "PASS":
				reply("", "230 ok")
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
				reply(cmd, "250-x\r\n type=file;size=10;modify=20260101000000; /a\r\n250 fim")
			case "TYPE", "NOOP":
				reply("", "200 ok")
			default:
				reply("", "502 nao tem")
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

// Preso na conexão de controle, o Ctrl-C também solta na hora, e a conexão fechada não volta ao pool.
func TestFetchCancelFreesFrozenControl(t *testing.T) {
	for _, at := range []string{"EPSV", "RETR", "226", "MLST"} {
		reached := make(chan struct{}, 1)
		s := &testSrv{port: frozen(t, at, reached)}
		o := opts(s)
		o.Stall = 5 * time.Second
		tr, err := Dial(bg, target(s, "none"), o)
		if err != nil {
			t.Fatal(err)
		}
		c := tr.(*client)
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

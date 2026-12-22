package ftp

import (
	"context"
	ftplib "github.com/jlaffaye/ftp"
	"net"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// within falha se do não terminar em 10s: sem o limite, a rede congelada prende o push para sempre.
func within(t *testing.T, what string, do func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- do() }()
	select {
	case err := <-done:
		return err
	case <-time.After(10 * time.Second):
		t.Fatalf("%s ficou preso", what)
		return nil
	}
}

func TestMuteServerFailsDial(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	for _, mode := range []string{"none", "explicit", "implicit"} {
		tg := target(&testSrv{port: ln.Addr().(*net.TCPAddr).Port}, mode)
		o := opts(&testSrv{})
		o.Stall = 300 * time.Millisecond
		if err := within(t, "Dial "+mode, func() error { _, err := Dial(context.Background(), tg, o); return err }); err == nil {
			t.Fatalf("%s: servidor mudo devia falhar", mode)
		}
	}
}

func TestFrozenControlConnection(t *testing.T) {
	s := startServer(t, srvCfg{})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var frozen atomic.Bool
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			up, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(s.port))
			if err != nil {
				return
			}
			pipe := func(dst, src net.Conn) {
				b := make([]byte, 4096)
				for {
					n, err := src.Read(b)
					if err != nil {
						dst.Close()
						return
					}
					if !frozen.Load() {
						dst.Write(b[:n])
					}
				}
			}
			go pipe(up, c)
			go pipe(c, up)
		}
	}()
	tg := target(s, "none")
	tg.Port = ln.Addr().(*net.TCPAddr).Port
	o := opts(s)
	o.Stall = 300 * time.Millisecond
	tr, err := Dial(context.Background(), tg, o)
	if err != nil {
		t.Fatal(err)
	}
	if err := tr.Write(context.Background(), "/a", strings.NewReader("x"), 0); err != nil {
		t.Fatal(err)
	}
	if err := tr.Chmod(context.Background(), "/a", 0o644); err != nil {
		t.Fatal(err)
	}
	frozen.Store(true)
	if err := within(t, "Write", func() error { return tr.Write(context.Background(), "/a", strings.NewReader("x"), 0) }); err == nil {
		t.Fatal("conexão congelada devia falhar")
	}
	if err := within(t, "Chmod", func() error { return tr.Chmod(context.Background(), "/a", 0o644) }); err == nil {
		t.Fatal("SITE CHMOD com a rede congelada devia falhar")
	}
	start := time.Now()
	for range 20 {
		if err := within(t, "Write", func() error { return tr.Write(context.Background(), "/b", strings.NewReader("x"), 0) }); err == nil {
			t.Fatal("conexão congelada devia falhar")
		}
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("cada arquivo esperou o prazo de novo: 20 em %v", d)
	}
	within(t, "Close", tr.Close)
}

// A trava é renovada mesmo com todos os envios em andamento.
func TestBusyWorkersLeaveRoomForLock(t *testing.T) {
	s := startServer(t, srvCfg{})
	tg := target(s, "none")
	tg.Concurrency = 1
	tr, err := Dial(context.Background(), tg, opts(s))
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()
	if err := tr.Write(context.Background(), "/a", strings.NewReader("abc"), 0); err != nil {
		t.Fatal(err)
	}
	rc, err := tr.Read(context.Background(), "/a") // segura a única conexão, como um envio longo
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	if err := within(t, "Stat", func() error { _, err := tr.Stat(context.Background(), "/a"); return err }); err != nil {
		t.Fatal(err)
	}
}

// Uma conexão nova que não responde não condena o push: há outra boa, e o arquivo espera por ela.
func TestSlowDialWaitsForHealthyConnection(t *testing.T) {
	s := startServer(t, srvCfg{})
	tr := dial(t, s, "none")
	p := tr.(*client).pool
	real := p.dial
	p.dial = func(context.Context) (*ftplib.ServerConn, error) {
		return nil, &net.OpError{Op: "read", Err: os.ErrDeadlineExceeded}
	}
	good, err := p.get(context.Background()) // a do Dial
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(300*time.Millisecond, func() { p.put(good, nil) })
	if err := within(t, "Write", func() error { return tr.Write(context.Background(), "/a", strings.NewReader("x"), 0) }); err != nil {
		t.Fatalf("devia esperar a conexão boa: %v", err)
	}
	// sem nenhuma viva falha na hora, e depois da pausa volta a tentar
	good, _ = p.get(context.Background())
	p.put(good, net.ErrClosed)
	if _, err := tr.Stat(context.Background(), "/a"); err == nil {
		t.Fatal("sem conexão nenhuma devia falhar")
	}
	p.dial = real
	p.mu.Lock()
	p.noDial = time.Time{}
	p.mu.Unlock()
	if _, err := tr.Stat(context.Background(), "/a"); err != nil {
		t.Fatalf("o servidor voltou: %v", err)
	}
}

// expired é um contexto cujo prazo acabou de vencer, no instante em que Err ainda não mudou.
type expired struct{ context.Context }

func (expired) Deadline() (time.Time, bool) { return time.Now().Add(-time.Millisecond), true }

func TestOwnDeadlineIsNotMuteServer(t *testing.T) {
	p := newPool(1, func(context.Context) (*ftplib.ServerConn, error) {
		return nil, &net.OpError{Op: "dial", Err: os.ErrDeadlineExceeded}
	})
	if _, err := p.get(expired{context.Background()}); err == nil {
		t.Fatal("devia falhar")
	}
	if !p.noDial.IsZero() {
		t.Fatal("o prazo de quem chamou virou servidor mudo")
	}
}

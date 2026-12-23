package state

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BrendownFerreira/deployer/internal/transport"
)

func fastLock(t *testing.T, renew, wait time.Duration) {
	t.Helper()
	r, s := RenewEvery, settle
	RenewEvery, settle = renew, wait
	t.Cleanup(func() { RenewEvery, settle = r, s })
}

func putLock(t *testing.T, l Location, li LockInfo) {
	t.Helper()
	if err := l.T.Mkdir(ctx, l.Dir); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(li)
	if err := l.T.Write(ctx, transport.Join(l.Dir, lockName), strings.NewReader(string(b)), 0); err != nil {
		t.Fatal(err)
	}
}

// race dispara n Acquire ao mesmo tempo e devolve quantos conseguiram a trava.
func race(t *testing.T, l Location, n int) int {
	t.Helper()
	var wg sync.WaitGroup
	var mu sync.Mutex
	var rels []*Lock
	start := make(chan struct{})
	for range n {
		wg.Go(func() {
			<-start
			rel, _, err := Acquire(ctx, l, false, nil)
			mu.Lock()
			defer mu.Unlock()
			var el ErrLocked
			if err == nil {
				rels = append(rels, rel)
			} else if !errors.As(err, &el) {
				t.Errorf("erro que não é de trava: %v", err)
			}
		})
	}
	close(start)
	wg.Wait()
	for _, r := range rels {
		r.Release()
	}
	return len(rels)
}

func TestLockRace(t *testing.T) {
	fastLock(t, time.Hour, 300*time.Millisecond)
	for i := range 10 {
		if n := race(t, newLoc(t), 8); n != 1 {
			t.Fatalf("rodada %d: %d pushes ficaram com a trava", i, n)
		}
	}
}

func TestStaleLockRace(t *testing.T) {
	fastLock(t, time.Hour, 300*time.Millisecond)
	for i := range 5 {
		l := newLoc(t)
		putLock(t, l, LockInfo{Host: "morta", Time: time.Now().Add(-time.Hour), Token: "x"})
		if n := race(t, l, 8); n != 1 {
			t.Fatalf("rodada %d: %d pushes ficaram com a trava", i, n)
		}
	}
}

// Quem cria a trava grava logo depois: vazia por um instante não é abandonada.
func TestLockBeingWrittenIsNotStale(t *testing.T) {
	fastLock(t, time.Hour, 400*time.Millisecond)
	l := newLoc(t)
	if err := l.T.Mkdir(ctx, l.Dir); err != nil {
		t.Fatal(err)
	}
	if err := l.T.Write(ctx, transport.Join(l.Dir, lockName), strings.NewReader(""), 0); err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(100*time.Millisecond, func() { putLock(t, l, LockInfo{Host: "outra", Time: time.Now(), Token: "y"}) })
	_, _, err := Acquire(ctx, l, false, nil)
	var el ErrLocked
	if !errors.As(err, &el) || el.Info.Host != "outra" {
		t.Fatalf("err = %v", err)
	}
}

func TestLockIsRenewed(t *testing.T) {
	fastLock(t, 50*time.Millisecond, 200*time.Millisecond)
	l := newLoc(t)
	rel, _, err := Acquire(ctx, l, false, func() { t.Error("a trava não foi perdida") })
	if err != nil {
		t.Fatal(err)
	}
	first, _ := Peek(ctx, l)
	time.Sleep(1200 * time.Millisecond) // o horário tem precisão de segundo
	if now, err := Peek(ctx, l); err != nil || now == nil || !now.Time.After(first.Time) || now.Token != first.Token {
		t.Errorf("a trava viva não foi renovada: %+v -> %+v, %v", first, now, err)
	}
	rel.Release()
	time.Sleep(200 * time.Millisecond)
	if p, err := Peek(ctx, l); err != nil || p != nil {
		t.Fatalf("a renovação recriou a trava solta: %+v, %v", p, err)
	}
}

func TestLostLockIsReported(t *testing.T) {
	fastLock(t, 50*time.Millisecond, 200*time.Millisecond)
	l := newLoc(t)
	lost := make(chan struct{})
	rel, _, err := Acquire(ctx, l, false, func() { close(lost) })
	if err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(3 * time.Second); ; { // insiste: uma renovação já em curso pode gravar por cima
		putLock(t, l, LockInfo{Host: "outra", Time: time.Now(), Token: "y"})
		select {
		case <-lost:
		case <-time.After(30 * time.Millisecond):
			if time.Now().After(end) {
				t.Fatal("ninguém soube que outro push assumiu a trava")
			}
			continue
		}
		break
	}
	rel.Release()
	if p, _ := Peek(ctx, l); p == nil || p.Token != "y" {
		t.Fatalf("a trava do outro foi apagada: %+v", p)
	}
}

// late é um destino sem gravação condicional (FTP) em que a rede cai logo depois de a renovação ler a trava.
type late struct {
	transport.Transport
	t       *testing.T
	checked chan struct{}
	once    sync.Once
}

func (s *late) Rewrite(context.Context, string, []byte, func([]byte) bool) error {
	return transport.ErrUnsupported
}

func (s *late) Write(c context.Context, _ string, _ io.Reader, _ uint32) error {
	s.once.Do(func() { close(s.checked) })
	select { // quem assumir a trava só a confere depois de settle: até lá a renovação tem de ter desistido
	case <-c.Done():
		return c.Err()
	case <-time.After(settle + 200*time.Millisecond):
		s.t.Error("a renovação atrasada ainda gravaria por cima do novo dono")
		return nil
	}
}

func TestLateRenewalGivesUp(t *testing.T) {
	fastLock(t, 50*time.Millisecond, 200*time.Millisecond)
	l := newLoc(t)
	s := &late{Transport: l.T, t: t, checked: make(chan struct{})}
	l.T = s
	rel, _, err := Acquire(ctx, l, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-s.checked:
	case <-time.After(3 * time.Second):
		t.Error("a trava não foi renovada")
	}
	time.Sleep(500 * time.Millisecond)
	rel.Release()
}

// Acima do teto a trava é ilegível, mesmo que o começo dela valha.
func TestPeekHugeLockIsUnreadable(t *testing.T) {
	l := newLoc(t)
	if err := l.T.Mkdir(ctx, l.Dir); err != nil {
		t.Fatal(err)
	}
	valid := `{"host":"h","pid":1,"time":"2026-12-23T00:00:00Z","token":"x"}`
	for size, token := range map[int]string{maxLock: "x", maxLock + 1: ""} {
		body := valid + strings.Repeat(" ", size-len(valid))
		if err := l.T.Write(ctx, transport.Join(l.Dir, lockName), strings.NewReader(body), 0); err != nil {
			t.Fatal(err)
		}
		if li, err := Peek(ctx, l); err != nil || li == nil || li.Token != token {
			t.Errorf("%d bytes: %+v, %v", size, li, err)
		}
	}
}

// endless é um servidor que não termina a trava; read conta o que saiu dele.
type endless struct {
	transport.Transport
	read int
}

func (e *endless) Read(context.Context, string) (io.ReadCloser, error) {
	return io.NopCloser(e.body()), nil
}

func (e *endless) body() io.Reader {
	return readerFunc(func(p []byte) (int, error) {
		if e.read += len(p); e.read > 16*maxLock {
			return 0, errors.New("leu demais") // sem isto, a falha do teste seria falta de memória
		}
		return len(p), nil
	})
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

// endlessHead é o que lê a trava por ReadHead, como o SFTP.
type endlessHead struct {
	endless
	max int64
}

func (e *endlessHead) Read(context.Context, string) (io.ReadCloser, error) {
	return nil, errors.New("o Read traz o arquivo inteiro")
}

func (e *endlessHead) ReadHead(_ context.Context, _ string, max int64) (io.ReadCloser, error) {
	e.max = max
	return io.NopCloser(io.LimitReader(e.body(), max)), nil
}

func TestPeekStopsReadingEndlessLock(t *testing.T) {
	l := newLoc(t)
	plain, head := &endless{Transport: l.T}, &endlessHead{endless: endless{Transport: l.T}}
	for name, c := range map[string]struct {
		t transport.Transport
		e *endless
	}{"Read": {plain, plain}, "ReadHead": {head, &head.endless}} {
		l.T = c.t
		if li, err := Peek(ctx, l); err != nil || li == nil || li.Token != "" || c.e.read != maxLock+1 {
			t.Errorf("%s: %+v, %v, %d bytes lidos", name, li, err, c.e.read)
		}
	}
	if head.max != maxLock+1 {
		t.Errorf("ReadHead pedido com %d", head.max)
	}
}

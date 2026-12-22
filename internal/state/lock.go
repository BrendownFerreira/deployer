package state

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/BrendownFerreira/deployer/internal/transport"
)

const (
	lockName  = "lock"
	staleLock = 30 * time.Minute
)

var (
	RenewEvery = 5 * time.Minute // a trava viva é regravada; só a de um push morto chega a staleLock
	settle     = 2 * time.Second // espera para ver quem ficou com a trava quando a criação não decide
)

type LockInfo struct {
	Host  string    `json:"host"`
	PID   int       `json:"pid"`
	Time  time.Time `json:"time"`
	Token string    `json:"token"`
}

type ErrLocked struct{ Info LockInfo }

func (e ErrLocked) Error() string {
	if e.Info.Token == "" {
		return "alvo bloqueado por outro push"
	}
	return fmt.Sprintf("alvo bloqueado por %s (pid %d) desde %s", e.Info.Host, e.Info.PID, e.Info.Time.Local().Format(time.DateTime))
}

// Peek devolve o lock atual, ou nil, nil quando não há. Um lock ilegível vira um
// LockInfo vazio (Time zero), que conta como abandonado e pode ser retomado.
func Peek(ctx context.Context, l Location) (*LockInfo, error) {
	b, err := readAll(ctx, l, lockName)
	for range 3 { // no Windows, a leitura no instante em que o dono regrava ou solta a trava é negada
		if err == nil || !errors.Is(err, fs.ErrPermission) && !errors.Is(err, syscall.Errno(32)) {
			break
		}
		time.Sleep(30 * time.Millisecond)
		b, err = readAll(ctx, l, lockName)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var li LockInfo
	if json.Unmarshal(b, &li) != nil {
		return &LockInfo{}, nil
	}
	return &li, nil
}

func pause(ctx context.Context, d time.Duration) error {
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Acquire pega o lock. force ignora um lock recente de outro processo. Quando passa por cima
// de um lock existente (abandonado ou forçado), devolve o antigo em stale. Até o release o lock é
// renovado; lost é chamado (uma vez, de outra goroutine) se ele deixar de ser nosso.
func Acquire(ctx context.Context, l Location, force bool, lost func()) (release func(), stale *LockInfo, err error) {
	if err = l.T.Mkdir(ctx, l.Dir); err != nil {
		return nil, nil, err
	}
	p := transport.Join(l.Dir, lockName)
	cur, err := Peek(ctx, l)
	if err == nil && cur != nil && cur.Token == "" { // sem conteúdo: alguém pode estar no meio da criação
		if err = pause(ctx, settle); err == nil {
			cur, err = Peek(ctx, l)
		}
	}
	if err != nil {
		return nil, nil, err
	}
	var rmErr error
	if cur != nil {
		if time.Since(cur.Time) < staleLock && !force {
			return nil, nil, ErrLocked{*cur}
		}
		stale = cur
		if rmErr = l.T.Remove(ctx, p); errors.Is(rmErr, fs.ErrNotExist) {
			rmErr = nil
		}
	}
	host, _ := os.Hostname()
	tok := make([]byte, 16)
	if _, err = rand.Read(tok); err != nil {
		return nil, nil, err
	}
	me := LockInfo{Host: host, PID: os.Getpid(), Time: time.Now().UTC(), Token: hex.EncodeToString(tok)}
	b, _ := json.Marshal(me)
	err = l.T.Create(ctx, p, b)
	unsure := stale != nil // outro que viu o mesmo lock abandonado pode apagar o que acabamos de criar
	if errors.Is(err, transport.ErrUnsupported) {
		// shortcut: sem criação exclusiva (FTP com state_dir) vale a última gravação, conferida após settle.
		unsure = true
		err = l.T.Write(ctx, p, strings.NewReader(string(b)), 0o600)
	}
	if errors.Is(err, fs.ErrExist) { // de outro push, ou nosso, se a conexão caiu antes da resposta
		unsure, err = true, nil
	}
	if err == nil && unsure {
		err = pause(ctx, settle)
	}
	var got *LockInfo
	if err == nil {
		got, err = Peek(ctx, l)
	}
	mine := func(li *LockInfo) bool { return li != nil && li.Token == me.Token }
	drop := func(ctx context.Context) {
		if cur, err := Peek(ctx, l); err == nil && mine(cur) {
			l.T.Remove(ctx, p)
		}
	}
	if err != nil {
		drop(context.WithoutCancel(ctx)) // cancelado ou sem resposta depois de criar
		return nil, nil, err
	}
	if !mine(got) {
		if got == nil {
			got = &LockInfo{}
		}
		if rmErr != nil && stale != nil && got.Token == stale.Token {
			return nil, nil, fmt.Errorf("lock anterior não apagado: %w", rmErr)
		}
		return nil, nil, ErrLocked{*got}
	}

	rctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		// a 1ª conferência vem cedo: pega o push que apagou o nosso lock achando que era o abandonado
		for wait := min(settle, RenewEvery); pause(rctx, wait) == nil; wait = RenewEvery {
			cur, err := Peek(rctx, l)
			if err != nil {
				continue // rede: o próximo ciclo tenta de novo, bem antes de staleLock
			}
			if !mine(cur) {
				if lost != nil {
					lost()
				}
				return
			}
			me.Time = time.Now().UTC()
			b, _ := json.Marshal(me)
			l.T.Write(rctx, p, strings.NewReader(string(b)), 0o600)
		}
	}()
	release = func() {
		stop()
		<-done
		// contexto novo: o release roda no encerramento, quando ctx pode já ter sido cancelado
		drop(context.Background())
	}
	return release, stale, nil
}

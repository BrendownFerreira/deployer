package state

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"syscall"
	"time"

	"github.com/BrendownFerreira/deployer/internal/transport"
)

const (
	lockName  = "lock"
	staleLock = 30 * time.Minute
)

var (
	RenewEvery = time.Minute     // a trava viva é regravada; só a de um push morto chega a staleLock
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

// Lock é o lock nas mãos deste push.
type Lock struct {
	l    Location
	path string
	info LockInfo // só a renovação altera
	stop context.CancelFunc
	done chan struct{}
}

func (k *Lock) mine(li *LockInfo) bool { return li != nil && li.Token == k.info.Token }

// Held relê o lock e diz se ele ainda é nosso. Sem resposta do destino vale true: não há como saber.
func (k *Lock) Held(ctx context.Context) bool {
	cur, err := Peek(ctx, k.l)
	return err != nil || k.mine(cur)
}

func (k *Lock) drop(ctx context.Context) {
	if cur, err := Peek(ctx, k.l); err == nil && k.mine(cur) {
		k.l.T.Remove(ctx, k.path)
	}
}

// Release para a renovação e apaga o lock, se ainda for nosso.
func (k *Lock) Release() {
	k.stop()
	<-k.done
	// contexto novo: roda no encerramento, quando o do push pode já ter sido cancelado
	k.drop(context.Background())
}

// renew regrava o horário. Quem assume o lock só confere que ficou com ele depois de settle: a gravação
// tem de cair dentro de settle da leitura, senão (rede que caiu no meio) passaria por cima do novo dono.
func (k *Lock) renew(ctx context.Context) (held, done bool) {
	start := time.Now()
	cur, err := Peek(ctx, k.l)
	if err != nil || time.Since(start) > settle/2 {
		return true, false
	}
	if !k.mine(cur) {
		return false, false
	}
	ctx, cancel := context.WithDeadline(ctx, start.Add(settle))
	defer cancel()
	k.info.Time = now()
	b, _ := json.Marshal(k.info)
	if err = k.l.T.Rewrite(ctx, k.path, b); errors.Is(err, transport.ErrUnsupported) {
		err = k.l.T.Write(ctx, k.path, bytes.NewReader(b), 0o600)
	}
	return true, err == nil
}

func (k *Lock) keep(ctx context.Context, lost func()) {
	defer close(k.done)
	// a 1ª conferência vem cedo: pega o push que apagou o nosso lock achando que era o abandonado
	next := time.Now().Round(0).Add(min(settle, RenewEvery))
	// Round(0): vale o relógio de parede, que anda com a máquina suspensa; ao acordar, confere logo
	for pause(ctx, min(5*time.Second, RenewEvery, settle)) == nil {
		if time.Now().Round(0).Before(next) {
			continue
		}
		held, done := k.renew(ctx)
		if !held {
			if lost != nil {
				lost()
			}
			return
		}
		if done {
			next = time.Now().Round(0).Add(RenewEvery)
		}
	}
}

// now tem precisão de segundo para o JSON ter sempre o mesmo tamanho (ver Rewrite).
func now() time.Time { return time.Now().UTC().Truncate(time.Second) }

// Acquire pega o lock. force ignora um lock recente de outro processo. Quando passa por cima
// de um lock existente (abandonado ou forçado), devolve o antigo em stale. Até o Release o lock é
// renovado; lost é chamado (uma vez, de outra goroutine) se ele deixar de ser nosso.
func Acquire(ctx context.Context, l Location, force bool, lost func()) (lock *Lock, stale *LockInfo, err error) {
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
	k := &Lock{l: l, path: p, info: LockInfo{Host: host, PID: os.Getpid(), Time: now(), Token: hex.EncodeToString(tok)}, done: make(chan struct{})}
	b, _ := json.Marshal(k.info)
	err = l.T.Create(ctx, p, b)
	unsure := stale != nil // outro que viu o mesmo lock abandonado pode apagar o que acabamos de criar
	if errors.Is(err, transport.ErrUnsupported) {
		// shortcut: sem criação exclusiva (FTP com state_dir) vale a última gravação, conferida após settle.
		unsure = true
		err = l.T.Write(ctx, p, bytes.NewReader(b), 0o600)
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
	if err != nil {
		k.drop(context.WithoutCancel(ctx)) // cancelado ou sem resposta depois de criar
		return nil, nil, err
	}
	if !k.mine(got) {
		if got == nil {
			got = &LockInfo{}
		}
		if rmErr != nil && stale != nil && got.Token == stale.Token {
			return nil, nil, fmt.Errorf("lock anterior não apagado: %w", rmErr)
		}
		return nil, nil, ErrLocked{*got}
	}

	rctx, stop := context.WithCancel(context.Background())
	k.stop = stop
	go k.keep(rctx, lost)
	return k, stale, nil
}

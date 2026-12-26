package state

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"sync"
	"syscall"
	"time"

	"github.com/BrendownFerreira/deployer/internal/transport"
)

const (
	lockName  = "lock"
	staleLock = 30 * time.Minute
	deadLock  = 3 * time.Minute // idem, quando o processo era desta máquina e já terminou
	maxLock   = 64 << 10        // a nossa tem poucas centenas de bytes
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

// Abandoned diz se o push dono da trava morreu: ninguém a renova há staleLock, ou há deadLock se ele era desta
// máquina e o processo já terminou. O deadLock protege quem tem o mesmo nome de máquina e outros PIDs, como o WSL.
func (li LockInfo) Abandoned(now time.Time) bool {
	age := now.Sub(li.Time)
	if age < deadLock || age >= staleLock {
		return age >= staleLock
	}
	host, err := os.Hostname()
	return err == nil && li.Host == host && li.PID > 0 && exited(li.PID)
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
	b, err := readLock(ctx, l)
	for range 3 { // no Windows, a leitura no instante em que o dono regrava ou solta a trava é negada
		if err == nil || !errors.Is(err, fs.ErrPermission) && !errors.Is(err, syscall.Errno(32)) {
			break
		}
		time.Sleep(30 * time.Millisecond)
		b, err = readLock(ctx, l)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var li LockInfo
	if len(b) > maxLock || json.Unmarshal(b, &li) != nil {
		return &LockInfo{}, nil
	}
	return &li, nil
}

// readLock lê no máximo um byte além do teto, que é o que basta para saber que passou dele.
func readLock(ctx context.Context, l Location) ([]byte, error) {
	p := transport.Join(l.Dir, lockName)
	var rc io.ReadCloser
	var err error
	if h, ok := l.T.(transport.HeadReader); ok {
		rc, err = h.ReadHead(ctx, p, maxLock+1)
	} else {
		rc, err = l.T.Read(ctx, p)
	}
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(io.LimitReader(rc, maxLock+1))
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
	stop context.CancelFunc
	done chan struct{}

	mu   sync.Mutex // Held não lê no meio de uma renovação
	info LockInfo
	last time.Time // última gravação que deu certo
}

func (k *Lock) mine(li *LockInfo) bool { return li != nil && li.Token == k.info.Token }

// gone diz se o lock deixou de ser nosso. Confere duas vezes: parar um push saudável por uma leitura
// ruim é pior que esperar settle. Sem resposta do destino vale false: não há como saber.
func (k *Lock) gone(ctx context.Context) bool {
	for range 2 {
		cur, err := Peek(ctx, k.l)
		if err != nil || k.mine(cur) {
			return false
		}
		if pause(ctx, settle) != nil {
			return false
		}
	}
	return true
}

// Held relê o lock e diz se ele ainda é nosso.
func (k *Lock) Held(ctx context.Context) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return !k.gone(ctx)
}

func (k *Lock) drop(ctx context.Context) error {
	cur, err := Peek(ctx, k.l)
	if err != nil || !k.mine(cur) {
		return err
	}
	if err = k.l.T.Remove(ctx, k.path); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// Release para a renovação e apaga o lock, se ainda for nosso. Com erro, ele pode ter ficado no destino.
func (k *Lock) Release() error {
	k.stop()
	<-k.done
	// contexto novo: roda no encerramento, quando o do push pode já ter sido cancelado
	return k.drop(context.Background())
}

// renew regrava o horário, sem nunca passar por cima de quem assumiu o lock: quem assume apaga e recria
// o arquivo, e Rewrite só grava no arquivo que acabou de conferir.
func (k *Lock) renew(ctx context.Context) (held, done bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.info.Time = now()
	b, _ := json.Marshal(k.info)
	err := k.l.T.Rewrite(ctx, k.path, b, func(cur []byte) bool {
		var li LockInfo
		return json.Unmarshal(cur, &li) == nil && k.mine(&li)
	})
	if errors.Is(err, transport.ErrUnsupported) {
		err = k.overwrite(ctx, b)
	}
	if errors.Is(err, transport.ErrChanged) || errors.Is(err, fs.ErrNotExist) {
		return !k.gone(ctx), false
	}
	if err == nil {
		k.last = time.Now()
	}
	return true, err == nil
}

// overwrite é o renew de quem não tem Rewrite (FTP). Quem assume o lock espera settle antes de conferir
// que ficou com ele, então a gravação tem de cair dentro de settle da leitura. Numa rede em que nunca
// cabe, passados 10 min grava assim mesmo: parecer abandonado seria pior.
func (k *Lock) overwrite(ctx context.Context, b []byte) error {
	start := time.Now()
	cur, err := Peek(ctx, k.l)
	if err != nil {
		return err
	}
	if !k.mine(cur) {
		return transport.ErrChanged
	}
	if time.Since(k.last) < staleLock/3 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, start.Add(settle))
		defer cancel()
	}
	return k.l.T.Write(ctx, k.path, bytes.NewReader(b), 0o600)
}

func (k *Lock) keep(ctx context.Context, lost func()) {
	defer close(k.done)
	// a 1ª conferência vem cedo: pega o push que apagou o nosso lock achando que era o abandonado
	last, wait := time.Now(), min(settle, RenewEvery)
	for pause(ctx, min(5*time.Second, RenewEvery, settle)) == nil {
		// o relógio de parede anda com a máquina suspensa (ao acordar, confere logo); o monotônico não recua
		wall := time.Now().Round(0).Sub(last.Round(0))
		if time.Since(last) < wait && wall < wait {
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
			last, wait = time.Now(), RenewEvery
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
		if !cur.Abandoned(time.Now()) && !force {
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
	k := &Lock{l: l, path: p, info: LockInfo{Host: host, PID: os.Getpid(), Time: now(), Token: hex.EncodeToString(tok)}, done: make(chan struct{}), last: time.Now()}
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

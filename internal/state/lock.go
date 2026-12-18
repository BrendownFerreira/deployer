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
	"time"

	"github.com/BrendownFerreira/deployer/internal/transport"
)

const (
	lockName  = "lock"
	staleLock = 30 * time.Minute
)

type LockInfo struct {
	Host  string    `json:"host"`
	PID   int       `json:"pid"`
	Time  time.Time `json:"time"`
	Token string    `json:"token"`
}

type ErrLocked struct{ Info LockInfo }

func (e ErrLocked) Error() string {
	return fmt.Sprintf("alvo bloqueado por %s (pid %d) desde %s", e.Info.Host, e.Info.PID, e.Info.Time.Local().Format(time.DateTime))
}

// Peek devolve o lock atual, ou nil, nil quando não há. Um lock ilegível vira um
// LockInfo vazio (Time zero), que conta como abandonado e pode ser retomado.
func Peek(ctx context.Context, l Location) (*LockInfo, error) {
	b, err := readAll(ctx, l, lockName)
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

// Acquire pega o lock. force ignora um lock recente de outro processo. Quando passa por cima
// de um lock existente (abandonado ou forçado), devolve o antigo em stale.
func Acquire(ctx context.Context, l Location, force bool) (release func(), stale *LockInfo, err error) {
	if err = l.T.Mkdir(ctx, l.Dir); err != nil {
		return nil, nil, err
	}
	cur, err := Peek(ctx, l)
	if err != nil {
		return nil, nil, err
	}
	if cur != nil {
		if time.Since(cur.Time) < staleLock && !force {
			return nil, nil, ErrLocked{*cur}
		}
		stale = cur
	}
	host, _ := os.Hostname()
	tok := make([]byte, 16)
	if _, err = rand.Read(tok); err != nil {
		return nil, nil, err
	}
	me := LockInfo{Host: host, PID: os.Getpid(), Time: time.Now().UTC(), Token: hex.EncodeToString(tok)}
	b, _ := json.Marshal(me)
	p := transport.Join(l.Dir, lockName)
	// shortcut: lock gravar-e-reler tem janela de corrida curta; trocar por criação exclusiva onde o transporte suportar, se houver colisão real.
	if err = l.T.Write(ctx, p, strings.NewReader(string(b)), 0o600); err != nil {
		return nil, nil, err
	}
	got, err := Peek(ctx, l)
	if err != nil {
		return nil, nil, err
	}
	if got == nil || got.Token != me.Token {
		if got == nil {
			got = &LockInfo{}
		}
		return nil, nil, ErrLocked{*got}
	}
	release = func() {
		// contexto novo: o release roda no encerramento, quando ctx pode já ter sido cancelado
		bg := context.Background()
		if cur, err := Peek(bg, l); err == nil && cur != nil && cur.Token == me.Token {
			l.T.Remove(bg, p)
		}
	}
	return release, stale, nil
}

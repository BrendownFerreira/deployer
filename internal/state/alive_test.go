package state

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/BrendownFerreira/deployer/internal/transport"
)

// deadPID devolve o PID de um processo desta máquina que já terminou.
func deadPID(t *testing.T) int {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	return cmd.Process.Pid
}

// O push que morreu nesta máquina não prende o alvo por 30 min. Com o processo vivo, noutra máquina ou com a trava
// recém-renovada (o WSL tem o mesmo nome de máquina e outros PIDs), ela continua valendo.
func TestDeadLocalPushIsAbandoned(t *testing.T) {
	fastLock(t, time.Hour, time.Millisecond)
	host, _ := os.Hostname()
	dead := deadPID(t)
	for _, c := range []struct {
		name string
		li   LockInfo
		free bool
	}{
		{"morto há 5 min", LockInfo{Host: host, PID: dead, Time: time.Now().Add(-5 * time.Minute), Token: "x"}, true},
		{"morto agora", LockInfo{Host: host, PID: dead, Time: time.Now(), Token: "x"}, false},
		{"vivo", LockInfo{Host: host, PID: os.Getppid(), Time: time.Now().Add(-5 * time.Minute), Token: "x"}, false},
		{"outra máquina", LockInfo{Host: host + "-2", PID: dead, Time: time.Now().Add(-5 * time.Minute), Token: "x"}, false},
	} {
		l := newLoc(t)
		putLock(t, l, c.li)
		k, stale, err := Acquire(ctx, l, false, nil)
		if (err == nil) != c.free || c.free && stale == nil {
			t.Errorf("%s: %v, stale %v", c.name, err, stale)
		}
		if err == nil {
			k.Release()
		}
	}
}

type stuck struct{ transport.Transport }

func (stuck) Remove(context.Context, string) error { return errors.New("a conexão caiu") }

// Trava que não deu para apagar é avisada: sem isso, o push seguinte é recusado sem explicação.
func TestReleaseReportsFailure(t *testing.T) {
	fastLock(t, time.Hour, time.Millisecond)
	l := newLoc(t)
	k, _, err := Acquire(ctx, l, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	k.l.T = stuck{l.T}
	if err := k.Release(); err == nil {
		t.Error("a falha ao soltar a trava ficou calada")
	}
}

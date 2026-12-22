//go:build unix

package cli

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/transport"
	"github.com/BrendownFerreira/deployer/internal/transport/local"
)

// slowRemove demora a soltar a trava, como um servidor distante.
type slowRemove struct{ transport.Transport }

func (s slowRemove) Remove(ctx context.Context, p string) error {
	time.Sleep(500 * time.Millisecond)
	return s.Transport.Remove(ctx, p)
}

// Fechar o terminal manda SIGHUP duas vezes (o shell e o kernel): a segunda não pode matar o push antes de soltar a trava.
func TestSecondHangupStillReleasesLock(t *testing.T) {
	if cfg := os.Getenv("DEPLOYER_TEST_PUSH"); cfg != "" { // processo filho
		r, _ := io.Pipe()
		env := Env{IsTTY: func() bool { return true }, Getenv: os.Getenv, Now: time.Now,
			Connect: func(context.Context, *config.Target, bool) (transport.Transport, error) {
				return slowRemove{local.New(1)}, nil
			}}
		os.Exit(MainEnv([]string{"push", "local", "-c", cfg}, r, io.Discard, io.Discard, env))
	}
	f := setup(t, nil)
	c := exec.Command(os.Args[0], "-test.run=^TestSecondHangupStillReleasesLock$")
	c.Env = append(os.Environ(), "DEPLOYER_TEST_PUSH="+f.cfg)
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	locks := func() []string { l, _ := filepath.Glob(filepath.Join(f.stateDir, "*", "lock")); return l }
	for end := time.Now().Add(5 * time.Second); len(locks()) == 0 && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
	}
	time.Sleep(200 * time.Millisecond)
	c.Process.Signal(syscall.SIGHUP)
	time.Sleep(150 * time.Millisecond)
	c.Process.Signal(syscall.SIGHUP)
	c.Wait()
	if code := c.ProcessState.ExitCode(); code != 1 || len(locks()) != 0 {
		t.Fatalf("código %d (-1 = morto pelo sinal), travas deixadas: %v", code, locks())
	}
}

//go:build unix

package cli

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Um kill (ou o CI cancelando o job) na pergunta encerra com calma e solta a trava.
func TestSignalsReleaseLock(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(sig.String(), func(t *testing.T) {
			f := setup(t, nil)
			r, w := io.Pipe()
			defer w.Close()
			env := Env{IsTTY: func() bool { return true }, Getenv: os.Getenv, Now: time.Now}
			var out, errb bytes.Buffer
			done := make(chan int, 1)
			go func() { done <- MainEnv([]string{"push", "local", "-c", f.cfg}, r, &out, &errb, env) }()
			locks := func() []string { l, _ := filepath.Glob(filepath.Join(f.stateDir, "*", "lock")); return l }
			for end := time.Now().Add(5 * time.Second); len(locks()) == 0; time.Sleep(10 * time.Millisecond) {
				if time.Now().After(end) {
					t.Fatal("a trava não apareceu")
				}
			}
			time.Sleep(200 * time.Millisecond) // chega à pergunta
			syscall.Kill(os.Getpid(), sig)
			select {
			case code := <-done:
				if code != 1 || !strings.Contains(errb.String(), "cancelado") {
					t.Errorf("código %d, stderr %s", code, errb.String())
				}
			case <-time.After(5 * time.Second):
				t.Fatal("não encerrou")
			}
			if l := locks(); len(l) != 0 {
				t.Errorf("trava deixada: %v", l)
			}
		})
	}
}

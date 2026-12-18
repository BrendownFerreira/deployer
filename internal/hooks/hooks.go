// Package hooks executa listas de comandos antes e depois do envio, no local ou no servidor.
package hooks

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/BrendownFerreira/deployer/internal/transport"
)

const maxOutput = 65536

// Exec executa um comando; exit != 0 não é erro, err é só falha ao executar.
type Exec func(ctx context.Context, cmd string, stdout, stderr io.Writer) (int, error)

// Result é o registro de um comando executado.
type Result struct {
	Where    string `json:"where"`
	Phase    string `json:"phase"`
	Command  string `json:"command"`
	ExitCode *int   `json:"exit_code"`
	Output   string `json:"output"`
}

// Error é a falha de um comando (saída diferente de 0).
type Error struct {
	Where, Phase, Command string
	ExitCode              int
}

func (e *Error) Error() string {
	return fmt.Sprintf("hook %s %s falhou (saída %d): %s", e.Where, e.Phase, e.ExitCode, e.Command)
}

// Quote põe s entre aspas simples POSIX.
func Quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// Local executa no shell da máquina (sh -c; cmd /S /C no Windows), em dir.
func Local(dir string) Exec {
	return func(ctx context.Context, cmd string, stdout, stderr io.Writer) (int, error) {
		c := shellCmd(ctx, cmd)
		c.Dir, c.Stdout, c.Stderr = dir, stdout, stderr
		c.WaitDelay = 2 * time.Second
		err := c.Run()
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode(), nil
		}
		if err != nil {
			return -1, err
		}
		return 0, nil
	}
}

// Remote executa via r, a partir de root.
func Remote(r transport.Runner, root string) Exec {
	return func(ctx context.Context, cmd string, stdout, stderr io.Writer) (int, error) {
		return r.Run(ctx, "cd "+Quote(root)+" || exit 1; "+cmd, stdout, stderr)
	}
}

// tail guarda só os últimos maxOutput bytes escritos.
type tail struct {
	mu sync.Mutex
	b  []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > maxOutput {
		t.b = append(t.b[:0], t.b[len(t.b)-maxOutput:]...)
	}
	return len(p), nil
}

// lockedWriter serializa as escritas de stdout e stderr, que um Exec pode fazer de goroutines distintas.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// RunPhase roda run em ordem e para no primeiro código != 0. shown é a forma crua (Command e linha mostrada).
// Com capture, a saída vai para Result.Output; sem, para out, precedida da linha "> [local|remoto] cmd".
func RunPhase(ctx context.Context, ex Exec, where, phase string, shown, run []string, out io.Writer, capture bool) ([]Result, error) {
	label := "local"
	if where == "remote" {
		label = "remoto"
	}
	var res []Result
	for i, cmd := range run {
		if err := ctx.Err(); err != nil { // Ctrl-C antes de despachar: nada mais roda
			return res, err
		}
		r := Result{Where: where, Phase: phase, Command: shown[i]}
		var w io.Writer = &lockedWriter{w: out}
		var t tail
		if capture {
			w = &t
		} else {
			fmt.Fprintf(out, "> [%s] %s\n", label, shown[i])
		}
		code, err := ex(ctx, cmd, w, w)
		r.Output = string(t.b)
		if cerr := ctx.Err(); cerr != nil {
			res = append(res, r)
			return res, cerr
		}
		if err != nil {
			res = append(res, r)
			return res, fmt.Errorf("hook %s %s: %s: %w", where, phase, shown[i], err)
		}
		r.ExitCode = &code
		res = append(res, r)
		if code != 0 {
			return res, &Error{where, phase, shown[i], code}
		}
	}
	return res, nil
}

package cli

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/state"
	"github.com/BrendownFerreira/deployer/internal/transport"
)

// thief é um alvo em que, durante o hook remoto, outro push assume a trava à força.
type thief struct {
	*fakeRunner
	t        *testing.T
	stateDir string
	lock     string
}

func (h *thief) Run(ctx context.Context, _ string, _, _ io.Writer) (int, error) {
	l, _ := filepath.Glob(filepath.Join(h.stateDir, "*", "lock"))
	if len(l) != 1 {
		h.t.Errorf("trava: %v", l)
		return 1, nil
	}
	h.lock = l[0]
	write(h.t, h.lock, `{"host":"outra","time":"`+time.Now().UTC().Format(time.RFC3339)+`","token":"y"}`)
	select { // o push devia ser cancelado bem antes disto
	case <-ctx.Done():
		return -1, ctx.Err()
	case <-time.After(3 * time.Second):
		return 0, nil
	}
}

func TestPushStopsWhenLockIsTaken(t *testing.T) {
	old := state.RenewEvery
	state.RenewEvery = 50 * time.Millisecond
	defer func() { state.RenewEvery = old }()
	f, fr, env := hooksFx(t, map[string]any{"remote": map[string]any{"before": []string{"x"}}})
	th := &thief{fakeRunner: fr, t: t, stateDir: f.stateDir}
	env.Connect = func(context.Context, *config.Target, bool) (transport.Transport, error) { return th, nil }
	code, _, errs := runHk(t, env, "push", "local", "--yes", "-c", f.cfg)
	if code != 1 || !strings.Contains(errs, "assumiu") {
		t.Fatalf("código %d, stderr: %s", code, errs)
	}
	if _, err := os.Stat(filepath.Join(f.dst, "a.txt")); err == nil {
		t.Error("continuou enviando com a trava de outro push")
	}
	if b, _ := os.ReadFile(th.lock); !strings.Contains(string(b), "outra") {
		t.Errorf("a trava do outro push sumiu: %q", b)
	}
	if m, _ := filepath.Glob(filepath.Join(f.stateDir, "*", "manifest-*")); len(m) != 0 {
		t.Errorf("gravou manifesto por cima do outro push: %v", m)
	}
}

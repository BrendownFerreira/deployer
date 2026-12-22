package cli

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Microsoft/go-winio"
)

// spy abre um pipe nomeado e conta as conexões: faz o papel do servidor SMB de um config hostil,
// porque os dois têm um "volume" que não é letra e o Windows conecta ao fazer stat.
func spy(t *testing.T, name string) *atomic.Int32 {
	t.Helper()
	l, err := winio.ListenPipe(`\\.\pipe\`+name, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	var n atomic.Int32
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			n.Add(1)
			c.Close()
		}
	}()
	return &n
}

func TestNothingTouchesRemotePathBeforeTrust(t *testing.T) {
	name := fmt.Sprintf("deployer-teste-%d", os.Getpid())
	hits := spy(t, name)
	// ready prova que a sonda vê um stat agora, e deixa o contador zerado e o pipe pronto para o próximo.
	ready := func() {
		t.Helper()
		for range 100 {
			_, _ = os.Lstat(`\\.\pipe\` + name)
			time.Sleep(20 * time.Millisecond)
			if hits.Swap(0) > 0 {
				return
			}
		}
		t.Fatal("a sonda não vê o stat: o teste não provaria nada")
	}
	f := setup(t, nil)
	write(t, filepath.Join(f.src, "x"), "x")
	for _, c := range []struct {
		field, source string
		extra         map[string]any
	}{
		{"source", "//./pipe/" + name, map[string]any{}},
		{"files", "//./pipe", map[string]any{"files": map[string]any{name: "x"}}},
		{"key", ".", map[string]any{"key": "//./pipe/" + name}},
	} {
		tg := map[string]any{"type": "sftp", "host": "127.0.0.1", "port": 1, "user": "u", "path": "/x"}
		maps.Copy(tg, c.extra)
		rawRewrite(t, f, func(cfg map[string]any) {
			cfg["source"], cfg["targets"] = c.source, map[string]any{"r": tg}
		})
		untrust(t)
		for want, args := range map[int][]string{2: {"plan", "r"}, 0: {"validate"}, -1: {"explain", name, "--target", "r"}} {
			ready()
			code, _, errs := run(t, false, append(args, "-c", f.cfg)...)
			if want >= 0 && code != want {
				t.Errorf("%s, %v: código %d %s", c.field, args, code, errs)
			}
			time.Sleep(50 * time.Millisecond) // o Accept conta depois do stat
			if n := hits.Load(); n != 0 {
				t.Errorf("%s, %v: %d conexões antes da confiança", c.field, args, n)
			}
		}
	}
}

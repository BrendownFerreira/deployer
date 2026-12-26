package sftp

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	psftp "github.com/pkg/sftp"

	"github.com/BrendownFerreira/deployer/internal/transport"
)

// tree tem 6 pastas em /w, cada uma com uma subpasta e um arquivo.
type tree struct{ fail string } // fail: esta pasta não abre

func (s tree) Filelist(r *psftp.Request) (psftp.ListerAt, error) {
	if s.fail != "" && strings.HasSuffix(r.Filepath, s.fail) {
		return nil, os.ErrPermission
	}
	var out sameDir
	switch strings.Count(r.Filepath, "/") {
	case 1:
		for i := range 6 {
			out = append(out, entry{name: fmt.Sprintf("d%d", 5-i), mode: os.ModeDir | 0o755})
		}
	case 2:
		out = sameDir{entry{name: "sub", mode: os.ModeDir | 0o755}, entry{name: "f", mode: 0o644}}
	}
	return out, nil
}

// endless é o servidor em que toda pasta tem outras duas, sem fim.
type endless struct{}

func (endless) Filelist(*psftp.Request) (psftp.ListerAt, error) {
	var out sameDir
	for _, c := range "ab" {
		out = append(out, entry{name: strings.Repeat(string(c), 200), mode: os.ModeDir | 0o755})
	}
	return out, nil
}

// delayed repassa cada pedaço d depois, sem segurar os seguintes, como uma rede distante.
func delayed(dst io.WriteCloser, src io.Reader, d time.Duration) {
	type chunk struct {
		b  []byte
		at time.Time
	}
	ch := make(chan chunk, 1024)
	go func() {
		defer close(ch)
		for {
			b := make([]byte, 32<<10)
			n, err := src.Read(b)
			if n > 0 {
				ch <- chunk{b[:n], time.Now().Add(d)}
			}
			if err != nil {
				return
			}
		}
	}()
	defer dst.Close()
	for c := range ch {
		time.Sleep(time.Until(c.at))
		if _, err := dst.Write(c.b); err != nil {
			return
		}
	}
}

// listFar lista /w através de uma rede com 20 ms de ida e volta e diz quanto levou.
func listFar(t *testing.T, tr tree, conc int, prune func(string, bool) bool) ([]transport.Info, time.Duration, error) {
	t.Helper()
	s := startServer(t, srvOpts{password: "s3", list: tr})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		up, err := net.Dial("tcp", s.addr)
		if err != nil {
			c.Close()
			return
		}
		go delayed(up, c, 10*time.Millisecond)
		delayed(c, up, 10*time.Millisecond)
	}()
	far := &testServer{host: s.host, addr: ln.Addr().String(), port: ln.Addr().(*net.TCPAddr).Port}
	tg := target(far)
	tg.PasswordEnv, tg.Concurrency = "PW", conc
	cl, err := Dial(bg, tg, Options{KnownHostsPath: knownHostsFor(t, far), HomeDir: t.TempDir(), NoAgent: true,
		Getenv: func(k string) string { return map[string]string{"PW": "s3"}[k] }})
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	start := time.Now()
	is, err := cl.List(bg, "/w", prune)
	return is, time.Since(start), err
}

// A leitura usa o concurrency do alvo e devolve a mesma lista, na ordem de quem lê uma pasta por vez.
func TestListReadsFoldersInParallel(t *testing.T) {
	var want []string
	for i := range 6 {
		if d := fmt.Sprintf("d%d", 5-i); d != "d3" {
			want = append(want, d, d+"/sub", d+"/f")
		}
	}
	took := map[int]time.Duration{}
	for _, conc := range []int{1, 6} {
		calls, inside := 0, false // sem trava: o prune roda um por vez
		is, d, err := listFar(t, tree{}, conc, func(rel string, _ bool) bool {
			if inside {
				t.Error("prune chamado ao mesmo tempo")
			}
			inside = true
			calls++
			time.Sleep(time.Millisecond)
			inside = false
			return rel == "d3"
		})
		var got []string
		for _, i := range is {
			got = append(got, i.Path)
		}
		if err != nil || !slices.Equal(got, want) || calls != 16 {
			t.Errorf("concurrency %d: %v, %v, %d consultas", conc, got, err, calls)
		}
		took[conc] = d
	}
	if took[6] > took[1]/2 { // 11 pastas em fila contra 3 níveis
		t.Errorf("em fila %v, com 6 ao mesmo tempo %v", took[1], took[6])
	}
}

// Uma pasta que não abre derruba a listagem inteira: com a lista pela metade, o push erraria o plano.
func TestListFailsWhole(t *testing.T) {
	is, _, err := listFar(t, tree{fail: "/d2/sub"}, 4, nil)
	if err == nil || len(is) != 0 || !strings.Contains(err.Error(), "permission denied") {
		t.Errorf("%d itens, %v", len(is), err)
	}
}

// Com pastas que se repetem e se dividem, a leitura desce logo ao limite de profundidade, em vez de encher a memória.
func TestListEndlessTreeStopsEarly(t *testing.T) {
	cl, _ := passwordTransport(t, srvOpts{list: endless{}})
	defer cl.Close()
	ctx, stop := context.WithCancel(bg)
	defer stop()
	seen := 0
	_, err := cl.List(ctx, "/w", func(string, bool) bool {
		if seen++; seen > 2000 {
			stop()
		}
		return false
	})
	if err == nil || !strings.Contains(err.Error(), "sem fim") {
		t.Errorf("%d itens lidos, %v", seen, err)
	}
}

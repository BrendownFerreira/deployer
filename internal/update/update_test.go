package update

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type srv struct {
	*httptest.Server
	hits atomic.Int32
	ua   atomic.Value
}

// newSrv responde sempre com body (status 200) e conta as requisições.
func newSrv(t *testing.T, status int, body string) *srv {
	t.Helper()
	s := &srv{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.hits.Add(1)
		s.ua.Store(r.UserAgent())
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}))
	t.Cleanup(s.Close)
	return s
}

func release(tag, url string) string {
	b, _ := json.Marshal(map[string]string{"tag_name": tag, "html_url": url})
	return string(b)
}

const goodURL = "https://github.com/BrendownFerreira/deployer/releases/tag/v1.4.0"

func checker(t *testing.T, s *srv, env map[string]string) *Checker {
	t.Helper()
	return &Checker{
		Endpoint:  s.URL,
		CacheFile: filepath.Join(t.TempDir(), "sub", "update.json"),
		Client:    s.Client(),
		Now:       time.Now,
		Getenv:    func(k string) string { return env[k] },
	}
}

func recv(t *testing.T, ch <-chan *Info) *Info {
	t.Helper()
	select {
	case i := <-ch:
		return i
	case <-time.After(5 * time.Second):
		t.Fatal("canal não fechou")
		return nil
	}
}

func TestNewer(t *testing.T) {
	s := newSrv(t, 200, release("v1.4.0", goodURL))
	got := recv(t, checker(t, s, nil).Start(context.Background(), "1.2.0"))
	if got == nil || *got != (Info{Current: "1.2.0", Latest: "1.4.0", URL: goodURL}) {
		t.Fatalf("got %+v", got)
	}
	if ua, _ := s.ua.Load().(string); ua != "deployer/1.2.0" {
		t.Fatalf("User-Agent %q", ua)
	}
}

func TestNotNewer(t *testing.T) {
	for _, tag := range []string{"v1.2.0", "v1.1.9"} {
		s := newSrv(t, 200, release(tag, goodURL))
		if got := recv(t, checker(t, s, nil).Start(context.Background(), "1.2.0")); got != nil {
			t.Fatalf("%s: got %+v", tag, got)
		}
	}
}

func TestCacheHit(t *testing.T) {
	s := newSrv(t, 200, release("v1.4.0", goodURL))
	c := checker(t, s, nil)
	now := time.Now()
	c.Now = func() time.Time { return now }
	recv(t, c.Start(context.Background(), "1.2.0"))
	now = now.Add(23 * time.Hour)
	if got := recv(t, c.Start(context.Background(), "1.2.0")); got == nil || got.Latest != "1.4.0" {
		t.Fatalf("cache deveria avisar: %+v", got)
	}
	if n := s.hits.Load(); n != 1 {
		t.Fatalf("requisições: %d", n)
	}
	now = now.Add(2 * time.Hour) // 25 h: cache vencido
	recv(t, c.Start(context.Background(), "1.2.0"))
	if n := s.hits.Load(); n != 2 {
		t.Fatalf("requisições: %d", n)
	}
}

func TestCorruptCacheIsMissing(t *testing.T) {
	s := newSrv(t, 200, release("v1.4.0", goodURL))
	c := checker(t, s, nil)
	if err := os.MkdirAll(filepath.Dir(c.CacheFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(c.CacheFile, []byte("{lixo"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := recv(t, c.Start(context.Background(), "1.2.0")); got == nil || s.hits.Load() != 1 {
		t.Fatalf("got %+v hits %d", got, s.hits.Load())
	}
}

func TestSkips(t *testing.T) {
	cases := map[string]struct {
		cur string
		env map[string]string
	}{
		"dev":      {"dev", nil},
		"CI":       {"1.2.0", map[string]string{"CI": "true"}},
		"env":      {"1.2.0", map[string]string{"DEPLOYER_NO_UPDATE_CHECK": "1"}},
		"inválida": {"não-semver", nil},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			s := newSrv(t, 200, release("v1.4.0", goodURL))
			if got := recv(t, checker(t, s, tc.env).Start(context.Background(), tc.cur)); got != nil {
				t.Fatalf("got %+v", got)
			}
			if n := s.hits.Load(); n != 0 {
				t.Fatalf("requisições: %d", n)
			}
		})
	}
}

func TestTimeout(t *testing.T) {
	done := make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(5 * time.Second):
		case <-done:
		}
	}))
	defer s.Close()
	defer close(done)
	c := &Checker{Endpoint: s.URL, Client: s.Client(), Getenv: func(string) string { return "" }}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	t0 := time.Now()
	if got := recv(t, c.Start(ctx, "1.2.0")); got != nil {
		t.Fatalf("got %+v", got)
	}
	if d := time.Since(t0); d > 3*time.Second {
		t.Fatalf("demorou %v", d)
	}
}

func TestServerError(t *testing.T) {
	s := newSrv(t, 500, "boom")
	if got := recv(t, checker(t, s, nil).Start(context.Background(), "1.2.0")); got != nil {
		t.Fatalf("got %+v", got)
	}
	if _, err := checker(t, s, nil).Check(context.Background(), "1.2.0"); err == nil {
		t.Fatal("Check deveria devolver erro")
	}
}

func TestUntrustedRelease(t *testing.T) {
	cases := map[string]struct {
		body, wantURL string
		ok            bool
	}{
		"tag inválida":   {release("latest; rm -rf /", goodURL), "", false},
		"tag vazia":      {`{}`, "", false},
		"json quebrado":  {`<html>`, "", false},
		"url estranha":   {release("v1.4.0", "https://evil.example/x"), fallbackURL, true},
		"url sem https":  {release("v1.4.0", "http://github.com/BrendownFerreira/deployer/x"), fallbackURL, true},
		"url com escape": {release("v1.4.0", "\x1b]0;pwn\x07"), fallbackURL, true},
		"corpo enorme":   {release("v1.4.0", goodURL+strings.Repeat("a", 2<<20)), "", false},
		"url não ASCII":  {release("v1.4.0", goodURL+"é"), fallbackURL, true},
		"url com espaço": {release("v1.4.0", goodURL+" x"), fallbackURL, true},
		"tag longa":      {release("v1.4.0-"+strings.Repeat("a", 60), goodURL), "", false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			s := newSrv(t, 200, tc.body)
			got, err := checker(t, s, nil).Check(context.Background(), "1.2.0")
			if !tc.ok {
				if got != nil || err == nil {
					t.Fatalf("got %+v err %v", got, err)
				}
				return
			}
			if err != nil || got == nil || got.URL != tc.wantURL || got.Latest != "1.4.0" {
				t.Fatalf("got %+v err %v", got, err)
			}
		})
	}
}

func TestCheckIgnoresCacheAndCI(t *testing.T) {
	s := newSrv(t, 200, release("v1.4.0", goodURL))
	c := checker(t, s, map[string]string{"CI": "1"})
	for range 2 {
		if got, err := c.Check(context.Background(), "1.2.0"); err != nil || got == nil {
			t.Fatalf("got %+v err %v", got, err)
		}
	}
	if n := s.hits.Load(); n != 2 {
		t.Fatalf("requisições: %d", n)
	}
	if got, err := c.Check(context.Background(), "dev"); err != nil || got == nil || got.Current != "dev" || got.Latest != "1.4.0" {
		t.Fatalf("sem versão para comparar, mostra a última release: %+v %v", got, err)
	}
}

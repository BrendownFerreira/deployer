// Package update avisa que existe uma versão nova do deployer (design §7.8).
// Nunca devolve erro a quem chama Start: qualquer falha vira "sem novidade".
package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/mod/semver"

	"github.com/BrendownFerreira/deployer/internal/paths"
)

const (
	endpoint    = "https://api.github.com/repos/BrendownFerreira/deployer/releases/latest"
	urlPrefix   = "https://github.com/BrendownFerreira/deployer/"
	fallbackURL = urlPrefix + "releases/latest"
	cacheTTL    = 24 * time.Hour
	maxBody     = 1 << 20
	maxTag      = 64
)

type Info struct {
	Current string `json:"current"`
	Latest  string `json:"latest"`
	URL     string `json:"url"`
}

type Checker struct {
	Endpoint  string
	CacheFile string // vazio = sem cache
	Client    *http.Client
	Now       func() time.Time
	Getenv    func(string) string
}

type cache struct {
	Checked time.Time `json:"checked"`
	Latest  string    `json:"latest"`
	URL     string    `json:"url"`
}

func Default() *Checker {
	c := &Checker{Endpoint: endpoint, Client: &http.Client{Timeout: 5 * time.Second}}
	if d, err := paths.CacheDir(); err == nil {
		c.CacheFile = filepath.Join(d, "update.json")
	}
	return c
}

func (c *Checker) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Checker) getenv(k string) string {
	if c.Getenv != nil {
		return c.Getenv(k)
	}
	return os.Getenv(k)
}

// Start roda a consulta em segundo plano. O canal fecha sem valor quando não há novidade, quando
// a consulta foi pulada (dev, CI, DEPLOYER_NO_UPDATE_CHECK=1) e quando falhou.
func (c *Checker) Start(ctx context.Context, current string) <-chan *Info {
	ch := make(chan *Info, 1)
	go func() {
		defer close(ch)
		if !semver.IsValid("v"+current) || c.getenv("CI") != "" || c.getenv("DEPLOYER_NO_UPDATE_CHECK") == "1" {
			return
		}
		latest, url, ok := c.readCache()
		if !ok {
			var err error
			if latest, url, err = c.fetch(ctx, current); err != nil {
				return
			}
			c.writeCache(latest, url)
		}
		if i := compare(current, latest, url); i != nil {
			ch <- i
		}
	}()
	return ch
}

// Check consulta na hora, sem olhar nem gravar o cache e sem as regras de pular. nil, nil = atualizado.
// Um binário sem versão (dev) não se compara: recebe sempre a última release.
func (c *Checker) Check(ctx context.Context, current string) (*Info, error) {
	latest, url, err := c.fetch(ctx, current)
	if err != nil {
		return nil, err
	}
	if !semver.IsValid("v" + current) {
		return &Info{Current: current, Latest: latest, URL: url}, nil
	}
	return compare(current, latest, url), nil
}

func compare(current, latest, url string) *Info {
	if !semver.IsValid("v"+current) || semver.Compare("v"+current, "v"+latest) >= 0 {
		return nil
	}
	return &Info{Current: current, Latest: latest, URL: url}
}

// clean trata a release como não confiável: só tag semver e só link do próprio repositório.
func clean(tag, url string) (latest, safeURL string, ok bool) {
	if len(tag) > maxTag || !semver.IsValid(tag) {
		return "", "", false
	}
	if !strings.HasPrefix(url, urlPrefix) || strings.ContainsFunc(url, func(r rune) bool { return r < 0x21 || r > 0x7e }) {
		url = fallbackURL
	}
	return strings.TrimPrefix(tag, "v"), url, true
}

func (c *Checker) fetch(ctx context.Context, current string) (latest, url string, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Endpoint, nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("User-Agent", "deployer/"+current)
	req.Header.Set("Accept", "application/vnd.github+json")
	cl := c.Client
	if cl == nil {
		cl = http.DefaultClient
	}
	resp, err := cl.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("GitHub respondeu %s", resp.Status)
	}
	var rel struct {
		Tag string `json:"tag_name"`
		URL string `json:"html_url"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(&rel); err != nil {
		return "", "", err
	}
	latest, url, ok := clean(rel.Tag, rel.URL)
	if !ok {
		return "", "", errors.New("release sem tag semver válida")
	}
	return latest, url, nil
}

func (c *Checker) readCache() (latest, url string, ok bool) {
	if c.CacheFile == "" {
		return
	}
	b, err := os.ReadFile(c.CacheFile)
	if err != nil {
		return
	}
	var ca cache
	if json.Unmarshal(b, &ca) != nil {
		return
	}
	if age := c.now().Sub(ca.Checked); age < 0 || age >= cacheTTL {
		return
	}
	return clean("v"+ca.Latest, ca.URL)
}

// writeCache é de melhor esforço: falhar aqui só faz a próxima execução consultar de novo.
func (c *Checker) writeCache(latest, url string) {
	if c.CacheFile == "" {
		return
	}
	b, err := json.Marshal(cache{c.now(), latest, url})
	if err != nil || os.MkdirAll(filepath.Dir(c.CacheFile), 0o700) != nil {
		return
	}
	f, err := os.CreateTemp(filepath.Dir(c.CacheFile), "update-*.tmp")
	if err != nil {
		return
	}
	_, werr := f.Write(b)
	if cerr := f.Close(); werr != nil || cerr != nil || os.Rename(f.Name(), c.CacheFile) != nil {
		os.Remove(f.Name())
	}
}

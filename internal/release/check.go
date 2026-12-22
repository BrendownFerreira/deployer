package release

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/BrendownFerreira/deployer/internal/config"
)

// Smoke pede a URL de cada checagem até responder 200 (sem seguir redirecionamento) e, com
// ReleaseHeader, até o cabeçalho ser o da release nova: a velha também responde 200.
func Smoke(ctx context.Context, opt config.Releases, id string, out io.Writer) error {
	client := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for _, c := range opt.Checks {
		url := strings.ReplaceAll(c.URL, "{release}", id)
		var last string
		ok := false
		for i := 1; i <= opt.Tries && !ok; i++ {
			last, ok = probe(ctx, client, url, c.ReleaseHeader, id)
			fmt.Fprintf(out, "fumaça %d/%d %s: %s\n", i, opt.Tries, url, last)
			if !ok && i < opt.Tries {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(time.Duration(*opt.IntervalSeconds) * time.Second):
				}
			}
		}
		if !ok {
			return fmt.Errorf("a fumaça falhou em %s (%s)", url, last)
		}
	}
	return nil
}

func probe(ctx context.Context, client *http.Client, url, header, id string) (string, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err.Error(), false
	}
	req.Header.Set("Cache-Control", "no-cache")
	resp, err := client.Do(req)
	if err != nil {
		return err.Error(), false
	}
	resp.Body.Close()
	desc := fmt.Sprintf("HTTP %d", resp.StatusCode)
	ok := resp.StatusCode == http.StatusOK
	if header != "" {
		got := resp.Header.Get(header)
		desc += fmt.Sprintf(", %s %q", header, got)
		ok = ok && got == id
	}
	return desc, ok
}

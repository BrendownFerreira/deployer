package cli

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BrendownFerreira/deployer/internal/paths"
)

// Todo alvo local é sensível: .git/hooks dentro da pasta do projeto vira execução de código no próximo commit.
func TestLocalGitHooksNeedsTrust(t *testing.T) {
	f := setup(t, nil)
	write(t, filepath.Join(f.src, "payload", "pre-commit"), "#!/bin/sh\necho x\n")
	if err := os.MkdirAll(filepath.Join(f.src, ".git", "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, f.cfg, `{"source":"payload","permissions":{"rules":{"pre-commit":"755"}},"targets":{"x":{"type":"local","path":".git/hooks"}}}`)
	untrust(t)
	code, _, errs := run(t, false, "push", "x", "--yes", "-c", f.cfg)
	if code != 2 || !strings.Contains(errs, "não confiável") {
		t.Fatalf("código %d: %s", code, errs)
	}
	if _, err := os.Stat(filepath.Join(f.src, ".git", "hooks", "pre-commit")); err == nil {
		t.Fatal("hook gravado sem confiança")
	}
}

// O valor de ${VAR} nunca aparece em mensagem de erro, nem antes do gate.
func TestNoSecretInConfigErrors(t *testing.T) {
	const secret = "hunter2TOPSECRET"
	all := [][]string{{"validate"}, {"validate", "--json"}, {"plan", "x"}, {"plan", "x", "--json"}, {"push", "x", "--dry-run"}, {"trust"}, {"explain", "a.txt", "--target", "x"}}
	cases := map[string]struct {
		body string
		cmds [][]string
	}{
		"overlap": {`{"source":"s${SECRETV}","targets":{"x":{"type":"local","path":"s${SECRETV}/out"}}}`, all},
		// o gate para plan/push antes das regras; validate e explain chegam ao patternErr
		"exclude": {`{"targets":{"x":{"type":"local","path":"../dst","exclude":["${SECRETV}["]}}}`, [][]string{{"validate"}, {"validate", "--json"}, {"explain", "a.txt", "--target", "x"}}},
		// explain com argumento fora de uma origem com ${}
		"explain": {`{"source":"s${SECRETV}","targets":{"x":{"type":"local","path":"../dst"}}}`, [][]string{{"explain", "../zz", "--target", "x"}, {"explain", "@ABS@", "--target", "x"}}},
	}
	for name, c := range cases {
		body := c.body
		for _, args := range c.cmds {
			f := setup(t, nil)
			t.Setenv("SECRETV", secret)
			write(t, f.cfg, body)
			if name == "explain" {
				write(t, filepath.Join(f.src, "s"+secret, "a.txt"), "x")
			}
			args = append([]string{}, args...)
			for i := range args {
				if args[i] == "@ABS@" {
					args[i] = f.dst + "/q"
				}
			}
			code, out, errs := run(t, false, append(args, "-c", f.cfg)...)
			if strings.Count(errs, `alvo "x"`) > 1 {
				t.Errorf("%s %v: prefixo repetido: %s", name, args, errs)
			}
			if code == 0 || strings.Contains(out+errs, secret) {
				t.Errorf("%s %v: código %d\n%s\n%s", name, args, code, out, errs)
			}
		}
	}
}

func TestTrustInvalidConfigAndExtraArg(t *testing.T) {
	f := setup(t, nil)
	write(t, f.cfg, `{"targets":{`)
	untrust(t)
	if code, _, _ := run(t, false, "trust", "-c", f.cfg); code != 2 {
		t.Errorf("config inválido: código %d", code)
	}
	if code, _, _ := run(t, false, "trust", "extra", "-c", f.cfg); code != 2 {
		t.Errorf("argumento extra: código %d", code)
	}
	dir, _ := paths.StateDir()
	if _, err := os.Stat(filepath.Join(dir, "trust.json")); err == nil {
		t.Error("trust.json criado")
	}
}

func TestTrustJSONSingleObjectAbsConfig(t *testing.T) {
	f, _, env := untrustedFx(t)
	t.Chdir(filepath.Dir(f.cfg))
	_, out, _ := runIn(t, false, "", env, "trust", "-c", filepath.Base(f.cfg), "--json")
	dec := json.NewDecoder(strings.NewReader(out))
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		t.Fatal(err)
	}
	if _, err := dec.Token(); err != io.EOF {
		t.Errorf("sobra conteúdo depois do objeto: %v", err)
	}
	if abs, _ := filepath.Abs(f.cfg); m["config"] != abs || !filepath.IsAbs(m["config"].(string)) {
		t.Errorf("config = %v, quero %s", m["config"], abs)
	}
}

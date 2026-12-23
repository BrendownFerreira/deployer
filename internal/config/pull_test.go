package config

import (
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const pullBase = `{"targets":{"p":{"type":"%s","host":"h","user":"u","path":"/srv","pull":%s}}}`

func TestPullParsed(t *testing.T) {
	c := loadJSON(t, fmt.Sprintf(pullBase, "sftp", `{
	  "logs":{"path":"storage/logs","to":"in/logs","latest":2,"exclude":[".gitignore"]},
	  "db":{"path":"backups/db","hooks":{"remote":{"before":["dump"],"after":["rm x"]}}}}`))
	_, got, err := c.PullTarget("p", nil)
	if err != nil || len(got) != 2 {
		t.Fatalf("%v, %v", got, err)
	}
	db, logs := got[0], got[1] // ordem do nome
	if db.Name != "db" || db.To != "backups/db" || db.Run.Remote.Before[0] != "dump" || db.Hooks.Remote.After[0] != "rm x" {
		t.Fatalf("db = %+v", db)
	}
	if logs.Name != "logs" || logs.To != "in/logs" || logs.Latest != 2 || logs.Exclude[0] != ".gitignore" {
		t.Fatalf("logs = %+v", logs)
	}
	if _, got, err = c.PullTarget("p", []string{"logs", "logs"}); err != nil || len(got) != 1 || got[0].Name != "logs" {
		t.Fatalf("pedido repetido: %v, %v", got, err)
	}
	if _, got, err = c.PullTarget("p", []string{"logs", "db"}); err != nil || len(got) != 2 || got[0].Name != "db" || got[1].Name != "logs" {
		t.Fatalf("pedido fora de ordem: %v, %v", got, err)
	}
}

func TestPullRules(t *testing.T) {
	for _, c := range []struct{ typ, pull, want string }{
		{"sftp", `{}`, "pull"},
		{"sftp", `{"":{"path":"x"}}`, "propertyName"},
		{"sftp", `{"a":{}}`, "path"},
		{"sftp", `{"a":{"path":"x","latest":0}}`, "latest"},
		{"sftp", `{"a":{"path":"x","outra":1}}`, "outra"},
		{"ftp", `{"a":{"path":"x","hooks":{"remote":{"before":["c"]}}}}`, "remote"},
		{"sftp", `{"a/b":{"path":"x"}}`, `origem "a/b"`},
		{"sftp", `{"a\\b":{"path":"x"}}`, "origem"},
		{"sftp", `{"a\u0007":{"path":"x"}}`, "origem"},
		{"sftp", `{"-a":{"path":"x"}}`, `origem "-a"`},
		{"sftp", `{"a":{"path":"../x"}}`, "path"},
		{"sftp", `{"a":{"path":"/var/log"}}`, "path"},
		{"sftp", `{"a":{"path":"x","to":"../y"}}`, "to"},
		{"sftp", `{"a":{"path":"${X}"}}`, "só vale em hooks"},
		{"sftp", `{"a":{"path":"x","to":"${X}"}}`, "só vale em hooks"},
		{"sftp", `{"a":{"path":"x","exclude":["$${X}"]}}`, "só vale em hooks"},
	} {
		_, err := loadErr(t, fmt.Sprintf(pullBase, c.typ, c.pull))
		if !errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, quero %q", c.pull, err, c.want)
		}
	}
	loadJSON(t, fmt.Sprintf(pullBase, "ftp", `{"a":{"path":"x","hooks":{"local":{"after":["c"]}}}}`))
}

func TestPullOverlappingDestinations(t *testing.T) {
	for _, second := range []string{"in", "in/logs", "in/logs/sub"} {
		_, err := loadErr(t, fmt.Sprintf(pullBase, "sftp", `{"um":{"path":"x","to":"in/logs"},"dois":{"path":"y","to":"`+second+`"}}`))
		if !errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), "um") || !strings.Contains(err.Error(), "dois") {
			t.Errorf("%s: %v", second, err)
		}
	}
	loadJSON(t, fmt.Sprintf(pullBase, "sftp", `{"um":{"path":"x","to":"in/logs"},"dois":{"path":"y","to":"in/logs2"}}`))
}

func TestPullUnknownSource(t *testing.T) {
	c := loadJSON(t, fmt.Sprintf(pullBase, "sftp", `{"b":{"path":"x"},"a":{"path":"y"}}`))
	if _, _, err := c.PullTarget("p", []string{"zz"}); !errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), `"zz"`) || !strings.Contains(err.Error(), "a, b") {
		t.Fatal(err)
	}
	c = loadJSON(t, `{"targets":{"p":{"type":"sftp","host":"h","user":"u","path":"/srv"}}}`)
	if _, _, err := c.PullTarget("p", nil); !errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), "pull") {
		t.Fatal(err)
	}
	if _, _, err := c.PullTarget("nada", nil); !errors.Is(err, ErrConfig) {
		t.Fatal(err)
	}
}

// No Windows "in." e "in " são a pasta "in", e a checagem de sobreposição, textual, não veria.
func TestPullDestTrailingDot(t *testing.T) {
	for _, pull := range []string{`{"a":{"path":"x","to":"in."}}`, `{"a":{"path":"x","to":"in "}}`,
		`{"a":{"path":"x","to":"d./in"}}`, `{"a":{"path":"x "}}`, `{"a":{"path":"x","to":"..."}}`} {
		_, err := loadErr(t, fmt.Sprintf(pullBase, "sftp", pull))
		if runtime.GOOS != "windows" {
			if err != nil {
				t.Errorf("%s: %v", pull, err)
			}
		} else if !errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), "ponto ou espaço") {
			t.Errorf("%s: err = %v", pull, err)
		}
	}
	loadJSON(t, fmt.Sprintf(pullBase, "sftp", `{"a":{"path":"x.","to":".env/a.b"}}`))
}

// A sobreposição do alvo local não depende das variáveis que só o push usa: o pull gravaria na origem.
func TestPullLocalOverlapWithPushVarMissing(t *testing.T) {
	for _, push := range []string{`"exclude":["${SO_NO_PUSH}"]`, `"hooks":{"local":{"before":["${SO_NO_PUSH}"]}}`, `"files":{"a":"${SO_NO_PUSH}"}`} {
		c, err := loadErr(t, `{"source":"app","targets":{"l":{"type":"local","path":"app/dados",`+push+`,"pull":{"a":{"path":"x"}}}}}`)
		if err != nil {
			t.Fatalf("%s: o erro do push é o da variável, não o do Load: %v", push, err)
		}
		if _, _, err := c.PullTarget("l", nil); !errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), "sobrepõem") {
			t.Errorf("%s: pull: %v", push, err)
		}
		if _, err := c.Target("l"); !errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), "SO_NO_PUSH") {
			t.Errorf("%s: push: %v", push, err)
		}
	}
}

// Cada comando exige só as variáveis que usa.
func TestPullVars(t *testing.T) {
	t.Setenv("PULL_OK", "valor-secreto")
	c := loadJSON(t, `{"targets":{
	  "p":{"type":"sftp","host":"h","user":"u","path":"/srv","exclude":["${SO_NO_PUSH}"],"hooks":{"local":{"before":["${SO_NO_PUSH}"]}},
	    "pull":{"a":{"path":"x","hooks":{"local":{"after":["eco ${PULL_OK}"]}}},"b":{"path":"y","hooks":{"local":{"after":["eco ${PULL_FALTA}"]}}}}},
	  "q":{"type":"sftp","host":"${FALTA_HOST}","user":"u","path":"/srv","pull":{"a":{"path":"x"}}}}}`)
	tg, got, err := c.PullTarget("p", []string{"a"})
	if err != nil {
		t.Fatalf("variável só do push não pode impedir: %v", err)
	}
	if got[0].Run.Local.After[0] != "eco valor-secreto" || got[0].Hooks.Local.After[0] != "eco ${PULL_OK}" || !slices.Equal(got[0].HookSecrets, []string{"valor-secreto"}) {
		t.Fatalf("%+v", got[0])
	}
	if err := tg.ExcludeErr(); !errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), `"p"`) || !strings.Contains(err.Error(), "SO_NO_PUSH") {
		t.Fatalf("ExcludeErr = %v", err)
	}
	if _, _, err := c.PullTarget("p", nil); !errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), "PULL_FALTA") {
		t.Fatalf("todas: %v", err)
	}
	if _, _, err := c.PullTarget("q", nil); !errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), "FALTA_HOST") {
		t.Fatalf("conexão: %v", err)
	}
	if _, err := c.Target("p"); err == nil || !strings.Contains(err.Error(), "SO_NO_PUSH") {
		t.Fatalf("push: %v", err)
	}
	c = loadJSON(t, fmt.Sprintf(pullBase, "sftp", `{"b":{"path":"y","hooks":{"local":{"after":["${PULL_FALTA}"]}}}}`))
	if _, err := c.Target("p"); err != nil {
		t.Fatalf("variável só do pull não pode impedir o push: %v", err)
	}
	c = loadJSON(t, `{"targets":{
	  "f":{"type":"sftp","host":"h","user":"u","path":"/srv","files":{"a":"${PULL_FALTA}"},"pull":{"a":{"path":"x"}}},
	  "n":{"type":"sftp","host":"h","user":"u","path":"/srv","port":"${FALTA_PORTA}","pull":{"a":{"path":"x"}}}}}`)
	if _, _, err := c.PullTarget("f", nil); err != nil {
		t.Fatalf("variável só de files não pode impedir o pull: %v", err)
	}
	if _, _, err := c.PullTarget("n", nil); !errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), "FALTA_PORTA") {
		t.Fatalf("port: %v", err)
	}
}

// Campo de conexão vazio depois de ${...} é do alvo: impede o pull como impede o push.
func TestPullEmptyConnection(t *testing.T) {
	t.Setenv("PULL_VAZIO", "")
	c := loadJSON(t, `{"targets":{"p":{"type":"sftp","host":"${PULL_VAZIO}","user":"u","path":"/srv","pull":{"a":{"path":"x"}}}}}`)
	if _, _, err := c.PullTarget("p", nil); !errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), "host vazio") {
		t.Fatal(err)
	}
	c = loadJSON(t, `{"targets":{"p":{"type":"sftp","host":"h","port":"${PULL_VAZIO}","user":"u","path":"/srv","pull":{"a":{"path":"x"}}}}}`)
	if _, _, err := c.PullTarget("p", nil); !errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), "port") {
		t.Fatal(err)
	}
}

// O schema aceita 1.0 e 1e0 onde pede inteiro, como no port.
func TestWholeNumbersLikePort(t *testing.T) {
	load := func(fields string) (*Config, error) {
		return Load(write(t, `{"targets":{"a":{"type":"sftp","host":"h","user":"u","path":"/srv",`+fields+`}}}`))
	}
	c, err := load(`"keep":5.0,"concurrency":2e0,"pull":{"x":{"path":"p","latest":1.0}}`)
	if err != nil {
		t.Fatal(err)
	}
	if tg := c.Targets["a"]; tg.Keep != 5 || tg.Concurrency != 2 || tg.Pull["x"].Latest != 1 {
		t.Errorf("%d %d %d", tg.Keep, tg.Concurrency, tg.Pull["x"].Latest)
	}
	if c, err = load(`"keep":1e30,"concurrency":1e30`); err != nil || c.Targets["a"].Keep < 1 || c.Targets["a"].Concurrency < 1 {
		t.Errorf("1e30: %v", err)
	}
	if _, err = load(`"pull":{"x":{"path":"p/"}}`); err == nil || !strings.Contains(err.Error(), `sem barra no fim nem segmento "." ou ".."`) {
		t.Errorf("barra no fim: %v", err)
	}
}

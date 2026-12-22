package config

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func write(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "deployer.json")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadDefaults(t *testing.T) {
	c, err := Load("testdata/min.json")
	if err != nil {
		t.Fatal(err)
	}
	tg, err := c.Target("prod")
	if err != nil {
		t.Fatal(err)
	}
	if tg.Port != 22 || tg.Keep != 5 || tg.Concurrency != 8 || tg.Name != "prod" {
		t.Fatalf("padrões errados: %+v", tg)
	}
	abs, _ := filepath.Abs("testdata")
	if c.Source != abs || c.Dir != abs {
		t.Fatalf("Source=%q Dir=%q, quer %q", c.Source, c.Dir, abs)
	}
}

func TestLoadFTPDefaults(t *testing.T) {
	c, err := Load("testdata/ftp.json")
	if err != nil {
		t.Fatal(err)
	}
	tg := c.Targets["f"]
	if tg.Port != 21 || tg.Concurrency != 4 || tg.TLS != "explicit" {
		t.Fatalf("padrões errados: %+v", tg)
	}
}

func TestUnknownField(t *testing.T) {
	_, err := Load(write(t, `{"targets":{"a":{"type":"local","path":"/x","hots":"y"}}}`))
	if !errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), "hots") {
		t.Fatalf("err = %v", err)
	}
}

func TestRulesOrder(t *testing.T) {
	c, err := Load(write(t, `{"permissions":{"preset":"laravel","rules":{"b/**":"g+w","a":"+x","c":{"dir":"2775"}}},
"targets":{"a":{"type":"local","path":"/x"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	r := c.Permissions.Rules
	if len(r) != 3 || r[0].Pattern != "b/**" || r[1].Pattern != "a" || r[2].Value.Dir != "2775" || r[0].Value.Both != "g+w" {
		t.Fatalf("rules = %+v", r)
	}
}

func TestBadMode(t *testing.T) {
	_, err := Load(write(t, `{"permissions":{"rules":{"x":"0999"}},"targets":{"a":{"type":"local","path":"/x"}}}`))
	if !errors.Is(err, ErrConfig) {
		t.Fatalf("err = %v", err)
	}
}

func TestRequiredHostForSFTP(t *testing.T) {
	_, err := Load(write(t, `{"targets":{"a":{"type":"sftp","path":"/x"}}}`))
	if !errors.Is(err, ErrConfig) {
		t.Fatalf("err = %v", err)
	}
}

func TestTargetMissing(t *testing.T) {
	c, err := Load("testdata/min.json")
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Target("nope")
	if !errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), "prod") {
		t.Fatalf("err = %v", err)
	}
}

func TestExcludesAndSource(t *testing.T) {
	c, err := Load(write(t, `{"source":"src","exclude":["a"],"targets":{"a":{"type":"local","path":"/x","exclude":["b"]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(c.Excludes(c.Targets["a"]), ","); got != "a,b" {
		t.Fatalf("excludes = %s", got)
	}
	if c.Source != filepath.Join(c.Dir, "src") {
		t.Fatalf("source = %s", c.Source)
	}
}

func TestMissingFile(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "x.json")); !errors.Is(err, ErrConfig) {
		t.Fatalf("err = %v", err)
	}
}

func TestFTPImplicitDefaultPort(t *testing.T) {
	for tls, want := range map[string]int{"implicit": 990, "explicit": 21, "none": 21, "": 21} {
		tls, want := tls, want
		t.Run("tls="+tls, func(t *testing.T) {
			body := `{"targets":{"f":{"type":"ftp","host":"h","user":"u","path":"/p","tls":"` + tls + `"}}}`
			if tls == "" {
				body = `{"targets":{"f":{"type":"ftp","host":"h","user":"u","path":"/p"}}}`
			}
			c, err := Load(write(t, body))
			if err != nil {
				t.Fatal(err)
			}
			if got := c.Targets["f"].Port; got != want {
				t.Fatalf("Port = %d, quer %d", got, want)
			}
		})
	}
	c, err := Load(write(t, `{"targets":{"f":{"type":"ftp","host":"h","user":"u","path":"/p","tls":"implicit","port":2121}}}`))
	if err != nil || c.Targets["f"].Port != 2121 {
		t.Fatalf("porta explícita deve valer: %v %+v", err, c)
	}
}

func TestLocalPathsResolvedAgainstConfigDir(t *testing.T) {
	c, err := Load(write(t, `{"targets":{
	  "l":{"type":"local","path":"../dst","state_dir":"st"},
	  "abs":{"type":"local","path":"/x/y"},
	  "s":{"type":"sftp","host":"h","user":"u","path":"rel/app","state_dir":"rel/state"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	l := c.Targets["l"]
	if l.Path != filepath.Join(c.Dir, "..", "dst") || l.StateDir != filepath.Join(c.Dir, "st") {
		t.Fatalf("local relativo: Path=%q StateDir=%q", l.Path, l.StateDir)
	}
	want := "/x/y"
	if runtime.GOOS == "windows" { // sem unidade, "/x/y" ganha a do diretório atual
		want, _ = filepath.Abs(want)
	}
	if got := c.Targets["abs"].Path; got != want || !filepath.IsAbs(got) {
		t.Fatalf("caminho com raiz: %q, quer %q", got, want)
	}
	if s := c.Targets["s"]; s.Path != "rel/app" || s.StateDir != "rel/state" {
		t.Fatalf("sftp deve ficar relativo ao login: %+v", s)
	}
}

func TestExamplesValidate(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", "docs", "examples", "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) < 3 {
		t.Fatalf("esperava ao menos 3 exemplos em docs/examples, achei %d", len(files))
	}
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			if _, err := Load(f); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// I6: um alvo local que se sobrepõe à origem cresce um nível por push (dentro dela) ou, com
// --mirror, apaga o projeto (contendo-a). Irmãos com prefixo comum ("app", "app2") valem.
func TestLocalTargetOverlappingSource(t *testing.T) {
	cases := map[string]bool{"app/public": false, ".": false, "app": false, "app/": false, "app2": true, "../outro": true}
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		cases["APP"] = false
	}
	for path, ok := range cases {
		t.Run(path, func(t *testing.T) {
			_, err := Load(write(t, `{"source":"app","targets":{"l":{"type":"local","path":"`+path+`"}}}`))
			if ok && err != nil {
				t.Fatalf("deveria aceitar: %v", err)
			}
			if !ok && (!errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), "origem")) {
				t.Fatalf("deveria recusar com ErrConfig: %v", err)
			}
		})
	}
}

func loadJSON(t *testing.T, s string) *Config {
	t.Helper()
	c, err := Load(write(t, s))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func loadErr(t *testing.T, s string) (*Config, error) {
	t.Helper()
	return Load(write(t, s))
}

func TestHooksAndFilesParsed(t *testing.T) {
	c := loadJSON(t, `{"targets":{"p":{"type":"sftp","host":"h","user":"u","path":"/x",
	  "files":{".env":"secrets/p.env"},
	  "hooks":{"local":{"before":["npm run build"]},"remote":{"after":["rc-service a restart"]}}}}}`)
	tg := c.Targets["p"]
	if tg.Files[".env"] != "secrets/p.env" || tg.Hooks.Local.Before[0] != "npm run build" || tg.Hooks.Remote.After[0] != "rc-service a restart" {
		t.Fatalf("%+v", tg)
	}
}

func TestRemoteHooksOnlyOnSFTP(t *testing.T) {
	for _, typ := range []string{"ftp", "local"} {
		_, err := loadErr(t, `{"targets":{"p":{"type":"`+typ+`","host":"h","user":"u","path":"x","hooks":{"remote":{"after":["x"]}}}}}`)
		if !errors.Is(err, ErrConfig) {
			t.Fatalf("%s: err = %v", typ, err)
		}
	}
	// local hooks valem em qualquer tipo
	loadJSON(t, `{"targets":{"p":{"type":"ftp","host":"h","user":"u","path":"x","hooks":{"local":{"before":["x"]}}}}}`)
}

func TestFilesDestinationRules(t *testing.T) {
	for _, dst := range []string{"/etc/x", "../x", "a/../b", "a/", "", `C:\x`, `a\b`, "a//b", "./.env", "a/./b", "."} {
		// sftp: um alvo local com path "d" falharia pela sobreposição com a origem e esconderia o teste
		_, err := loadErr(t, `{"targets":{"p":{"type":"sftp","host":"h","user":"u","path":"/srv","files":{`+strconv.Quote(dst)+`:"s"}}}}`)
		if !errors.Is(err, ErrConfig) {
			t.Fatalf("%q aceito", dst)
		}
	}
	loadJSON(t, `{"targets":{"p":{"type":"sftp","host":"h","user":"u","path":"/srv","files":{"a/.env":"s"}}}}`)
}

func TestEmptyHookCommandRejected(t *testing.T) {
	_, err := loadErr(t, `{"targets":{"p":{"type":"local","path":"d","hooks":{"local":{"before":[""]}}}}}`)
	if !errors.Is(err, ErrConfig) {
		t.Fatal(err)
	}
}

func TestEmptyAfterExpansionIsError(t *testing.T) {
	t.Setenv("DEP_VAZIA", "")
	c := loadJSON(t, `{"targets":{"p":{"type":"local","path":"${DEP_VAZIA}"}}}`)
	_, err := c.Target("p")
	if !errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), "path vazio depois de ${...}") {
		t.Fatalf("err = %v", err)
	}
}

func TestLoadRejectsDuplicateKeys(t *testing.T) {
	for want, body := range map[string]string{
		"chave duplicada: targets":         `{"targets":{"a":{"type":"local","path":"/x"}},"targets":{"b":{"type":"local","path":"/y"}}}`,
		"chave duplicada: targets.a.files": `{"targets":{"a":{"type":"local","path":"/x","files":{".env":"e"},"files":{}}}}`,
	} {
		_, err := Load(write(t, body))
		if !errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
}

// 22e2 é um inteiro válido no JSON: a porta usada é 2200, não a padrão.
func TestPortExponent(t *testing.T) {
	p := filepath.Join(t.TempDir(), "deployer.json")
	if err := os.WriteFile(p, []byte(`{"targets":{"r":{"type":"sftp","host":"h","user":"u","path":"/p","key":"k","port":22e2}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(p)
	if err != nil || cfg.Targets["r"].Port != 2200 {
		t.Fatalf("%v, %+v", err, cfg)
	}
}

package config

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestExpandForms(t *testing.T) {
	env := map[string]string{"X": "v", "E": ""}
	look := func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	for in, want := range map[string]string{
		"a${X}b":     "avb",
		"$X":         "$X",
		"echo $HOME": "echo $HOME",
		"$${X}":      "${X}",
		"$$":         "$",
		"${E}":       "",
		"a$":         "a$",
	} {
		got, _, err := expand(in, look)
		if err != nil || got != want {
			t.Errorf("%q -> %q, %v; quer %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"${", "${1X}", "${X-Y}", "${}"} {
		if _, _, err := expand(bad, look); err == nil {
			t.Errorf("%q aceito", bad)
		}
	}
	if _, _, err := expand("${NOPE}", look); err == nil || !strings.Contains(err.Error(), "NOPE") {
		t.Errorf("não definida: %v", err)
	}
	if _, used, _ := expand("p${X}${X}", look); !slices.Equal(used, []string{"v", "v"}) {
		t.Errorf("used = %v", used)
	}
}

func TestExpandOnlySelectedTarget(t *testing.T) {
	t.Setenv("DEP_HOST", "h1")
	c := loadJSON(t, `{"targets":{
	  "a":{"type":"sftp","host":"${DEP_HOST}","user":"u","path":"/x"},
	  "b":{"type":"sftp","host":"${DEP_MISSING}","user":"u","path":"/x"}}}`)
	if a, err := c.Target("a"); err != nil || a.Host != "h1" {
		t.Fatalf("a: %v %v", a, err)
	}
	if _, err := c.Target("b"); !errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), "DEP_MISSING") {
		t.Fatalf("b: %v", err)
	}
	if errs := c.TargetErrors(); len(errs) != 1 || errs["b"] == nil {
		t.Fatalf("TargetErrors = %v", errs)
	}
}

func TestExpandFieldsAndLiterals(t *testing.T) {
	t.Setenv("DEP_P", "/srv/app")
	t.Setenv("DEP_PW", "s3cr3t")
	c := loadJSON(t, `{"targets":{"p":{"type":"sftp","host":"h","user":"u","path":"${DEP_P}",
	  "files":{"${DEP_P}":"s/${DEP_P}.env"},
	  "hooks":{"remote":{"before":["mysqldump -p${DEP_PW}"]}}}}}`)
	tg, _ := c.Target("p")
	if tg.Path != "/srv/app" || tg.Files["${DEP_P}"] != "s//srv/app.env" {
		t.Fatalf("path/files: %+v", tg)
	}
	if tg.Hooks.Remote.Before[0] != "mysqldump -p${DEP_PW}" || tg.Run.Remote.Before[0] != "mysqldump -ps3cr3t" {
		t.Fatalf("hooks: %+v / %+v", tg.Hooks, tg.Run)
	}
	if !slices.Contains(tg.HookSecrets, "s3cr3t") || slices.Contains(tg.HookSecrets, "/srv/app") {
		t.Fatalf("HookSecrets = %v", tg.HookSecrets)
	}
}

func TestUndefinedInSourceFailsLoad(t *testing.T) {
	_, err := loadErr(t, `{"source":"${DEP_NO_SRC}","targets":{"p":{"type":"local","path":"d"}}}`)
	if !errors.Is(err, ErrConfig) {
		t.Fatal(err)
	}
}

func TestExpandSyntaxErrorHidesValue(t *testing.T) {
	_, err := loadErr(t, `{"targets":{"p":{"type":"local","path":"d","files":{".env":"/MARCADOR-SECRETO/${1X}.env"}}}}`)
	if !errors.Is(err, ErrConfig) || strings.Contains(err.Error(), "MARCADOR-SECRETO") || !strings.Contains(err.Error(), `files[".env"]`) {
		t.Fatalf("err = %v", err)
	}
}

func TestVarNames(t *testing.T) {
	got, err := VarNames("${A}-$${B}-${C_1}")
	if err != nil || !slices.Equal(got, []string{"A", "C_1"}) {
		t.Fatalf("got %v, %v", got, err)
	}
	if _, err := VarNames("${1X}"); err == nil {
		t.Fatal("sintaxe inválida aceita")
	}
}

func TestPortVar(t *testing.T) {
	t.Setenv("DEP_PORT", "2222")
	t.Setenv("DEP_PORT_BAD", "MARCADOR-PORTA")
	t.Setenv("DEP_PORT_BIG", "70000")
	c := loadJSON(t, `{"targets":{
	  "ok":{"type":"sftp","host":"h","user":"u","path":"/x","port":"${DEP_PORT}"},
	  "num":{"type":"sftp","host":"h","user":"u","path":"/x","port":2200},
	  "def":{"type":"sftp","host":"h","user":"u","path":"/x"},
	  "bad":{"type":"sftp","host":"h","user":"u","path":"/x","port":"${DEP_PORT_BAD}"},
	  "big":{"type":"sftp","host":"h","user":"u","path":"/x","port":"${DEP_PORT_BIG}"},
	  "undef":{"type":"sftp","host":"h","user":"u","path":"/x","port":"${DEP_PORT_NONE}"}}}`)
	for name, want := range map[string]int{"ok": 2222, "num": 2200, "def": 22} {
		if tg, err := c.Target(name); err != nil || tg.Port != want {
			t.Errorf("%s: port %v, %v; quero %d", name, tg, err, want)
		}
	}
	for _, name := range []string{"bad", "big"} {
		_, err := c.Target(name)
		if !errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), "port") || strings.Contains(err.Error(), "MARCADOR-PORTA") || strings.Contains(err.Error(), "70000") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if _, err := c.Target("undef"); !errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), "DEP_PORT_NONE") {
		t.Errorf("undef: err = %v", err)
	}
}

func TestPortStringNeedsVar(t *testing.T) {
	for _, port := range []string{`"22"`, `""`, `0`} {
		if _, err := loadErr(t, `{"targets":{"p":{"type":"sftp","host":"h","user":"u","path":"/x","port":`+port+`}}}`); !errors.Is(err, ErrConfig) {
			t.Errorf("port %s: err = %v", port, err)
		}
	}
}

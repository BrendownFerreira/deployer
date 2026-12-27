package trust

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/BrendownFerreira/deployer/internal/config"
)

// load grava body em <tmp>/<sub>/deployer.json (com o arquivo "e" ao lado) e carrega.
func load(t *testing.T, sub, body string) (*config.Config, []byte) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), sub)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "e"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "deployer.json")
	data := []byte(body)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	return cfg, data
}

func TestAssessSensitive(t *testing.T) {
	t.Setenv("DEP_T_PATH", t.TempDir())
	t.Setenv("DEP_T_PORT", "2222")
	p := filepath.ToSlash(t.TempDir()) // fora da pasta do config
	tgt := func(extra string) string {
		return fmt.Sprintf(`{"source":"src","targets":{"r":{"type":"sftp","host":"h","user":"u","path":"/p","key":"k"%s}}}`, extra)
	}
	for name, c := range map[string]struct {
		sub, body string
		sens, out bool
	}{
		"nada":     {"", tgt(""), false, false},
		"hooks":    {"", tgt(`,"hooks":{"local":{"before":["echo x"]}}`), true, false},
		"files":    {"", tgt(`,"files":{".env":"e"}`), true, false},
		"var":      {"", `{"source":"src","targets":{"local":{"type":"local","path":"${DEP_T_PATH}"}}}`, true, false},
		"source":   {"sub", `{"source":"..","targets":{"local":{"type":"local","path":"` + p + `"}}}`, true, true},
		"password": {"", `{"targets":{"r":{"type":"sftp","host":"h","user":"u","path":"/p","key":"k","password_env":"DEP_T_PW"}}}`, true, false},
		"passphr":  {"", `{"targets":{"r":{"type":"sftp","host":"h","user":"u","path":"/p","key":"k","passphrase_env":"DEP_T_PW"}}}`, false, false},
		"pwtexto":  {"", tgt(`,"password":"x","passphrase":"y"`), false, false},
		"pwfile":   {"", tgt(`,"password_file":"f"`), true, false},
		"ppfile":   {"", tgt(`,"passphrase_file":"f"`), true, false},
		"localout": {"sub", `{"source":"src","targets":{"local":{"type":"local","path":"` + p + `"}}}`, true, false},
		"escapado": {"", tgt(`,"exclude":["$${X}"]`), false, false},
		"port":     {"", tgt(`,"port":"${DEP_T_PORT}"`), true, false},
	} {
		cfg, data := load(t, c.sub, c.body)
		s, err := Assess(cfg, data)
		if err != nil || s.Sensitive != c.sens || (s.SourceOutside != "") != c.out {
			t.Errorf("%s: %+v, %v", name, s, err)
		}
	}
}

func TestAssessShowsRaw(t *testing.T) {
	t.Setenv("DEP_T_HOST", "segredo-xyz")
	cfg, data := load(t, "", `{"targets":{"r":{"type":"sftp","host":"${DEP_T_HOST}","user":"u","path":"/p","key":"k","files":{".env":"../s/prod.env"}}}}`)
	s, err := Assess(cfg, data)
	if err != nil || len(s.Targets) != 1 {
		t.Fatalf("%+v, %v", s, err)
	}
	g := s.Targets[0]
	if len(g.Vars) != 1 || g.Vars[0] != (Var{"host", "DEP_T_HOST"}) || g.Files[".env"] != "../s/prod.env" {
		t.Errorf("%+v", g)
	}
	if strings.Contains(fmt.Sprintf("%+v", s), "segredo-xyz") {
		t.Error("valor vazou")
	}
	// source e path de alvo local com variável: texto cru, nunca o valor
	t.Setenv("DEP_T_SEC", "marcador-qrs")
	out := filepath.ToSlash(t.TempDir())
	cfg, data = load(t, "sub", `{"source":"`+out+`/${DEP_T_SEC}","targets":{"l":{"type":"local","path":"`+out+`/o-${DEP_T_SEC}"}}}`)
	s, err = Assess(cfg, data)
	if err != nil || !s.Sensitive || !strings.Contains(s.SourceOutside, "${DEP_T_SEC}") ||
		!strings.Contains(s.Targets[0].LocalPath, "${DEP_T_SEC}") || strings.Contains(fmt.Sprintf("%+v", s), "marcador-qrs") {
		t.Errorf("%+v, %v", s, err)
	}
}

func TestAssessLocalPath(t *testing.T) {
	cfg, data := load(t, "", `{"source":"src","targets":{"l":{"type":"local","path":"dentro/d"}}}`)
	if s, _ := Assess(cfg, data); !s.Sensitive || !strings.HasSuffix(s.Targets[0].LocalPath, "dentro/d") && !strings.HasSuffix(s.Targets[0].LocalPath, `dentro\d`) {
		t.Errorf("dentro: %+v", s)
	}
	cfg, data = load(t, "sub", `{"source":"src","targets":{"l":{"type":"local","path":"../fora"}}}`)
	s, _ := Assess(cfg, data)
	if !s.Sensitive || s.Targets[0].LocalPath == "" {
		t.Errorf("fora: %+v", s)
	}
}

func TestAssessSourceSymlink(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(outside, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "lnk")); err != nil {
		t.Skip("symlink não permitido:", err)
	}
	p := filepath.Join(dir, "deployer.json")
	data := []byte(`{"source":"lnk/sub","targets":{"l":{"type":"local","path":"d"}}}`)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if s, _ := Assess(cfg, data); s.SourceOutside == "" {
		t.Errorf("symlink passou: %+v", s)
	}
}

// Uma pasta de build que ainda não existe não está fora do projeto; um link para fora, ou quebrado, segue sensível.
func TestAssessMissingSource(t *testing.T) {
	for src, out := range map[string]bool{"dist": false, "build/web": false, "../dist": true, "lnk/novo": true, "quebrado": true, "quebrado/x": true} {
		dir := t.TempDir()
		if strings.HasPrefix(src, "lnk") || strings.HasPrefix(src, "quebrado") {
			fora := t.TempDir()
			if os.Symlink(fora, filepath.Join(dir, "lnk")) != nil || os.Symlink(filepath.Join(fora, "nada"), filepath.Join(dir, "quebrado")) != nil {
				continue // sem permissão para criar link; o CI do Linux cobre
			}
		}
		p := filepath.Join(dir, "deployer.json")
		data := []byte(`{"source":"` + src + `","targets":{"r":{"type":"sftp","host":"h","user":"u","path":"/p"}}}`)
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
		cfg, err := config.Load(p)
		if err != nil {
			t.Fatal(err)
		}
		if s, err := Assess(cfg, data); err != nil || (s.SourceOutside != "") != out || s.Sensitive != out {
			t.Errorf("%s: %+v, %v", src, s, err)
		}
	}
}

func TestAssessDuplicateKeysRejectedByLoad(t *testing.T) {
	p := filepath.Join(t.TempDir(), "deployer.json")
	body := `{"targets":{"a":{"type":"local","path":"/x"}},"targets":{"b":{"type":"local","path":"/y"}}}`
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Load(p); err == nil {
		t.Fatal("chave duplicada aceita")
	}
}

func TestHashIgnoresCRLF(t *testing.T) {
	if Hash([]byte("a\r\nb")) != Hash([]byte("a\nb")) || Hash([]byte("a\nb")) == Hash([]byte("a\nc")) {
		t.Fatal("hash errado")
	}
}

func TestStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	if Trusted(dir, "/x/deployer.json", "h1") {
		t.Fatal("confiável antes de gravar")
	}
	if err := Record(dir, "/x/deployer.json", "h1"); err != nil {
		t.Fatal(err)
	}
	if !Trusted(dir, "/x/deployer.json", "h1") || Trusted(dir, "/x/deployer.json", "h2") {
		t.Fatal("Trusted errado")
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(filepath.Join(dir, "trust.json")); fi.Mode().Perm() != 0o600 {
			t.Fatalf("modo %v", fi.Mode())
		}
	}
}

func TestStoreCorruptIsEmpty(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "trust.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if Trusted(dir, "/x/d.json", "h") {
		t.Fatal("corrompido confiável")
	}
	if err := Record(dir, "/x/d.json", "h"); err != nil || !Trusted(dir, "/x/d.json", "h") {
		t.Fatal(err)
	}
}

func TestStoreNullAndUnreadable(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "trust.json"), []byte("null"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Record(dir, "/x/d.json", "h"); err != nil || !Trusted(dir, "/x/d.json", "h") {
		t.Fatalf("null: %v", err)
	}
	// trust.json que é uma pasta: existe e não dá para ler
	dir = t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "trust.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := Record(dir, "/x/d.json", "h"); err == nil {
		t.Fatal("Record sobrescreveu arquivo ilegível")
	}
}

func TestStoreKeyCase(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("sistema de arquivos sensível a maiúsculas")
	}
	dir := t.TempDir()
	if err := Record(dir, "/X/Deployer.json", "h"); err != nil || !Trusted(dir, "/x/deployer.JSON", "h") {
		t.Fatal("caixa diferente não casou")
	}
}

func TestAssessPasswordEnvRaw(t *testing.T) {
	t.Setenv("ZPROBE_SECRET", "topsecretvalue")
	cfg, data := load(t, "", `{"targets":{"r":{"type":"sftp","host":"h","user":"u","path":"/p","password_env":"${ZPROBE_SECRET}"}}}`)
	s, err := Assess(cfg, data)
	if err != nil || len(s.Targets) != 1 {
		t.Fatalf("%+v, %v", s, err)
	}
	if strings.Contains(fmt.Sprintf("%+v", s), "topsecretvalue") {
		t.Error("valor vazou")
	}
	if v := s.Targets[0].Vars; len(v) != 1 || v[0] != (Var{"password_env", "ZPROBE_SECRET"}) {
		t.Errorf("vars = %+v", v)
	}
	// sem ${: o nome cru da variável de ambiente
	cfg, data = load(t, "sub", `{"targets":{"r":{"type":"sftp","host":"h","user":"u","path":"/p","password_env":"DEP_T_PW"}}}`)
	s, _ = Assess(cfg, data)
	if v := s.Targets[0].Vars; len(v) != 1 || v[0] != (Var{"password_env", "DEP_T_PW"}) {
		t.Errorf("vars = %+v", v)
	}
}

// O resumo diz para onde o alvo vai, com o texto cru; o destino sozinho não torna o config sensível.
func TestAssessServer(t *testing.T) {
	t.Setenv("DEP_T_PORT", "2222")
	for port, want := range map[string]string{
		``:                        `sftp host "h", usuário "u", path "/p"`,
		`,"port":2200`:            `sftp host "h", porta "2200", usuário "u", path "/p"`,
		`,"port":"${DEP_T_PORT}"`: `sftp host "h", porta "${DEP_T_PORT}", usuário "u", path "/p"`,
	} {
		cfg, data := load(t, "", `{"targets":{"r":{"type":"sftp","host":"h","user":"u","path":"/p","key":"k"`+port+`,"files":{".env":"e"}}}}`)
		s, err := Assess(cfg, data)
		if err != nil || len(s.Targets) != 1 || s.Targets[0].Server != want {
			t.Errorf("%q: %+v, %v", port, s, err)
		}
	}
}

const pullTarget = `{"targets":{"r":{"type":"sftp","host":"h","user":"u","path":"/srv/app","key":"k","pull":{"logs":%s}}}}`

func TestAssessPull(t *testing.T) {
	t.Setenv("X", "segredo")
	cfg, data := load(t, "", fmt.Sprintf(pullTarget, `{"path":"storage/logs","to":"in/logs","hooks":{"local":{"after":["eco ${X}"]}}}`))
	s, err := Assess(cfg, data)
	if err != nil || !s.Sensitive || len(s.Targets) != 1 || len(s.Targets[0].Pull) != 1 {
		t.Fatalf("%+v, %v", s, err)
	}
	p := s.Targets[0].Pull[0]
	if p.Name != "logs" || p.From != "/srv/app/storage/logs" || p.To != filepath.Join(cfg.Dir, "in", "logs") ||
		len(p.Hooks.Local.After) != 1 || p.Hooks.Local.After[0] != "eco ${X}" {
		t.Errorf("%+v", p)
	}
	if !slices.Contains(s.Targets[0].Vars, Var{"pull.logs.hooks.local.after[0]", "X"}) {
		t.Errorf("vars = %+v", s.Targets[0].Vars)
	}
}

func TestAssessPullAloneIsSensitive(t *testing.T) {
	cfg, data := load(t, "", fmt.Sprintf(pullTarget, `{"path":"storage/logs"}`))
	s, err := Assess(cfg, data)
	if err != nil || !s.Sensitive || len(s.Targets) != 1 || s.Targets[0].Name != "r" {
		t.Errorf("%+v, %v", s, err)
	}
}

func TestAssessPullOrder(t *testing.T) {
	cfg, data := load(t, "", `{"targets":{"r":{"type":"sftp","host":"h","user":"u","path":"/srv","key":"k","pull":{"z":{"path":"z"},"a":{"path":"a"}}}}}`)
	s, err := Assess(cfg, data)
	if err != nil || len(s.Targets) != 1 || len(s.Targets[0].Pull) != 2 || s.Targets[0].Pull[0].Name != "a" || s.Targets[0].Pull[1].Name != "z" {
		t.Errorf("%+v, %v", s, err)
	}
}

// From de um alvo local usa um separador só; com ${VAR} no path, ".." não apaga a variável.
func TestAssessPullFrom(t *testing.T) {
	t.Setenv("RAIZ", "/segredo")
	abs := filepath.ToSlash(t.TempDir())
	for _, c := range []struct{ target, want string }{
		{`"type":"sftp","host":"h","user":"u","path":"${RAIZ}/../etc"`, "${RAIZ}/../etc/a"},
		{`"type":"sftp","host":"h","user":"u","path":"${RAIZ}/"`, "${RAIZ}/a"},
		{`"type":"sftp","host":"h","user":"u","path":"/srv/x/../etc"`, "/srv/etc/a"},
		{`"type":"local","path":"` + abs + `"`, filepath.Join(abs, "a")},
		{`"type":"local","path":"${RAIZ}/../etc"`, filepath.FromSlash("${RAIZ}/../etc/a")},
		{`"type":"local","path":"${RAIZ}/"`, filepath.FromSlash("${RAIZ}/a")},
	} {
		cfg, data := load(t, "", `{"source":"src","targets":{"r":{`+c.target+`,"pull":{"l":{"path":"a","to":"in"}}}}}`)
		s, err := Assess(cfg, data)
		if err != nil || len(s.Targets) != 1 || len(s.Targets[0].Pull) != 1 || s.Targets[0].Pull[0].From != c.want {
			t.Errorf("%s: %+v, %v, quero %q", c.target, s, err, c.want)
		}
	}
}

func TestAssessPullRawPath(t *testing.T) {
	t.Setenv("RAIZ", "/segredo")
	cfg, data := load(t, "", `{"targets":{"r":{"type":"sftp","host":"h","user":"u","path":"${RAIZ}/app","key":"k","pull":{"logs":{"path":"storage/logs"}}}}}`)
	s, err := Assess(cfg, data)
	if err != nil || len(s.Targets) != 1 || len(s.Targets[0].Pull) != 1 || s.Targets[0].Pull[0].From != "${RAIZ}/app/storage/logs" {
		t.Fatalf("%+v, %v", s, err)
	}
	if strings.Contains(fmt.Sprintf("%+v", s), "segredo") {
		t.Error("valor vazou")
	}
}

func TestAssessProjects(t *testing.T) {
	tg := `"targets":{"s":{"type":"sftp","host":"h","user":"u","path":"/srv/"}}}`
	for name, c := range map[string]struct {
		body string
		sens int // projetos no resumo
	}{
		"simples":  {`{"projects":{"a":{"targets":["s"]}},` + tg, 0},
		"dentro":   {`{"projects":{"a":{"path":"sub","targets":["s"]}},` + tg, 0},
		"fora":     {`{"projects":{"a":{"path":"..","targets":["s"]},"b":{"targets":["s"]}},` + tg, 1},
		"hooks":    {`{"projects":{"a":{"targets":["s"],"hooks":{"local":{"before":["echo x"]}}}},` + tg, 1},
		"symlinks": {`{"projects":{"a":{"targets":["s"],"symlinks":{"x":"y"}}},` + tg, 1},
		"send_as":  {`{"projects":{"a":{"targets":["s"],"send_as":{"x":"y"}}},` + tg, 1},
		"env_file": {`{"projects":{"a":{"targets":["s"],"env_file":"falta"}},` + tg, 1},
	} {
		cfg, data := load(t, "sub", c.body)
		s, err := Assess(cfg, data)
		if err != nil || len(s.Projects) != c.sens || s.Sensitive != (c.sens > 0) {
			t.Errorf("%s: %+v, %v", name, s, err)
		}
	}
}

// O destino aparece com o "to" e sem expandir a variável.
func TestAssessProjectShowsRaw(t *testing.T) {
	t.Setenv("DEP_T_P", "/segredo-xyz")
	cfg, data := load(t, "", `{"projects":{"a":{"to":"x","targets":["s"]}},"targets":{"s":{"type":"sftp","host":"h","user":"u","path":"${DEP_T_P}/"}}}`)
	s, err := Assess(cfg, data)
	if err != nil || len(s.Projects) != 1 || s.Projects[0].Project != "a" || !strings.Contains(s.Projects[0].Targets[0].Server, `path "${DEP_T_P}/x"`) {
		t.Fatalf("%+v, %v", s, err)
	}
}

// Mudar o env_file de qualquer projeto muda o que o config faz: o hash muda.
func TestProjectsHash(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "deployer.json")
	put := func(n, s string) {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	body := `{"env_file":"r","projects":{"a":{"env_file":"e1","targets":["s"]},"b":{"env_file":"e2","targets":["s"]}},"targets":{"s":{"type":"sftp","host":"h","user":"u","path":"/p"}}}`
	put("deployer.json", body)
	hash := func() string {
		cfg, err := config.Load(p)
		if err != nil {
			t.Fatal(err)
		}
		return ConfigHash(cfg, []byte(body))
	}
	seen := map[string]string{hash(): "nada"}
	for _, n := range []string{"r", "e1", "e2"} {
		put(n, "A=1\n")
		h := hash()
		if was, dup := seen[h]; dup {
			t.Errorf("%s: mesmo hash de %s", n, was)
		}
		seen[h] = n
	}
}

// O dono aparece no resumo, na ordem em que as regras valem, e torna o config sensível.
func TestAssessOwner(t *testing.T) {
	cfg, data := load(t, "", `{"permissions":{"owner":{"*":"root"}},"projects":{"a":{"targets":["s"],"permissions":{"owner":{"up/":":www-data"}}}},"targets":{"s":{"type":"sftp","host":"h","user":"u","path":"/p"}}}`)
	s, err := Assess(cfg, data)
	if err != nil || !s.Sensitive || len(s.Projects) != 1 || len(s.Projects[0].Targets) != 1 {
		t.Fatalf("%+v, %v", s, err)
	}
	if got, want := s.Projects[0].Targets[0].Owner, []config.OwnerRule{{Pattern: "*", Owner: "root"}, {Pattern: "up/", Owner: ":www-data"}}; !slices.Equal(got, want) {
		t.Errorf("%v", got)
	}
}

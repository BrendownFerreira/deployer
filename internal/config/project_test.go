package config

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// proj grava files (o deployer.json entre eles) em dir/cfg e carrega.
func proj(t *testing.T, body string, files map[string]string) (string, *Config, error) {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "cfg")
	all := map[string]string{"cfg/deployer.json": body}
	for k, v := range files {
		all[k] = v
	}
	for k, v := range all {
		p := filepath.Join(root, filepath.FromSlash(k))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(v), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c, err := Load(filepath.Join(dir, "deployer.json"))
	return root, c, err
}

const vps = `"targets":{"vps":{"type":"sftp","host":"h","user":"u","path":"/srv/"},"copia":{"type":"local","path":"../dst"},"f":{"type":"ftp","host":"h","user":"u","path":"/"}}`

func names(c *Config) (out []string) {
	for _, j := range c.Jobs() {
		out = append(out, j.Config.Project+">"+j.Target.Name)
	}
	return out
}

// O exemplo do plano é a base do formato: tem de carregar inteiro.
func TestPlanModelLoads(t *testing.T) {
	b, err := os.ReadFile("../../docs/planos/2026-12-27-projetos-e-skill.md")
	if err != nil {
		t.Skip("o plano sai no fim do trabalho")
	}
	m := regexp.MustCompile("(?s)```json\r?\n(.*?)```").FindSubmatch(b)
	_, c, err := proj(t, string(m[1]), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"api>vps", "site>hospedagem", "site-teste>hospedagem", "docs>ftp-docs"}
	if got := names(c); !slices.Equal(got, want) {
		t.Fatalf("%v", got)
	}
}

// A ordem é a do arquivo, e cada alvo da lista vira um envio.
func TestProjectsOrder(t *testing.T) {
	_, c, err := proj(t, `{"projects":{"z":{"targets":["vps","copia"],"path":"../z"},"a":{"targets":["vps"]}},`+vps+`}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := names(c); !slices.Equal(got, []string{"z>vps", "z>copia", "a>vps"}) || !slices.Equal(c.Projects, []string{"z", "a"}) {
		t.Fatalf("%v %v", got, c.Projects)
	}
}

// Caminhos locais partem da pasta do projeto; os do alvo, da pasta do deployer.json.
func TestProjectPaths(t *testing.T) {
	root, c, err := proj(t, `{"exclude":["raiz"],"projects":{"p":{"path":"../api","source":"dist","to":"sub/x","targets":["vps","copia"],"exclude":["meu"],
		"send_as":{".env.prod":".env","b":{"to":"c/d","if_exists":"keep"}},"pull":{"l":{"path":"logs"}}}},
		"targets":{"vps":{"type":"sftp","host":"h","user":"u","path":"/srv/","key_file":"k"},"copia":{"type":"local","path":"../dst"}}}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	vps, copia := c.Jobs()[0], c.Jobs()[1]
	api := filepath.Join(root, "api")
	if vps.Config.Dir != api || vps.Config.Source != filepath.Join(api, "dist") || vps.Config.Base != filepath.Join(root, "cfg") {
		t.Errorf("%+v", vps.Config)
	}
	if vps.Target.Path != "/srv/sub/x" || copia.Target.Path != filepath.Join(root, "dst", "sub", "x") || vps.Target.Key != filepath.Join(root, "cfg", "k") {
		t.Errorf("%q %q %q", vps.Target.Path, copia.Target.Path, vps.Target.Key)
	}
	if !slices.Equal(vps.Config.Excludes(vps.Target), []string{"raiz", "meu"}) {
		t.Errorf("%v", vps.Config.Excludes(vps.Target))
	}
	if f := vps.Target.Files; len(f) != 2 || f[".env"] != ".env.prod" || f["c/d"] != "b" || vps.Target.Pull["l"].To != "logs" {
		t.Errorf("%v", f)
	}
}

// Chave escrita substitui a herdada inteira; só o exclude soma. Vale por mais de um nível.
func TestExtends(t *testing.T) {
	_, c, err := proj(t, `{"projects":{
		"neto":{"extends":"filho","exclude":["3"]},
		"filho":{"extends":"pai","exclude":["2"],"send_as":{"x":"y"},"permissions":{"rules":{"b":"0600","a":"0644"}}},
		"pai":{"targets":["vps"],"to":"p","exclude":["1"],"send_as":{"a":"b"},"permissions":{"preset":"laravel"}}},`+vps+`}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	j := c.Jobs()[0]
	tg := j.Target
	if !slices.Equal(tg.Exclude, []string{"1", "2", "3"}) || len(tg.Files) != 1 || tg.Files["y"] != "x" || tg.Path != "/srv/p" {
		t.Errorf("%v %v %q", tg.Exclude, tg.Files, tg.Path)
	}
	if p := tg.Permissions; p.Preset != "" || len(p.Rules) != 2 || p.Rules[0].Pattern != "b" {
		t.Errorf("%+v", tg.Permissions)
	}
	if pai := c.Jobs()[2].Target; !slices.Equal(pai.Exclude, []string{"1"}) || pai.Files["b"] != "a" {
		t.Errorf("o pai mudou: %+v", pai)
	}
}

// O mesmo alvo vai para servidores diferentes, conforme o env_file de cada projeto. O terminal vence os dois.
func TestProjectEnvFile(t *testing.T) {
	t.Setenv("DEP_T_USER", "terminal")
	_, c, err := proj(t, `{"env_file":"e","projects":{"a":{"path":"../a","env_file":".env","targets":["s"]},"b":{"path":"../b","env_file":".env","targets":["s"]},"c":{"targets":["s"]}},
		"targets":{"s":{"type":"sftp","host":"${DEP_T_H}","user":"${DEP_T_USER}","path":"${DEP_T_P}","password":"${DEP_T_PW}"}}}`,
		map[string]string{"cfg/e": "DEP_T_H=raiz\nDEP_T_P=/p\nDEP_T_USER=x\nDEP_T_PW=r", "a/.env": "DEP_T_H=ha\nDEP_T_PW=a", "b/.env": "DEP_T_H=hb"})
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"ha a", "hb r", "raiz r"} {
		tg, err := c.Jobs()[i].Config.Target("s")
		if err != nil || tg.Host+" "+tg.Password != want || tg.Path != "/p" || tg.User != "terminal" {
			t.Errorf("%d: %+v, %v", i, tg, err)
		}
	}
}

// Variável vazia no path não pode virar a raiz do servidor só porque há um "to".
func TestEmptyPathWithTo(t *testing.T) {
	t.Setenv("DEP_T_P", "")
	_, c, err := proj(t, `{"projects":{"a":{"to":"x","targets":["s"]}},"targets":{"s":{"type":"sftp","host":"h","user":"u","path":"${DEP_T_P}"}}}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	j := c.Jobs()[0]
	if _, err := j.Config.Target("s"); err == nil || !strings.Contains(err.Error(), `projeto "a"`) || j.Target.Path != "" {
		t.Fatalf("%q %v", j.Target.Path, err)
	}
}

// Os arquivos de segredo de um projeto não sobem com outro, nem os de um alvo que ninguém usa.
func TestPrivateSpansProjects(t *testing.T) {
	root, c, err := proj(t, `{"env_file":"e","projects":{"a":{"env_file":"ea","targets":["vps"]},"b":{"path":"../b","env_file":"eb","targets":["vps"]}},
		"targets":{"vps":{"type":"sftp","host":"h","user":"u","path":"/p"},"solto":{"type":"sftp","host":"h","user":"u","path":"/p","password_file":"pw","key_file":"k"}}}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range c.Jobs() {
		got := j.Config.Private()
		for _, f := range []string{"cfg/e", "cfg/ea", "b/eb", "cfg/pw", "cfg/k"} {
			if p := filepath.Join(root, filepath.FromSlash(f)); !slices.Contains(got, p) {
				t.Errorf("%s: falta %s em %v", j.Config.Project, f, got)
			}
		}
	}
}

func TestProjectErrors(t *testing.T) {
	p := func(body string) string { return `{"projects":{"a":{` + body + `}},` + vps + `}` }
	cases := map[string][2]string{
		"sem alvo":            {p(`"path":"."`), "targets"},
		"alvo ausente":        {p(`"targets":["nada"]`), `"nada"`},
		"alvo repetido":       {p(`"targets":["vps","vps"]`), "targets"},
		"pai ausente":         {p(`"targets":["vps"],"extends":"nada"`), `"nada"`},
		"ciclo":               {`{"projects":{"a":{"extends":"b"},"b":{"extends":"a"}},` + vps + `}`, "extends"},
		"si mesmo":            {p(`"targets":["vps"],"extends":"a"`), "extends"},
		"source na raiz":      {`{"source":"x","projects":{"a":{"targets":["vps"]}},` + vps + `}`, "source"},
		"exclude no alvo":     {`{"projects":{"a":{"targets":["v"]}},"targets":{"v":{"type":"sftp","host":"h","user":"u","path":"/p","exclude":["x"]}}}`, "exclude"},
		"hooks no alvo":       {`{"projects":{"a":{"targets":["v"]}},"targets":{"v":{"type":"sftp","host":"h","user":"u","path":"/p","hooks":{}}}}`, "hooks"},
		"to sobe":             {p(`"targets":["vps"],"to":"../x"`), "to"},
		"to absoluto":         {p(`"targets":["vps"],"to":"/x"`), "to"},
		"var no path":         {p(`"targets":["vps"],"path":"${X}"`), "path"},
		"var no to":           {p(`"targets":["vps"],"to":"${X}"`), "to"},
		"mesmo destino":       {p(`"targets":["vps"],"send_as":{"x":"z","y":"z"}`), `"z"`},
		"destino sobe":        {p(`"targets":["vps"],"send_as":{"x":"../z"}`), "send_as"},
		"link sobre arquivo":  {p(`"targets":["vps"],"send_as":{"x":"a/b"},"symlinks":{"a":"z"}`), "a/b"},
		"link sobre pasta":    {p(`"targets":["vps"],"folders":{"a":"0755"},"symlinks":{"a":"z"}`), "symlinks"},
		"link dentro de link": {p(`"targets":["vps"],"symlinks":{"a":"z","a/b":"z"}`), "a/b"},
		"link em arquivo":     {p(`"targets":["vps"],"send_as":{"x":"a"},"symlinks":{"a/b":"z"}`), "a/b"},
		"link nele mesmo":     {p(`"targets":["vps"],"symlinks":{"d/a":"../d/a/public"}`), "ele mesmo"},
		"arquivo e pasta":     {p(`"targets":["vps"],"send_as":{"x":"a"},"folders":{"a/b":"0755"}`), "a/b"},
		"pasta sobe":          {p(`"targets":["vps"],"folders":{"../z":"0755"}`), "folders"},
		"link sobe":           {p(`"targets":["vps"],"symlinks":{"../z":"x"}`), "symlinks"},
		"link em ftp":         {p(`"targets":["f"],"symlinks":{"z":"x"}`), "symlinks"},
		"dono em ftp":         {p(`"targets":["f"],"permissions":{"owner":{"z":":x"}}`), "owner"},
		"remoto em ftp":       {p(`"targets":["f"],"hooks":{"remote":{"after":["x"]}}`), "hooks.remote"},
		"remoto em local":     {p(`"targets":["copia"],"hooks":{"remote":{"after":["x"]}}`), "hooks.remote"},
		"pull em ftp":         {p(`"targets":["f"],"pull":{"l":{"path":"x","hooks":{"remote":{"after":["x"]}}}}`), "hooks.remote"},
		"dono com espaço":     {p(`"targets":["vps"],"permissions":{"owner":{"z":"a b"}}`), "owner"},
		"nome com traço":      {`{"projects":{"-a":{"targets":["vps"]}},` + vps + `}`, "-a"},
		"local em cima":       {`{"projects":{"a":{"targets":["l"]}},"targets":{"l":{"type":"local","path":"."}}}`, `projeto "a"`},
		"dono sem projeto":    {`{"permissions":{"owner":{"z":":x"}},` + vps + `}`, "owner"},
		"dono no alvo":        {`{"targets":{"v":{"type":"sftp","host":"h","user":"u","path":"/p","permissions":{"owner":{"z":":x"}}}}}`, "owner"},
	}
	if runtime.GOOS == "windows" {
		cases["dono em local"] = [2]string{p(`"targets":["copia"],"permissions":{"owner":{"z":":x"}}`), "owner"}
	}
	for name, c := range cases {
		_, _, err := proj(t, c[0], nil)
		if err == nil || !strings.Contains(err.Error(), c[1]) || strings.Count(err.Error(), "config: ") > 1 {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Ler o env_file de um projeto que mora em outra máquina já conectaria a ela, antes da confiança.
func TestProjectEnvFileOnNetwork(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("só o Windows conecta por um caminho")
	}
	_, _, err := proj(t, `{"projects":{"a":{"path":"//host.invalid/share/api","env_file":".env","targets":["vps"]}},`+vps+`}`, nil)
	if err == nil || !strings.Contains(err.Error(), "outra máquina") {
		t.Fatal(err)
	}
}

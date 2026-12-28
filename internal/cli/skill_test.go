package cli

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BrendownFerreira/deployer/internal/apply"
	"github.com/BrendownFerreira/deployer/internal/buildinfo"
	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/plan"
	"github.com/BrendownFerreira/deployer/internal/pull"
	"github.com/BrendownFerreira/deployer/internal/transport"
	"github.com/BrendownFerreira/deployer/internal/update"
	"github.com/BrendownFerreira/deployer/schema"
	"github.com/BrendownFerreira/deployer/skill"
)

func setVersion(t *testing.T, v string) {
	t.Helper()
	prev := buildinfo.Version
	buildinfo.Version = v
	t.Cleanup(func() { buildinfo.Version = prev })
}

func skillEnv(home string) Env {
	return Env{IsTTY: func() bool { return false }, Getenv: os.Getenv, Now: time.Now, Home: home}
}

// installIn instala a skill em <home>/.claude/skills.
func installIn(t *testing.T, home, version string) {
	t.Helper()
	if _, err := skill.Install(userSkills(home), version); err != nil {
		t.Fatal(err)
	}
}

func TestSkillOutdatedHint(t *testing.T) {
	f := setup(t, nil)
	root := t.TempDir()
	installIn(t, root, "0.1.0")
	setVersion(t, "1.0.0")
	code, out, errs := runEnv(skillEnv(root), "plan", "local", "-c", f.cfg)
	if code != 0 || !strings.Contains(errs, "skill do deployer desatualizada (v0.1.0); rode: deployer skill update") {
		t.Fatalf("code=%d stderr=%q", code, errs)
	}
	if strings.Contains(out, "desatualizada") {
		t.Fatalf("o aviso não pode ir para stdout: %q", out)
	}

	code, out, errs = runEnv(skillEnv(root), "plan", "local", "--json", "-c", f.cfg)
	if code != 0 || strings.Contains(errs, "desatualizada") {
		t.Fatalf("--json: code=%d stderr=%q", code, errs)
	}
	if w := jsonOf(t, out)["warnings"].([]any); !slices.ContainsFunc(w, func(x any) bool { return strings.Contains(x.(string), "deployer skill update") }) {
		t.Fatalf("warnings sem o aviso: %v", w)
	}

	if code, _, errs = runEnv(skillEnv(root), "validate", "-c", f.cfg); code != 0 || !strings.Contains(errs, "deployer skill update") {
		t.Fatalf("validate: code=%d stderr=%q", code, errs)
	}
}

func TestSkillOutdatedHintSkipped(t *testing.T) {
	f := setup(t, nil)
	garbage := func(body string) string {
		d := t.TempDir()
		_ = os.MkdirAll(filepath.Join(userSkills(d), "deployer"), 0o755)
		_ = os.WriteFile(filepath.Join(userSkills(d), "deployer", "SKILL.md"), []byte(body), 0o644)
		return d
	}
	old := t.TempDir()
	installIn(t, old, "0.1.0")
	cur := t.TempDir()
	installIn(t, cur, "1.0.0")
	newer := t.TempDir()
	installIn(t, newer, "2.0.0")
	for name, tc := range map[string]struct{ ver, dir string }{
		"dev":                        {"dev", old},
		"sem skill":                  {"1.0.0", t.TempDir()},
		"versão inválida":            {"1.0.0", garbage("---\ndeployer-version: banana\n---\n")},
		"sem versão":                 {"1.0.0", garbage("---\nname: deployer\n---\n")},
		"igual":                      {"1.0.0", cur},
		"mais nova":                  {"1.0.0", newer},
		"Home vazia":                 {"1.0.0", ""},
		"versão do binário inválida": {"1.0.0-", old},
	} {
		t.Run(name, func(t *testing.T) {
			setVersion(t, tc.ver)
			code, _, errs := runEnv(skillEnv(tc.dir), "validate", "-c", f.cfg)
			if code != 0 || strings.Contains(errs, "skill") {
				t.Fatalf("code=%d stderr=%q", code, errs)
			}
		})
	}
}

func TestSkillOutdatedHintKeepsExitCode(t *testing.T) {
	root := t.TempDir()
	installIn(t, root, "0.1.0")
	setVersion(t, "1.0.0")
	code, _, errs := runEnv(skillEnv(root), "validate", "-c", filepath.Join(t.TempDir(), "nao-existe.json"))
	if code == 0 || !strings.Contains(errs, "erro:") {
		t.Fatalf("code=%d stderr=%q", code, errs)
	}
}

func TestSkillInstallCmd(t *testing.T) {
	setVersion(t, "1.0.0")
	root := t.TempDir()
	old := t.TempDir()
	installIn(t, old, "0.1.0")

	// com --dir; a skill padrão está velha, mas o install não avisa
	code, out, errs := runEnv(skillEnv(old), "skill", "install", "--dir", root)
	want := filepath.Join(root, "deployer", "SKILL.md")
	if code != 0 || strings.TrimSpace(out) != want || strings.Contains(errs, "desatualizada") {
		t.Fatalf("code=%d out=%q err=%q", code, out, errs)
	}
	if v, ok := skill.InstalledVersion(root); !ok || v != "1.0.0" {
		t.Fatalf("versão instalada %q %v", v, ok)
	}

	// sem --dir usa ~/.claude/skills
	code, out, _ = runEnv(skillEnv(old), "skill", "install")
	if code != 0 || strings.TrimSpace(out) != filepath.Join(userSkills(old), "deployer", "SKILL.md") {
		t.Fatalf("code=%d out=%q", code, out)
	}
	if v, _ := skill.InstalledVersion(userSkills(old)); v != "1.0.0" {
		t.Fatalf("a skill do usuário não foi atualizada: %q", v)
	}
}

func TestSkillInstallProject(t *testing.T) {
	setVersion(t, "1.0.0")
	cwd := t.TempDir()
	t.Chdir(cwd)
	code, out, errs := runEnv(skillEnv(t.TempDir()), "skill", "install", "--project")
	if code != 0 {
		t.Fatalf("code=%d err=%q", code, errs)
	}
	got, _ := filepath.EvalSymlinks(strings.TrimSpace(out))
	wantDir, _ := filepath.EvalSymlinks(cwd)
	if got != filepath.Join(wantDir, ".claude", "skills", "deployer", "SKILL.md") {
		t.Fatalf("saída %q", out)
	}
}

func TestSkillShow(t *testing.T) {
	setVersion(t, "1.0.0")
	var out, errb bytes.Buffer
	code := MainEnv([]string{"skill", "show"}, strings.NewReader(""), &out, &errb, skillEnv(""))
	if code != 0 || !bytes.Equal(out.Bytes(), skill.Render("1.0.0")) || errb.Len() != 0 {
		t.Fatalf("code=%d err=%q", code, errb.String())
	}
}

func TestSkillUsageErrors(t *testing.T) {
	for _, args := range [][]string{
		{"skill"}, {"skill", "remove"}, {"skill", "show", "extra"},
		{"skill", "install", "--dir", "x", "--project"}, {"skill", "install", "--nope"}, {"skill", "install", "extra"},
	} {
		if code, _, _ := runEnv(skillEnv(t.TempDir()), args...); code != 2 {
			t.Errorf("%v: código %d, esperado 2", args, code)
		}
	}
}

func TestCommandsComeFromFlagSets(t *testing.T) {
	c := Commands()
	for cmd, want := range map[string][]string{
		"plan":          {"-c", "--config", "--json", "-v", "--verbose"},
		"push":          {"-y", "--yes", "--mirror", "--accept-new-host", "--dry-run", "--force-unlock", "--allow-empty", "--force-delete", "--json"},
		"pull":          {"-c", "--json", "-v", "-y", "--yes", "--dry-run", "--all", "--force", "--accept-new-host", "--target"},
		"init":          {"--force", "--config"},
		"explain":       {"--target", "--project"},
		"version":       {"--check"},
		"validate":      {"--json"},
		"trust":         {"-c", "--json"},
		"skill install": {"--dir", "--project", "--global", "--agent", "-y", "--yes", "--no-reference"},
		"skill update":  {},
		"skill show":    {},
	} {
		got, ok := c[cmd]
		if !ok {
			t.Errorf("falta o comando %q", cmd)
			continue
		}
		for _, f := range want {
			if !slices.Contains(got, f) {
				t.Errorf("%s: falta %s (tem %v)", cmd, f, got)
			}
		}
	}
	if slices.Contains(c["plan"], "--mirror") {
		t.Error("plan não tem --mirror")
	}
}

// keyPaths lista os caminhos de chaves ("plan.delete") do JSON de um relatório.
func keyPaths(t *testing.T, v any) map[string]bool {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	var walk func(prefix string, m map[string]any)
	walk = func(prefix string, m map[string]any) {
		for k, v := range m {
			p := prefix + k
			out[p] = true
			if sub, ok := v.(map[string]any); ok {
				walk(p+".", sub)
			}
		}
	}
	walk("", m)
	return out
}

func resolves(paths map[string]bool, name string) bool {
	if paths[name] {
		return true
	}
	for p := range paths {
		if strings.HasSuffix(p, "."+name) {
			return true
		}
	}
	return false
}

// identSpans devolve os trechos entre crases do SKILL.md que são só identificador (ou caminho com pontos).
func identSpans() []string {
	re := regexp.MustCompile("`([a-z_]+(?:\\.[a-z_]+)*)`")
	var out []string
	for _, m := range re.FindAllStringSubmatch(string(skill.Render("1.0.0")), -1) {
		if m[1] != "deployer.json" { // nome de arquivo, não campo
			out = append(out, m[1])
		}
	}
	return out
}

// schemaKeys junta toda chave "properties" do schema do deployer.json.
func schemaKeys(t *testing.T) map[string]bool {
	t.Helper()
	var doc any
	if err := json.Unmarshal(schema.JSON, &doc); err != nil {
		t.Fatal(err)
	}
	keys := map[string]bool{}
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			if props, ok := x["properties"].(map[string]any); ok {
				for k := range props {
					keys[k] = true
				}
			}
			for _, c := range x {
				walk(c)
			}
		case []any:
			for _, c := range x {
				walk(c)
			}
		}
	}
	walk(doc)
	return keys
}

// TestSkillJSONContract: todo campo que a skill apresenta (JSON ou configuração) existe de verdade.
func TestSkillJSONContract(t *testing.T) {
	rep := newReport("plan", "x")
	rep.Plan = toJSONPlan(plan.Plan{}, nil)
	rep.Result = newResult(apply.Result{})
	rep.Update = &update.Info{}
	rep.Error = "e"
	paths := keyPaths(t, rep)
	// o pull tem plan e result próprios, sob o mesmo envelope
	pl := newReport("pull", "x")
	pl.Plan = toJSONPull([]*pull.Source{{Cfg: &config.PullSource{Name: "logs"}, State: pull.StateOK,
		Items: []pull.Item{{Remote: transport.Info{Path: "a.log", Size: 1}, Action: pull.Download}}}})
	pl.Result = &jsonPullResult{}
	pullPaths := keyPaths(t, pl)
	for _, n := range []string{"plan.sources", "plan.download_files", "plan.download_bytes", "result.downloaded", "result.verified"} {
		if !pullPaths[n] {
			t.Errorf("%q não é chave do JSON do pull", n)
		}
	}
	maps.Copy(paths, pullPaths)
	maps.Copy(paths, keyPaths(t, jsonProject{Warnings: []string{}, Error: "e"})) // um item de projects, que keyPaths não percorre
	paths["projects"] = keyPaths(t, &report{Projects: []jsonProject{{}}})["projects"]
	cfgKeys := schemaKeys(t)

	required := []string{"plan", "result", "warnings", "update", "error", "delete", "remove_dir", "drift",
		"untracked_overwritten", "foreign", "result.failed", "plan.hooks", "plan.files", "result.hooks", "current", "latest", "url",
		"plan.sources", "download_files", "download_bytes", "result.downloaded", "result.verified", "result.deleted",
		"upload", "chmod", "first_deploy", "projects", "project", "target", "status"}
	cfgRequired := []string{"concurrency", "env_file", "password_env", "passphrase_env", "password", "password_file", "passphrase", "passphrase_file", "key_file", "exclude", "permissions", "hooks", "files", "source", "key",
		"targets", "type", "path", "host", "user", "port", "tls", "state_dir", "to", "latest", "remote", "before", "after", "preset", "projects", "extends", "send_as", "folders", "symlinks", "owner", "rules", "if_exists"}
	known := map[string]bool{"deployer": true, "push": true, "validate": true, "init": true, "explain": true, "skill": true, "version": true, // nomes de comando/produto, conferidos por TestSkillMentionsRealCommands
		"pull": true, "action": true, "conflict": true, "refused": true, "verify": true, "overwrites": true, "replaces_bytes": true, "created_by_hook": true,
		"sftp": true, "ftp": true, "local": true, "help": true, "known_hosts": true, "same": true, "create": true, "keep": true, "backup": true, "replace": true, "items": true,
		"explicit": true, "implicit": true, "none": true, "preset": true, "laravel": true} // do pull: o comando, e campos e valores de lista, que keyPaths não percorre
	for _, n := range []string{statusPlanned, statusDone, statusFailed, statusNotStarted} {
		known[n] = true
	}
	for _, n := range required {
		known[n] = true
		if !resolves(paths, n) {
			t.Errorf("%q não é chave do JSON do relatório", n)
		}
	}
	for _, n := range cfgRequired {
		known[n] = true
		if !cfgKeys[n] {
			t.Errorf("%q não é chave do schema do deployer.json", n)
		}
	}
	cited := identSpans()
	for _, n := range required {
		if !slices.Contains(cited, n) {
			t.Errorf("a skill deveria citar `%s`", n)
		}
	}
	for _, n := range cfgRequired {
		if !slices.Contains(cited, n) {
			t.Errorf("a skill deveria citar `%s`", n)
		}
	}
	for _, n := range cited { // citação nova que ninguém conferiu é desvio em potencial
		if !known[n] {
			t.Errorf("a skill cita `%s`, que não está na lista conferida do teste", n)
		}
	}
}

func TestEveryCommandIsDispatched(t *testing.T) {
	for name := range Commands() {
		args := append(strings.Fields(name), "-h")
		code, _, errs := runEnv(skillEnv(t.TempDir()), args...)
		if strings.Contains(errs, "comando desconhecido") || code != 0 {
			t.Errorf("%s -h: código %d, stderr %q", name, code, errs)
		}
	}
}

func TestInitJSONErrorHasFormat(t *testing.T) {
	f := setup(t, nil) // f.cfg já existe
	code, out, _ := runEnv(skillEnv(""), "init", "--json", "-c", f.cfg)
	m := jsonOf(t, out)
	if code != 1 || m["format"] != float64(1) || m["error"] == "" || m["error"] == nil {
		t.Fatalf("code=%d json=%v", code, m)
	}
}

func TestSkillInstallNeedsDirWhenNoHome(t *testing.T) {
	home := t.TempDir()
	for _, k := range []string{"HOME", "USERPROFILE"} {
		t.Setenv(k, home)
	}
	code, _, errs := runEnv(skillEnv(""), "skill", "install")
	if code != 2 || !strings.Contains(errs, "--dir") {
		t.Fatalf("code=%d stderr=%q", code, errs)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude")); err == nil {
		t.Fatal("gravou na home sem --dir")
	}
}

// TestSkillJSONScope: o que a skill diz sobre quais comandos escrevem o objeto --json vale no código.
func TestSkillJSONScope(t *testing.T) {
	f := setup(t, nil)
	env := updEnv(t, "v1.4.0")
	obj := func(args ...string) map[string]any {
		t.Helper()
		_, out, _ := runEnv(env, args...)
		return jsonOf(t, out)
	}
	if m := obj("plan", "local", "--json", "-c", f.cfg); m["plan"] == nil || m["result"] != nil {
		t.Errorf("plan: %v", m)
	}
	if m := obj("push", "local", "--yes", "--json", "-c", f.cfg); m["plan"] == nil || m["result"] == nil {
		t.Errorf("push: %v", m)
	}
	if m := obj("validate", "--json", "-c", f.cfg); m["plan"] != nil || m["result"] != nil || m["format"] != float64(1) {
		t.Errorf("validate: %v", m)
	}
	if m := obj("version", "--check", "--json"); m["update"] == nil {
		t.Errorf("version --check: %v", m)
	}
	if m := obj("init", "--json", "-c", f.cfg); m["error"] == nil { // o arquivo já existe
		t.Errorf("init com erro: %v", m)
	}
	if m := obj("explain", "--json", "-c", f.cfg, "../fora"); m["error"] == nil {
		t.Errorf("explain com erro: %v", m)
	}
	// em sucesso, init e explain e version sem --check escrevem texto
	other := filepath.Join(t.TempDir(), "novo.json")
	for _, args := range [][]string{{"init", "--json", "-c", other}, {"explain", "--json", "-c", f.cfg, "a.txt"}, {"version", "--json"}} {
		if code, out, _ := runEnv(env, args...); code != 0 || json.Valid([]byte(out)) {
			t.Errorf("%v deveria escrever texto: code=%d out=%q", args, code, out)
		}
	}
	// o texto da skill descreve exatamente isso
	s := string(skill.Render("1.0.0"))
	for _, want := range []string{"menos `skill` e `help`, aceita `--json`", "`init` e `explain` só escrevem o objeto quando falham", "`version --check` escreve `update`"} {
		if !strings.Contains(s, want) {
			t.Errorf("a skill não diz %q", want)
		}
	}
}

// O exemplo de config da skill é o que o agente copia: tem de passar na validação.
func TestSkillConfigExample(t *testing.T) {
	_, rest, ok := strings.Cut(string(skill.Render("1.0.0")), "```json\n")
	body, _, end := strings.Cut(rest, "```")
	if !ok || !end {
		t.Fatal("a skill não traz o exemplo de deployer.json")
	}
	p := filepath.Join(t.TempDir(), "deployer.json")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _, errs := run(t, false, "validate", "--target", "prod", "-c", p); code != 0 {
		t.Fatalf("exemplo da skill inválido: %d %s", code, errs)
	}
}

func userSkills(home string) string { return filepath.Join(home, ".claude", "skills") }

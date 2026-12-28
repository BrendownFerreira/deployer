package cli

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/BrendownFerreira/deployer/skill"
)

// skillDirs são uma home e um projeto temporários; o teste roda dentro do projeto.
func skillDirs(t *testing.T) (home, proj string) {
	t.Helper()
	home, proj = t.TempDir(), t.TempDir()
	for _, k := range []string{"HOME", "USERPROFILE", "LOCALAPPDATA"} {
		t.Setenv(k, home)
	}
	proj, err := filepath.EvalSymlinks(proj)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(proj)
	setVersion(t, "1.0.0")
	return home, proj
}

func mk(t *testing.T, root string, names ...string) {
	t.Helper()
	for _, n := range names {
		p := filepath.Join(root, filepath.FromSlash(n))
		if strings.HasSuffix(n, "/") {
			if err := os.MkdirAll(p, 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		write(t, p, "x\n")
	}
}

// ask roda o comando num terminal que responde input.
func ask(home string, tty bool, input string, args ...string) (int, string, string) {
	env := skillEnv(home)
	env.IsTTY = func() bool { return tty }
	var out, errb bytes.Buffer
	code := MainEnv(append([]string{"skill"}, args...), strings.NewReader(input), &out, &errb, env)
	return code, out.String(), errb.String()
}

// written devolve os caminhos do stdout, relativos a root e com "/".
func written(t *testing.T, root, out string) []string {
	t.Helper()
	var got []string
	for l := range strings.Lines(out) {
		rel, err := filepath.Rel(root, strings.TrimSuffix(l, "\n"))
		if err != nil {
			t.Fatalf("stdout não é caminho: %q", l)
		}
		got = append(got, filepath.ToSlash(rel))
	}
	return got
}

const claudeSkill, agentsSkill = ".claude/skills/deployer/SKILL.md", ".agents/skills/deployer/SKILL.md"

func nothingWritten(t *testing.T, roots ...string) {
	t.Helper()
	for _, r := range roots {
		for _, f := range []string{claudeSkill, agentsSkill} {
			if _, err := os.Lstat(filepath.Join(r, filepath.FromSlash(f))); err == nil {
				t.Errorf("gravou %s em %s", f, r)
			}
		}
		for _, f := range []string{"CLAUDE.md", "AGENTS.md"} {
			if b, err := os.ReadFile(filepath.Join(r, f)); err == nil && string(b) != "x\n" {
				t.Errorf("mexeu em %s: %q", f, b)
			}
		}
	}
}

func refs(t *testing.T, proj, name string) int {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(proj, name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(b), "<!-- deployer:skill -->")
}

func TestSkillInstallConversation(t *testing.T) {
	both := []string{claudeSkill, agentsSkill}
	for name, tc := range map[string]struct {
		input   string
		project bool
		want    []string
	}{
		"usuário com Enter":    {"\n\n\n", false, both},
		"usuário 1, número 1":  {"1\n1\ns\n", false, []string{claudeSkill}},
		"projeto com Enter":    {"2\n\n\n", true, both},
		"projeto por números":  {"2\n 2, 4 \n\n", true, []string{agentsSkill}},
		"projeto todos":        {"2\nTodos\nsim\n", true, both},
		"nível inválido":       {"3\nx\n2\n\n\n", true, both},
		"agente inválido":      {"2\n9\n0\nfoo\n,\n1\n\n", true, []string{claudeSkill}},
		"confirmação inválida": {"2\n\ntalvez\ny\n", true, both},
		"sem Enter no fim":     {"2\n\ns", true, both},
	} {
		t.Run(name, func(t *testing.T) {
			home, proj := skillDirs(t)
			mk(t, home, ".claude/", ".codex/")
			mk(t, proj, "CLAUDE.md", "AGENTS.md")
			code, out, errs := ask(home, true, tc.input, "install")
			root := home
			if tc.project {
				root = proj
			}
			if code != 0 || !slices.Equal(written(t, root, out), tc.want) {
				t.Fatalf("código %d, stdout %q\n%s", code, out, errs)
			}
			for _, f := range tc.want {
				if v, _ := skill.InstalledVersion(filepath.Join(root, filepath.FromSlash(strings.TrimSuffix(f, "/deployer/SKILL.md")))); v != "1.0.0" {
					t.Errorf("%s: versão %q", f, v)
				}
			}
			for f, dir := range map[string]string{"CLAUDE.md": claudeSkill, "AGENTS.md": agentsSkill} {
				want := 0
				if tc.project && slices.Contains(tc.want, dir) {
					want = 1
				}
				if got := refs(t, proj, f); got != want {
					t.Errorf("%s: %d blocos, esperados %d", f, got, want)
				}
			}
		})
	}
}

func TestSkillInstallScreen(t *testing.T) {
	home, proj := skillDirs(t)
	mk(t, home, ".gemini/")
	mk(t, proj, "CLAUDE.md", "AGENTS.md")
	code, out, errs := ask(home, true, "2\n\n\n", "install")
	if code != 0 {
		t.Fatal(errs)
	}
	for _, want := range []string{
		"1) todos os seus projetos (usuário)", "2) só este projeto (" + proj + ")", "Escolha [1]: ",
		"1) [x] Claude Code", "2) [x] Codex", "3) [ ] Gemini CLI", "8) [ ] Antigravity", "referência em CLAUDE.md",
		`Números separados por vírgula, "todos", ou Enter para os marcados: `,
		"Vai gravar:\n  " + claudeSkill + "\n  " + agentsSkill + "\n", "Vai pôr ou atualizar a referência em:\n  CLAUDE.md\n  AGENTS.md\n", "Confirmar? [S/n] ",
	} {
		if !strings.Contains(errs, want) {
			t.Errorf("falta %q em:\n%s", want, errs)
		}
	}
	if strings.Contains(out, "?") || strings.Count(out, "\n") != 2 {
		t.Errorf("stdout: %q", out)
	}
	// no usuário a marca vem da home, e o projeto não é tocado
	_, _, errs = ask(home, true, "1\n\n\n", "install")
	if !strings.Contains(errs, "1) [ ] Claude Code") || !strings.Contains(errs, "3) [x] Gemini CLI") || strings.Contains(errs, "referência") {
		t.Errorf("usuário:\n%s", errs)
	}
}

func TestSkillInstallNothingMarked(t *testing.T) {
	home, proj := skillDirs(t)
	code, out, errs := ask(home, true, "1\n\n1\n\n", "install")
	if code != 0 || !strings.Contains(errs, "nenhum agente marcado") || !slices.Equal(written(t, home, out), []string{claudeSkill}) {
		t.Fatalf("código %d %q\n%s", code, out, errs)
	}
	home2 := t.TempDir()
	for _, args := range [][]string{{"install", "-y"}, {"install", "-y", "--project"}} {
		for _, tty := range []bool{true, false} {
			code, _, errs := ask(home2, tty, "", args...)
			if code != 2 || !strings.Contains(errs, "--agent") {
				t.Errorf("%v tty=%v: código %d %q", args, tty, code, errs)
			}
		}
	}
	nothingWritten(t, home2, proj)
}

func TestSkillInstallAborts(t *testing.T) {
	for name, tc := range map[string]struct{ input, want string }{
		"fim na primeira":        {"", "fim da entrada"},
		"fim na lista":           {"2\n", "fim da entrada"},
		"fim na confirmação":     {"2\n\n", "fim da entrada"},
		"fim depois de inválida": {"2\nfoo\n", "fim da entrada"},
		"não":                    {"2\n\nn\n", "cancelado"},
		"nao":                    {"2\n\nNão\n", "cancelado"},
	} {
		t.Run(name, func(t *testing.T) {
			home, proj := skillDirs(t)
			mk(t, home, ".claude/")
			mk(t, proj, "CLAUDE.md", "AGENTS.md")
			code, out, errs := ask(home, true, tc.input, "install")
			if code != 1 || out != "" || !strings.Contains(errs, tc.want) {
				t.Fatalf("código %d %q\n%s", code, out, errs)
			}
			nothingWritten(t, home, proj)
		})
	}
}

func TestSkillInstallInterrupted(t *testing.T) {
	home, proj := skillDirs(t)
	r, w := io.Pipe()
	defer w.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out, errb bytes.Buffer
	env := skillEnv(home)
	env.IsTTY = func() bool { return true }
	a := &app{in: r, out: &out, err: &errb, env: env.withDefaults()}
	if code := a.cmdSkill(ctx, []string{"install"}); code != 1 || out.Len() != 0 || !strings.Contains(errb.String(), "cancelado") {
		t.Fatalf("código %d %q %q", code, out.String(), errb.String())
	}
	nothingWritten(t, home, proj)
}

func TestSkillInstallOptions(t *testing.T) {
	for name, tc := range map[string]struct {
		tty     bool
		input   string
		args    []string
		project bool
		want    []string
		refs    int
		asks    []string
	}{
		"sem terminal e sem opções":    {false, "2\n", nil, false, []string{claudeSkill}, 0, nil},
		"sem terminal --global":        {false, "", []string{"--global"}, false, []string{claudeSkill}, 0, nil},
		"sem terminal --project":       {false, "", []string{"--project"}, true, []string{claudeSkill}, 0, nil},
		"sem terminal --no-reference":  {false, "", []string{"--no-reference"}, false, []string{claudeSkill}, 0, nil},
		"sem terminal --agent":         {false, "", []string{"--agent", "codex,cursor"}, false, []string{agentsSkill}, 0, nil},
		"sem terminal --agent projeto": {false, "", []string{"--agent", "claude, codex", "--project"}, true, []string{claudeSkill, agentsSkill}, 1, nil},
		"sem referência":               {false, "", []string{"--agent", "claude,codex", "--project", "--no-reference"}, true, []string{claudeSkill, agentsSkill}, 0, nil},
		"sem terminal -y":              {false, "", []string{"-y"}, false, []string{agentsSkill}, 0, nil},
		"sem terminal -y --project":    {false, "", []string{"--yes", "--project"}, true, []string{claudeSkill}, 1, nil},
		"terminal -y":                  {true, "", []string{"-y"}, false, []string{agentsSkill}, 0, nil},
		"terminal -y --project":        {true, "", []string{"-y", "--project"}, true, []string{claudeSkill}, 1, nil},
		"terminal --global pula a 1a":  {true, "\n\n", []string{"--global"}, false, []string{agentsSkill}, 0, []string{"Agentes:", "Confirmar?"}},
		"terminal --project pula a 1a": {true, "\n\n", []string{"--project"}, true, []string{claudeSkill}, 1, []string{"Agentes:", "Confirmar?"}},
		"terminal --agent pula a 2a":   {true, "2\n\n", []string{"--agent", "codex"}, true, []string{agentsSkill}, 0, []string{"Escolha", "Confirmar?"}},
	} {
		t.Run(name, func(t *testing.T) {
			home, proj := skillDirs(t)
			mk(t, home, ".codex/") // no usuário o marcado é o codex; no projeto, o claude
			mk(t, proj, "CLAUDE.md")
			code, out, errs := ask(home, tc.tty, tc.input, append([]string{"install"}, tc.args...)...)
			root := home
			if tc.project {
				root = proj
			}
			if code != 0 || !slices.Equal(written(t, root, out), tc.want) {
				t.Fatalf("código %d, stdout %q\n%s", code, out, errs)
			}
			if got := refs(t, proj, "CLAUDE.md"); got != tc.refs {
				t.Errorf("%d blocos, esperados %d", got, tc.refs)
			}
			for _, q := range []string{"Escolha", "Agentes:", "Confirmar?"} {
				if strings.Contains(errs, q) != slices.Contains(tc.asks, q) {
					t.Errorf("pergunta %q: %q", q, errs)
				}
			}
			if !tc.tty && tc.refs == 0 && errs != "" {
				t.Errorf("stderr: %q", errs)
			}
		})
	}
}

func TestSkillInstallBadOptions(t *testing.T) {
	home, proj := skillDirs(t)
	for want, args := range map[string][]string{
		"--dir não combina":                 {"--dir", "x", "--global"},
		"--dir não":                         {"--dir", "x", "--agent", "codex"},
		"não combina com":                   {"--dir", "x", "--project"},
		"--global e --project não combinam": {"--global", "--project"},
		`"vim"; use claude, codex, gemini, cursor, copilot, opencode, devin, antigravity`: {"--agent", "codex,vim"},
	} {
		for _, tty := range []bool{true, false} {
			code, out, errs := ask(home, tty, "", append([]string{"install"}, args...)...)
			if code != 2 || out != "" || !strings.Contains(errs, want) {
				t.Errorf("%v: código %d %q", args, code, errs)
			}
		}
	}
	nothingWritten(t, home, proj, filepath.Join(proj, "x"))
	// --dir nunca pergunta
	code, out, errs := ask(home, true, "", "install", "--dir", "raiz")
	if code != 0 || errs != "" || !strings.HasSuffix(strings.TrimSpace(out), filepath.Join("raiz", "deployer", "SKILL.md")) {
		t.Fatalf("--dir: %d %q %q", code, out, errs)
	}
}

func TestSkillInstallReference(t *testing.T) {
	home, proj := skillDirs(t)
	mk(t, proj, "CLAUDE.md", "AGENTS.md", "GEMINI.md", ".github/copilot-instructions.md")
	for range 2 {
		if code, _, errs := ask(home, false, "", "install", "--project", "--agent", "claude,codex,gemini,copilot"); code != 0 {
			t.Fatal(errs)
		}
	}
	for f, dir := range map[string]string{"CLAUDE.md": ".claude", "AGENTS.md": ".agents", "GEMINI.md": ".agents", ".github/copilot-instructions.md": ".agents"} {
		b, _ := os.ReadFile(filepath.FromSlash(f))
		if refs(t, proj, f) != 1 || !strings.Contains(string(b), "`"+dir+"/skills/deployer/SKILL.md`") {
			t.Errorf("%s: %q", f, b)
		}
	}
	// marcadores quebrados: avisa, grava a skill e sai com 0
	write(t, "CLAUDE.md", "<!-- deployer:skill -->\n")
	code, out, errs := ask(home, false, "", "install", "--project", "--agent", "claude")
	if code != 0 || out == "" || !strings.Contains(errs, "aviso: CLAUDE.md") {
		t.Fatalf("quebrado: %d %q %q", code, out, errs)
	}
}

func TestSkillInstallReferenceFailure(t *testing.T) {
	home, proj := skillDirs(t)
	mk(t, proj, "AGENTS.md/") // uma pasta no lugar do arquivo
	code, out, errs := ask(home, false, "", "install", "--project", "--agent", "codex")
	if code != 1 || !slices.Equal(written(t, proj, out), []string{agentsSkill}) || !strings.Contains(errs, "AGENTS.md") {
		t.Fatalf("código %d %q %q", code, out, errs)
	}
}

// dirLink cria um link de pasta: junction no Windows, que não exige privilégio.
func dirLink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS != "windows" || mklinkJunction(link, target) != nil {
			t.Skipf("sem como criar link: %v", err)
		}
	}
}

// Dois nomes para o mesmo arquivo, e .agents apontando para .claude: tudo uma vez só.
func TestSkillInstallSameFolderAndFile(t *testing.T) {
	home, proj := skillDirs(t)
	mk(t, proj, ".claude/", "AGENTS.md")
	dirLink(t, filepath.Join(proj, ".claude"), filepath.Join(proj, ".agents"))
	if err := os.Symlink("AGENTS.md", "CLAUDE.md"); err != nil {
		t.Skipf("sem permissão para criar link: %v", err)
	}
	code, out, errs := ask(home, false, "", "install", "--project", "--agent", "claude,codex")
	if code != 0 || !slices.Equal(written(t, proj, out), []string{claudeSkill}) || refs(t, proj, "AGENTS.md") != 1 {
		t.Fatalf("código %d %q %q", code, out, errs)
	}
}

func TestSkillInstallReferenceOutside(t *testing.T) {
	home, proj := skillDirs(t)
	outside := t.TempDir()
	mk(t, outside, "copilot-instructions.md")
	dirLink(t, outside, filepath.Join(proj, ".github"))
	code, out, errs := ask(home, false, "", "install", "--project", "--agent", "copilot")
	if code != 1 || out == "" || !strings.Contains(errs, "fora do projeto") {
		t.Fatalf("código %d %q %q", code, out, errs)
	}
	if b, _ := os.ReadFile(filepath.Join(outside, "copilot-instructions.md")); string(b) != "x\n" {
		t.Fatalf("seguiu o link: %q", b)
	}
}

func installAt(t *testing.T, root, dir, version string) string {
	t.Helper()
	p, err := skill.Install(filepath.Join(root, filepath.FromSlash(dir)), version)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSkillUpdate(t *testing.T) {
	home, proj := skillDirs(t)
	mk(t, proj, "CLAUDE.md", "AGENTS.md")
	code, out, errs := ask(home, true, "", "update")
	if code != 0 || out != "" || !strings.Contains(errs, "nenhuma skill") {
		t.Fatalf("vazio: %d %q %q", code, out, errs)
	}
	nothingWritten(t, home, proj)

	old := installAt(t, home, ".agents/skills", "0.1.0")
	newer := installAt(t, proj, ".claude/skills", "2.0.0")
	code, out, errs = ask(home, true, "", "update")
	if code != 0 || out != old+"\n" || !strings.Contains(errs, "2.0.0") {
		t.Fatalf("código %d %q %q", code, out, errs)
	}
	for p, v := range map[string]string{old: "1.0.0", newer: "2.0.0"} {
		if got, _ := skill.InstalledVersion(filepath.Dir(filepath.Dir(p))); got != v {
			t.Errorf("%s: %q, esperado %q", p, got, v)
		}
	}
	for _, f := range []string{filepath.Join(home, filepath.FromSlash(claudeSkill)), filepath.Join(proj, filepath.FromSlash(agentsSkill))} {
		if _, err := os.Stat(f); err == nil {
			t.Errorf("instalou onde não havia: %s", f)
		}
	}
	if b, _ := os.ReadFile("CLAUDE.md"); string(b) != "x\n" {
		t.Errorf("mexeu na referência: %q", b)
	}
	setVersion(t, "dev") // sem semver, regrava tudo
	if code, out, errs = ask(home, false, "", "update"); code != 0 || out != old+"\n"+newer+"\n" {
		t.Fatalf("dev: %d %q %q", code, out, errs)
	}
}

func TestSkillUpdateFailureKeepsGoing(t *testing.T) {
	home, proj := skillDirs(t)
	mk(t, home, claudeSkill+"/") // uma pasta no lugar do SKILL.md: a gravação falha
	ok := installAt(t, proj, ".agents/skills", "0.1.0")
	code, out, errs := ask(home, false, "", "update")
	if code != 1 || out != ok+"\n" || !strings.Contains(errs, "erro:") {
		t.Fatalf("código %d %q %q", code, out, errs)
	}
}

func TestSkillHintEveryFolder(t *testing.T) {
	f := setup(t, nil)
	for name, at := range map[string]struct {
		project bool
		dir     string
	}{
		"usuário claude": {false, ".claude/skills"}, "usuário agents": {false, ".agents/skills"},
		"projeto claude": {true, ".claude/skills"}, "projeto agents": {true, ".agents/skills"},
	} {
		t.Run(name, func(t *testing.T) {
			home, proj := skillDirs(t)
			root := home
			if at.project {
				root = proj
			}
			installAt(t, root, at.dir, "0.1.0")
			code, out, errs := runEnv(skillEnv(home), "validate", "-c", f.cfg, "--json")
			w := jsonOf(t, out)["warnings"].([]any)
			if code != 0 || len(w) != 1 || !strings.Contains(w[0].(string), "(v0.1.0); rode: deployer skill update") {
				t.Fatalf("código %d %v %q", code, w, errs)
			}
		})
	}
	// várias: um aviso só, com a mais antiga
	home, proj := skillDirs(t)
	installAt(t, home, ".claude/skills", "0.5.0")
	installAt(t, proj, ".agents/skills", "0.2.0")
	installAt(t, home, ".agents/skills", "9.0.0")
	code, _, errs := runEnv(skillEnv(home), "validate", "-c", f.cfg)
	if code != 0 || strings.Count(errs, "desatualizada") != 1 || !strings.Contains(errs, "v0.2.0") {
		t.Fatalf("código %d %q", code, errs)
	}
}

// Hardlink é um arquivo só: leva um bloco, apontando para a cópia do primeiro agente.
func TestSkillInstallHardlinkedRefs(t *testing.T) {
	home, proj := skillDirs(t)
	mk(t, proj, "AGENTS.md")
	if err := os.Link("AGENTS.md", "CLAUDE.md"); err != nil {
		t.Skipf("sem hardlink: %v", err)
	}
	code, _, errs := ask(home, false, "", "install", "--project", "--agent", "claude,codex")
	b, _ := os.ReadFile("AGENTS.md")
	if code != 0 || refs(t, proj, "CLAUDE.md") != 1 || !strings.Contains(string(b), "`.claude/skills/deployer/SKILL.md`") {
		t.Fatalf("código %d %q %q", code, b, errs)
	}
}

func TestSkillInstallEmptyAgent(t *testing.T) {
	home, proj := skillDirs(t)
	for _, args := range [][]string{{"install", "--agent", ""}, {"install", "--agent=", "--project"}, {"install", "--agent", "", "-y"}} {
		for _, tty := range []bool{true, false} {
			code, out, errs := ask(home, tty, "", args...)
			if code != 2 || out != "" || !strings.Contains(errs, "use claude, codex,") {
				t.Errorf("%q tty=%v: %d %q", args, tty, code, errs)
			}
		}
	}
	nothingWritten(t, home, proj)
}

// Pasta de skills do projeto que por link sai dele: update e aviso não contam; install grava e diz onde.
func TestSkillFolderLinkedOutside(t *testing.T) {
	f := setup(t, nil)
	for _, link := range []string{".claude", ".claude/skills", ".claude/skills/deployer"} {
		t.Run(link, func(t *testing.T) {
			home, proj := skillDirs(t)
			outside, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			mk(t, proj, filepath.ToSlash(filepath.Dir(link))+"/")
			dirLink(t, outside, filepath.Join(proj, filepath.FromSlash(link)))
			rest, _ := filepath.Rel(filepath.FromSlash(link), filepath.FromSlash(claudeSkill))
			real := filepath.Join(outside, rest)

			for name, tc := range map[string]struct {
				tty   bool
				input string
				args  []string
			}{
				"sem terminal": {false, "", nil},
				"--agent":      {false, "", []string{"--agent", "claude"}},
				"-y":           {true, "", []string{"-y", "--agent", "claude"}},
				"tela":         {true, "\n", []string{"--agent", "claude"}},
			} {
				code, out, errs := ask(home, tc.tty, tc.input, append([]string{"install", "--project"}, tc.args...)...)
				if code != 0 || out == "" || !strings.Contains(errs, real) {
					t.Errorf("install %s: %d %q %q", name, code, out, errs)
				}
				if name == "tela" && strings.Contains(errs, "aviso:") {
					t.Errorf("na tela o caminho basta: %q", errs)
				}
			}

			if _, err := skill.Install(filepath.Dir(filepath.Dir(real)), "0.1.0"); err != nil {
				t.Fatal(err)
			}
			code, out, errs := ask(home, false, "", "update")
			if v, _ := skill.InstalledVersion(filepath.Dir(filepath.Dir(real))); code != 0 || out != "" || v != "0.1.0" ||
				!strings.Contains(errs, "aviso:") || !strings.Contains(errs, "fora do projeto") || strings.Contains(errs, "nenhuma skill") {
				t.Errorf("update: %d %q %q versão %q", code, out, errs, v)
			}
			if code, _, errs := runEnv(skillEnv(home), "validate", "-c", f.cfg); code != 0 || strings.Contains(errs, "desatualizada") {
				t.Errorf("aviso: %d %q", code, errs)
			}
		})
	}
}

// Link para fora que leva à cópia do usuário: ela é atualizada como do usuário, sem aviso.
func TestSkillUpdateProjectLinkToUserCopy(t *testing.T) {
	home, proj := skillDirs(t)
	p := installAt(t, home, ".claude/skills", "0.1.0")
	dirLink(t, filepath.Join(home, ".claude"), filepath.Join(proj, ".claude"))
	code, out, errs := ask(home, false, "", "update")
	if code != 0 || out != p+"\n" || errs != "" {
		t.Fatalf("%d %q %q", code, out, errs)
	}
}

func TestSkillUpdateLinkInsideProject(t *testing.T) {
	home, proj := skillDirs(t)
	installAt(t, proj, "cfg/skills", "0.1.0")
	dirLink(t, filepath.Join(proj, "cfg"), filepath.Join(proj, ".claude"))
	code, out, errs := ask(home, false, "", "update")
	if v, _ := skill.InstalledVersion(filepath.Join(proj, "cfg", "skills")); code != 0 || out == "" || errs != "" || v != "1.0.0" {
		t.Fatalf("%d %q %q %q", code, out, errs, v)
	}
}

func fileLink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("sem permissão para criar link: %v", err)
	}
}

func TestSkillLinkedFile(t *testing.T) {
	f := setup(t, nil)
	// o link vem antes (usuário) ou depois (projeto) da cópia real na ordem das pastas
	for name, linkInHome := range map[string]bool{"link antes": true, "link depois": false} {
		t.Run(name, func(t *testing.T) {
			home, proj := skillDirs(t)
			linkRoot, realRoot := proj, home
			if linkInHome {
				linkRoot, realRoot = home, proj
			}
			p := installAt(t, realRoot, ".agents/skills", "0.1.0")
			link := filepath.Join(linkRoot, filepath.FromSlash(claudeSkill))
			fileLink(t, p, link)
			code, out, errs := ask(home, false, "", "update")
			if code != 0 || out != p+"\n" || errs != "" {
				t.Fatalf("%d %q %q", code, out, errs)
			}
			if fi, _ := os.Lstat(link); fi.Mode()&os.ModeSymlink == 0 {
				t.Fatal("o link foi trocado")
			}
			code, _, errs = ask(home, false, "", "install", "--project", "--agent", "claude")
			if !linkInHome && (code != 1 || !strings.Contains(errs, "link simbólico")) {
				t.Errorf("install: %d %q", code, errs)
			}
		})
	}
	t.Run("alvo fora da tabela", func(t *testing.T) {
		home, _ := skillDirs(t)
		origin := installAt(t, t.TempDir(), "dotfiles", "0.1.0")
		fileLink(t, origin, filepath.Join(home, filepath.FromSlash(claudeSkill)))
		code, out, errs := ask(home, false, "", "update")
		if code != 0 || out != "" || !strings.Contains(errs, "aviso:") || !strings.Contains(errs, "link") || strings.Contains(errs, "nenhuma skill") {
			t.Fatalf("%d %q %q", code, out, errs)
		}
		if code, _, errs := runEnv(skillEnv(home), "validate", "-c", f.cfg); code != 0 || strings.Contains(errs, "desatualizada") {
			t.Errorf("aviso: %d %q", code, errs)
		}
	})
}

// .claude e .agents como arquivo comum: não há skill ali.
func TestSkillUpdateNotDir(t *testing.T) {
	home, proj := skillDirs(t)
	mk(t, home, ".claude", ".agents")
	mk(t, proj, ".claude", ".agents")
	if code, out, errs := ask(home, false, "", "update"); code != 0 || out != "" || !strings.Contains(errs, "nenhuma skill") {
		t.Fatalf("%d %q %q", code, out, errs)
	}
}

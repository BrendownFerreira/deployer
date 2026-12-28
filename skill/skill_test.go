package skill_test

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/BrendownFerreira/deployer/internal/cli"
	"github.com/BrendownFerreira/deployer/skill"
)

func TestRenderVersion(t *testing.T) {
	got := string(skill.Render("1.2.0"))
	if !strings.Contains(got, "\ndeployer-version: 1.2.0\n") {
		t.Fatalf("frontmatter sem a versão:\n%s", got)
	}
	if strings.Contains(got, "deployer-version: dev") {
		t.Fatal("o marcador dev sobrou")
	}
	if inj := string(skill.Render("1.0.0\nname: x")); strings.Contains(inj, "\nname: x") {
		t.Fatal("quebra de linha na versão injetou campo no frontmatter")
	}
}

func TestInstallWritesAndReadsBack(t *testing.T) {
	root := t.TempDir()
	p, err := skill.Install(root, "1.2.0")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(root, "deployer", "SKILL.md"); p != want {
		t.Fatalf("caminho %q, esperado %q", p, want)
	}
	b, _ := os.ReadFile(p)
	if string(b) != string(skill.Render("1.2.0")) {
		t.Fatal("conteúdo gravado difere do Render")
	}
	if v, ok := skill.InstalledVersion(root); !ok || v != "1.2.0" {
		t.Fatalf("InstalledVersion = %q, %v", v, ok)
	}
	if _, ok := skill.InstalledVersion(t.TempDir()); ok {
		t.Fatal("sem skill instalada deve dar false")
	}
}

func TestInstallOnlyTouchesFile(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "deployer")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "other.md")
	if err := os.WriteFile(other, []byte("meu"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := skill.Install(root, "1.0.0"); err != nil {
		t.Fatal(err)
	}
	if _, err := skill.Install(root, "1.1.0"); err != nil { // reinstalar sobrescreve só o SKILL.md
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(other); string(b) != "meu" {
		t.Fatalf("other.md mudou: %q", b)
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 2 {
		t.Fatalf("sobraram arquivos temporários: %v", ents)
	}
}

func TestInstallRefusesSymlink(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "deployer")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(t.TempDir(), "victim.txt")
	if err := os.WriteFile(victim, []byte("intacto"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(dir, "SKILL.md")); err != nil {
		t.Skipf("sem permissão para criar symlink: %v", err)
	}
	if _, err := skill.Install(root, "1.0.0"); err == nil {
		t.Fatal("deveria recusar symlink")
	}
	if b, _ := os.ReadFile(victim); string(b) != "intacto" {
		t.Fatalf("o alvo do symlink foi alterado: %q", b)
	}
}

func TestInstalledVersionIgnoresGarbage(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "deployer")
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("sem frontmatter\n"), 0o644)
	if _, ok := skill.InstalledVersion(root); ok {
		t.Fatal("arquivo sem frontmatter não tem versão")
	}
}

// codeSpan casa o texto entre crases, onde a skill cita comandos (a prosa fora delas não é conferida).
var codeSpan = regexp.MustCompile("`([^`\n]+)`")

// TestSkillMentionsRealCommands impede que a skill cite comando ou flag que o binário não tem.
func TestSkillMentionsRealCommands(t *testing.T) {
	cmds := cli.Commands()
	all := map[string]bool{}
	for _, fl := range cmds {
		for _, f := range fl {
			all[f] = true
		}
	}
	cmdRe := regexp.MustCompile(`deployer ([a-z]+)(?: (install|show|update))?`)
	seen := 0
	for _, m := range codeSpan.FindAllStringSubmatch(string(skill.Render("1.0.0")), -1) {
		span := strings.TrimPrefix(m[1], "sudo -n ") // o -n é do sudo
		for _, f := range flagsIn(span) {
			if !all[f] {
				t.Errorf("flag %s citada na skill não existe em nenhum comando (trecho %q)", f, span)
			}
		}
		for _, c := range cmdRe.FindAllStringSubmatch(span, -1) {
			seen++
			name := strings.TrimSpace(c[1] + " " + c[2])
			fl, ok := cmds[name]
			if !ok {
				fl, ok = cmds[c[1]]
			}
			if !ok {
				t.Errorf("comando %q citado na skill não existe (trecho %q)", name, span)
				continue
			}
			for _, f := range flagsIn(span) {
				if !slices.Contains(fl, f) {
					t.Errorf("flag %s não existe em %q (trecho %q)", f, name, span)
				}
			}
		}
	}
	if seen < 8 {
		t.Fatalf("só %d comandos citados; a regex deixou de achar a skill", seen)
	}
}

// TestSkillCoversDesign confere os 6 itens da §7.9 na ordem e as regras de segurança.
func TestSkillCoversDesign(t *testing.T) {
	s := string(skill.Render("1.0.0"))
	last := -1
	for _, h := range []string{"## 1.", "## 2.", "## 3.", "## 4.", "## 5.", "## 6."} {
		i := strings.Index(s, h)
		if i <= last {
			t.Fatalf("item %q ausente ou fora de ordem", h)
		}
		last = i
	}
	for _, want := range []string{
		"password_env", "deployer plan <alvo> --json", "deployer push <alvo> --yes --json",
		"--mirror", "--accept-new-host", "--force-unlock", "deployer explain", "update",
		"| 0 |", "| 1 |", "| 2 |", "| 3 |", "name: deployer", "description: ",
		"deployer pull <alvo> --dry-run --json", "deployer pull <alvo> --yes --json", "ou trazer de lá backups, logs e uploads", "origem/arquivo", "dados pessoais",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("a skill não cita %q", want)
		}
	}
}

var shortOrLong = regexp.MustCompile(`(?:^|[^-\w])-[a-zA-Z]\b|--[a-z]+(?:-[a-z]+)*`)

// flagsIn devolve as flags curtas (-c) e longas (--config) de um trecho.
func flagsIn(span string) []string {
	var out []string
	for _, m := range shortOrLong.FindAllString(span, -1) {
		out = append(out, m[strings.Index(m, "-"):])
	}
	return out
}

// Um valor sem aspas com ": " ou " #" quebra o YAML, e a ferramenta de agente não carrega a skill.
func TestFrontmatterIsPlainYAML(t *testing.T) {
	_, rest, ok := strings.Cut(string(skill.Render("1.0.0")), "---\n")
	fm, _, end := strings.Cut(rest, "\n---\n")
	if !ok || !end {
		t.Fatal("frontmatter ausente")
	}
	for _, line := range strings.Split(fm, "\n") {
		k, v, ok := strings.Cut(line, ": ")
		if !ok || k == "" || v == "" || strings.Contains(v, ": ") || strings.HasSuffix(v, ":") || strings.Contains(v, " #") || strings.ContainsAny(v[:1], "\"'[]{}>|*&!%#`@,?:-") {
			t.Errorf("linha do frontmatter não é YAML simples: %q", line)
		}
	}
}

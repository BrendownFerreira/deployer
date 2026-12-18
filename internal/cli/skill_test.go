package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Br3n0k/deployer/internal/buildinfo"
	"github.com/Br3n0k/deployer/skill"
)

func setVersion(t *testing.T, v string) {
	t.Helper()
	prev := buildinfo.Version
	buildinfo.Version = v
	t.Cleanup(func() { buildinfo.Version = prev })
}

func skillEnv(dir string) Env {
	return Env{IsTTY: func() bool { return false }, Getenv: os.Getenv, Now: time.Now, SkillDir: dir}
}

func TestSkillOutdatedHint(t *testing.T) {
	f := setup(t, nil)
	root := t.TempDir()
	if _, err := skill.Install(root, "0.1.0"); err != nil {
		t.Fatal(err)
	}
	setVersion(t, "1.0.0")
	code, out, errs := runEnv(skillEnv(root), "plan", "local", "-c", f.cfg)
	if code != 0 || !strings.Contains(errs, "skill do deployer desatualizada (v0.1.0); rode: deployer skill install") {
		t.Fatalf("code=%d stderr=%q", code, errs)
	}
	if strings.Contains(out, "desatualizada") {
		t.Fatalf("o aviso não pode ir para stdout: %q", out)
	}

	code, out, errs = runEnv(skillEnv(root), "plan", "local", "--json", "-c", f.cfg)
	if code != 0 || strings.Contains(errs, "desatualizada") {
		t.Fatalf("--json: code=%d stderr=%q", code, errs)
	}
	if w := jsonOf(t, out)["warnings"].([]any); !slices.ContainsFunc(w, func(x any) bool { return strings.Contains(x.(string), "deployer skill install") }) {
		t.Fatalf("warnings sem o aviso: %v", w)
	}

	if code, _, errs = runEnv(skillEnv(root), "validate", "-c", f.cfg); code != 0 || !strings.Contains(errs, "deployer skill install") {
		t.Fatalf("validate: code=%d stderr=%q", code, errs)
	}
}

func TestSkillOutdatedHintSkipped(t *testing.T) {
	f := setup(t, nil)
	garbage := func(body string) string {
		d := t.TempDir()
		_ = os.MkdirAll(filepath.Join(d, "deployer"), 0o755)
		_ = os.WriteFile(filepath.Join(d, "deployer", "SKILL.md"), []byte(body), 0o644)
		return d
	}
	old := t.TempDir()
	_, _ = skill.Install(old, "0.1.0")
	cur := t.TempDir()
	_, _ = skill.Install(cur, "1.0.0")
	newer := t.TempDir()
	_, _ = skill.Install(newer, "2.0.0")
	for name, tc := range map[string]struct{ ver, dir string }{
		"dev":                        {"dev", old},
		"sem skill":                  {"1.0.0", t.TempDir()},
		"versão inválida":            {"1.0.0", garbage("---\ndeployer-version: banana\n---\n")},
		"sem versão":                 {"1.0.0", garbage("---\nname: deployer\n---\n")},
		"igual":                      {"1.0.0", cur},
		"mais nova":                  {"1.0.0", newer},
		"SkillDir vazio":             {"1.0.0", ""},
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
	_, _ = skill.Install(root, "0.1.0")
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
	_, _ = skill.Install(old, "0.1.0")

	// com --dir; a skill padrão está velha, mas o install não avisa
	code, out, errs := runEnv(skillEnv(old), "skill", "install", "--dir", root)
	want := filepath.Join(root, "deployer", "SKILL.md")
	if code != 0 || strings.TrimSpace(out) != want || strings.Contains(errs, "desatualizada") {
		t.Fatalf("code=%d out=%q err=%q", code, out, errs)
	}
	if v, ok := skill.InstalledVersion(root); !ok || v != "1.0.0" {
		t.Fatalf("versão instalada %q %v", v, ok)
	}

	// sem --dir usa Env.SkillDir
	code, out, _ = runEnv(skillEnv(old), "skill", "install")
	if code != 0 || strings.TrimSpace(out) != filepath.Join(old, "deployer", "SKILL.md") {
		t.Fatalf("code=%d out=%q", code, out)
	}
	if v, _ := skill.InstalledVersion(old); v != "1.0.0" {
		t.Fatalf("SkillDir não foi atualizado: %q", v)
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
		"push":          {"--yes", "--mirror", "--accept-new-host", "--dry-run", "--force-unlock", "--json"},
		"init":          {"--force", "--config"},
		"explain":       {"--target"},
		"version":       {"--check"},
		"validate":      {"--json"},
		"skill install": {"--dir", "--project"},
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

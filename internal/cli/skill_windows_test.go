package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BrendownFerreira/deployer/skill"
)

// O .claude vem do repositório: um link para \\host\share faria o validate, que não passa pela confiança,
// entregar a conta do Windows a esse host. Aqui o host é esta máquina, e a skill existe do outro lado:
// recomendar a instalação prova que ninguém foi lá olhar.
func TestSkillHintDoesNotFollowRemoteProjectLink(t *testing.T) {
	f := setup(t, nil)
	real := t.TempDir()
	if _, err := skill.Install(filepath.Join(real, "skills"), "9.0.0"); err != nil {
		t.Fatal(err)
	}
	unc := `\\localhost\` + strings.Replace(real, ":", "$", 1)
	if _, err := os.Stat(unc); err != nil {
		t.Skipf("sem acesso ao compartilhamento administrativo: %v", err)
	}
	proj := t.TempDir()
	if err := os.Symlink(unc, filepath.Join(proj, ".claude")); err != nil {
		t.Skipf("sem permissão para criar link: %v", err)
	}
	t.Chdir(proj)
	env := skillEnv(t.TempDir())
	env.Getenv = func(string) string { return "" }
	code, out, _ := runEnv(env, "validate", "--json", "-c", f.cfg)
	if code != 0 || !strings.Contains(out, "deployer skill install") {
		t.Fatalf("código %d: o link remoto foi seguido: %s", code, out)
	}
}

// remoteLink aponta link para real pelo compartilhamento administrativo: para o programa, outra máquina.
func remoteLink(t *testing.T, real, link string) {
	t.Helper()
	unc := `\\localhost\` + strings.Replace(real, ":", "$", 1)
	if _, err := os.Stat(unc); err != nil {
		t.Skipf("sem acesso ao compartilhamento administrativo: %v", err)
	}
	if err := os.Symlink(unc, link); err != nil {
		t.Skipf("sem permissão para criar link: %v", err)
	}
}

func TestSkillInstallRefusesRemoteProject(t *testing.T) {
	home, proj := skillDirs(t)
	real := t.TempDir()
	remoteLink(t, real, filepath.Join(proj, ".claude"))
	for _, args := range [][]string{nil, {"--agent", "claude"}} {
		code, out, errs := ask(home, false, "", append([]string{"install", "--project"}, args...)...)
		if code != 1 || out != "" || !strings.Contains(errs, "outra máquina") {
			t.Errorf("%v: %d %q %q", args, code, out, errs)
		}
	}
	if _, err := os.Stat(filepath.Join(real, "skills")); err == nil {
		t.Fatal("gravou pelo link")
	}
}

// A pasta do usuário num compartilhamento é escolha dele.
func TestSkillUpdateRemoteHome(t *testing.T) {
	home, _ := skillDirs(t)
	real := t.TempDir()
	remoteLink(t, real, filepath.Join(home, ".claude"))
	installAt(t, real, "skills", "0.1.0")
	code, out, errs := ask(home, false, "", "update")
	if v, _ := skill.InstalledVersion(filepath.Join(real, "skills")); code != 0 || out == "" || v != "1.0.0" {
		t.Fatalf("%d %q %q %q", code, out, errs, v)
	}
}

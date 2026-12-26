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

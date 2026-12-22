package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/BrendownFerreira/deployer/skill"
)

// config com uma chave que esta versão não conhece: em geral foi escrito para uma versão mais nova
func futureConfig(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "deployer.json")
	if err := os.WriteFile(p, []byte(`{"targets":{"t":{"type":"local","path":"dst","futuro":{}}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestUnknownKeyTellsToUpdate(t *testing.T) {
	cfg := futureConfig(t)
	for _, args := range [][]string{{"plan", "t"}, {"push", "t", "--yes"}, {"validate"}} {
		t.Run(args[0], func(t *testing.T) {
			args := append(args, "-c", cfg)
			code, _, errs := runEnv(updEnv(t, "v1.4.0"), args...)
			for _, want := range []string{"futuro", "atualize o deployer: https://github.com/BrendownFerreira/deployer/releases/latest", "deployer v1.4.0 disponível (você usa v1.2.0)"} {
				if code != 2 || !strings.Contains(errs, want) {
					t.Errorf("código %d, falta %q em: %s", code, want, errs)
				}
			}
			code, out, _ := runEnv(updEnv(t, "v1.4.0"), append(args, "--json")...)
			if u, _ := jsonOf(t, out)["update"].(map[string]any); code != 2 || u["latest"] != "1.4.0" {
				t.Errorf("--json: código %d, saída %s", code, out)
			}
		})
	}
}

// erro de config que atualizar não resolve não fala em atualizar
func TestOtherConfigErrorDoesNotTellToUpdate(t *testing.T) {
	p := filepath.Join(t.TempDir(), "deployer.json")
	_ = os.WriteFile(p, []byte(`{"targets":{"t":{"type":"local"}}}`), 0o644)
	code, _, errs := runEnv(updEnv(t, "v1.4.0"), "validate", "-c", p)
	if code != 2 || !strings.Contains(errs, "path") || strings.Contains(errs, "atualize") || strings.Contains(errs, "disponível") {
		t.Fatalf("código %d, stderr %s", code, errs)
	}
}

func TestSkillMissingHint(t *testing.T) {
	f := setup(t, nil)
	t.Chdir(t.TempDir())
	has := func(root, ci string, args ...string) bool {
		env := skillEnv(root)
		env.Getenv = func(k string) string {
			if k == "CI" {
				return ci
			}
			return os.Getenv(k)
		}
		code, out, errs := runEnv(env, append(args, "-c", f.cfg)...)
		if code != 0 {
			t.Fatalf("%v: código %d: %s", args, code, errs)
		}
		if !slices.Contains(args, "--json") {
			return strings.Contains(errs, "skill")
		}
		return slices.ContainsFunc(jsonOf(t, out)["warnings"].([]any), func(x any) bool { return strings.Contains(x.(string), "deployer skill install") })
	}
	none, inst := t.TempDir(), t.TempDir()
	if _, err := skill.Install(inst, "9.0.0"); err != nil {
		t.Fatal(err)
	}
	if !has(none, "", "plan", "local", "--json") || !has(none, "", "validate", "--json") {
		t.Error("sem skill, plan e validate --json deveriam recomendá-la")
	}
	if has(none, "", "plan", "local") {
		t.Error("em texto (pessoa) não recomenda")
	}
	if has(none, "true", "plan", "local", "--json") {
		t.Error("em CI não recomenda")
	}
	if has(inst, "", "plan", "local", "--json") {
		t.Error("com a skill instalada não recomenda")
	}
	if has("", "", "plan", "local", "--json") {
		t.Error("sem SkillDir não recomenda")
	}
	if has(none, "", "push", "local", "--yes", "--json") {
		t.Error("push não recomenda: o plan já recomendou")
	}
	if _, err := skill.Install(skill.ProjectDir(), "9.0.0"); err != nil {
		t.Fatal(err)
	}
	if has(none, "", "plan", "local", "--json") {
		t.Error("com a skill no projeto não recomenda")
	}
}

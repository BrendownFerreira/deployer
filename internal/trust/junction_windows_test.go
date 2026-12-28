package trust

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/BrendownFerreira/deployer/internal/config"
)

// O EvalSymlinks do Go não segue junction, mas o scan segue: sem Resolve, a pasta de fora iria sem confiança.
func TestAssessSourceJunction(t *testing.T) {
	for _, src := range []string{"j", "j/sub"} {
		cfg, data := load(t, "", `{"source":"`+src+`","targets":{"r":{"type":"sftp","host":"h","user":"u","path":"/p"}}}`)
		mk := func(name, target string) {
			if out, err := exec.Command("cmd", "/c", "mklink", "/J", filepath.Join(cfg.Dir, name), target).CombinedOutput(); err != nil {
				t.Fatalf("mklink: %v %s", err, out)
			}
		}
		out := t.TempDir()
		mk("j", out)
		if s, err := Assess(cfg, data); err != nil || s.SourceOutside == "" {
			t.Errorf("%s: junction para fora passou: %+v, %v", src, s, err)
		}
	}
	cfg, data := load(t, "", `{"source":"j","targets":{"r":{"type":"sftp","host":"h","user":"u","path":"/p"}}}`)
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", filepath.Join(cfg.Dir, "j"), filepath.Join(cfg.Dir, "src")).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v %s", err, out)
	}
	if s, err := Assess(cfg, data); err != nil || s.Sensitive {
		t.Errorf("junction para dentro não é sensível: %+v, %v", s, err)
	}
}

// O projeto aberto por uma pasta que é link não fica sensível por isso.
func TestAssessProjectBehindJunction(t *testing.T) {
	const body = `{"targets":{"r":{"type":"sftp","host":"h","user":"u","path":"/p"}}}`
	cfg, data := load(t, "", body)
	link := filepath.Join(t.TempDir(), "proj")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, cfg.Dir).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v %s", err, out)
	}
	cfg, err := config.Load(filepath.Join(link, "deployer.json"))
	if err != nil {
		t.Fatal(err)
	}
	if s, err := Assess(cfg, data); err != nil || s.Sensitive {
		t.Errorf("%+v, %v", s, err)
	}
}

// "~" na key vale a home, como no transporte: um link do repositório clonado lá pode levar a outra máquina.
func TestAssessHomeKey(t *testing.T) {
	cfg, data := load(t, "", `{"source":"src","targets":{"r":{"type":"sftp","host":"h","user":"u","path":"/p","key":"~/repo/rede/k"}}}`)
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	if s, err := Assess(cfg, data); err != nil || s.Sensitive {
		t.Errorf("key comum na home: %+v, %v", s, err)
	}
	if err := os.Mkdir(filepath.Join(home, "repo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(`\\host.invalid\share`, filepath.Join(home, "repo", "rede")); err != nil {
		t.Skip("symlink não permitido:", err)
	}
	if s, err := Assess(cfg, data); err != nil || !s.Sensitive || s.Targets[0].RemoteKey != "~/repo/rede/k" {
		t.Errorf("key por link de rede: %+v, %v", s, err)
	}
	cfg, data = load(t, "", `{"source":"src","targets":{"r":{"type":"sftp","host":"h","user":"u","path":"/p","key_file":"~/repo/rede/k"}}}`)
	if s, err := Assess(cfg, data); err != nil || !s.Sensitive || s.Targets[0].RemoteKey != "~/repo/rede/k" {
		t.Errorf("key_file por link de rede: %+v, %v", s, err)
	}
}

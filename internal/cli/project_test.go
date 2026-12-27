package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func projectSetup(t *testing.T) fx {
	return setup(t, func(cfg, tg map[string]any) {
		cfg["projects"] = obj{
			"site": obj{"targets": []string{"local"}, "to": "site", "send_as": obj{".env.prod": ".env"}, "hooks": obj{"local": obj{"before": []string{"echo oi"}}}},
			"api":  obj{"targets": []string{"vps"}, "path": "../api"},
		}
		cfg["targets"].(map[string]any)["vps"] = obj{"type": "sftp", "host": "${DEP_T_NAO_EXISTE}", "user": "u", "path": "/p"}
	})
}

func TestValidateProjects(t *testing.T) {
	f := projectSetup(t)
	write(t, filepath.Join(f.src, ".env"), "x") // com send_as, o .env daqui não é conflito: a ordem escrita vence
	code, out, errs := run(t, false, "validate", "-c", f.cfg)
	if code != 0 || !strings.Contains(out, "2 projeto(s): api, site") {
		t.Fatalf("código %d: %s %s", code, out, errs)
	}
	if code, _, errs := run(t, false, "validate", "--target", "local", "-c", f.cfg); code != 0 {
		t.Errorf("local: %d %s", code, errs)
	}
	if code, _, errs := run(t, false, "validate", "--target", "vps", "-c", f.cfg); code != 2 || !strings.Contains(errs, "DEP_T_NAO_EXISTE") || !strings.Contains(errs, `projeto "api"`) {
		t.Errorf("vps: %d %s", code, errs)
	}
	if code, _, errs := run(t, false, "validate", "--target", "nada", "-c", f.cfg); code != 2 || !strings.Contains(errs, `"nada"`) {
		t.Errorf("nada: %d %s", code, errs)
	}
}

func TestValidateProjectRules(t *testing.T) {
	f := setup(t, func(cfg, tg map[string]any) {
		cfg["projects"] = obj{"site": obj{"targets": []string{"local"}, "exclude": []string{"["}}}
	})
	if code, _, errs := run(t, false, "validate", "-c", f.cfg); code != 2 || !strings.Contains(errs, `projeto "site"`) {
		t.Fatalf("%d %s", code, errs)
	}
}

func TestTrustProjects(t *testing.T) {
	f := projectSetup(t)
	code, out, errs := run(t, false, "trust", "-c", f.cfg)
	for _, s := range []string{"projeto site", "projeto api", "echo oi", "send_as: .env.prod → .env", "${DEP_T_NAO_EXISTE} em host"} {
		if code != 0 || !strings.Contains(out, s) {
			t.Errorf("código %d, falta %q: %s %s", code, s, out, errs)
		}
	}
}

// Enquanto o envio de projetos não existe, nenhum comando pode enviar nada nem rodar um hook.
func TestProjectsNotSentYet(t *testing.T) {
	f := projectSetup(t)
	for _, args := range [][]string{{"plan", "local"}, {"push", "local", "--yes"}, {"pull", "local", "--yes"}, {"explain", "a.txt"}} {
		code, out, errs := run(t, false, append(args, "-c", f.cfg)...)
		if code != 2 || !strings.Contains(errs, "projects") || strings.Contains(out, "echo oi") {
			t.Errorf("%v: %d %s %s", args, code, out, errs)
		}
	}
	if _, err := os.Stat(f.dst); err == nil {
		t.Error("algo foi enviado")
	}
}

// O source pode voltar para a pasta do config com o path fora dela: o resumo diz de onde sai cada arquivo.
func TestTrustShowsProjectFolder(t *testing.T) {
	f := setup(t, func(cfg, tg map[string]any) {
		cfg["projects"] = obj{
			"fora":   obj{"targets": []string{"local"}, "path": "../segredos", "source": "../src", "send_as": obj{"id_rsa": "x"}},
			"dentro": obj{"targets": []string{"local"}, "send_as": obj{"a": "b"}},
		}
	})
	code, out, errs := run(t, false, "trust", "-c", f.cfg)
	if dir := filepath.Join(filepath.Dir(f.src), "segredos"); code != 0 || strings.Count(out, "pasta do projeto: ") != 1 || !strings.Contains(out, "projeto fora:\npasta do projeto: "+dir+"\n") {
		t.Fatalf("código %d: %s %s", code, out, errs)
	}
}

package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// O arquivo do env_file mora no projeto e pode ter senha: não sobe, nem com um "!" no exclude.
func TestEnvFileNeverSent(t *testing.T) {
	name := "conf/.env.deploy"
	if runtime.GOOS == "windows" {
		name = "CONF/.Env.deploy" // o mesmo arquivo, escrito com outras maiúsculas
	}
	f := setup(t, func(cfg, tg map[string]any) {
		cfg["env_file"] = name
		cfg["exclude"] = []string{"!.env.deploy"}
		tg["path"] = "${DEP_T_DST}"
	})
	write(t, filepath.Join(f.src, "conf", ".env.deploy"), "DEP_T_DST="+f.dst+"\n")
	write(t, filepath.Join(f.src, "conf", "b.txt"), "b")
	trustCfg(t, f.cfg)
	if code, out, errs := run(t, false, "push", "local", "--yes", "-c", f.cfg); code != 0 {
		t.Fatalf("código %d: %s %s", code, out, errs)
	}
	if _, err := os.Stat(filepath.Join(f.dst, "conf", "b.txt")); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(filepath.Join(f.dst, "conf", ".env.deploy")); err == nil {
		t.Error("o env_file foi enviado")
	}
}

// O arquivo escolhe servidor e comandos: mudar o conteúdo dele pede confiança de novo.
func TestEnvFileChangeAsksTrust(t *testing.T) {
	f := setup(t, func(cfg, tg map[string]any) {
		cfg["env_file"] = ".env.deploy"
		tg["path"] = "${DEP_T_DST}"
	})
	env := filepath.Join(f.src, ".env.deploy")
	write(t, env, "DEP_T_DST="+f.dst+"\n")
	if code, out, _ := run(t, false, "trust", "-c", f.cfg); code != 0 || !strings.Contains(out, "env_file: .env.deploy") || strings.Contains(out, f.dst) {
		t.Fatalf("código %d: %s", code, out)
	}
	if code, _, errs := run(t, false, "plan", "local", "-c", f.cfg); code != 0 {
		t.Fatalf("código %d: %s", code, errs)
	}
	write(t, env, "DEP_T_DST="+f.dst+"2\n")
	if code, _, errs := run(t, false, "plan", "local", "-c", f.cfg); code != 2 || !strings.Contains(errs, "não confiável") {
		t.Fatalf("código %d: %s", code, errs)
	}
}

// Sozinho, sem nenhuma ${VAR}, ele já é lido: pede confiança como o resto.
func TestEnvFileAloneIsSensitive(t *testing.T) {
	f := setup(t, func(cfg, tg map[string]any) {
		cfg["env_file"] = ".env.deploy"
		tg["type"], tg["host"], tg["user"], tg["path"] = "sftp", "127.0.0.1", "u", "/p"
	})
	if code, _, errs := run(t, false, "plan", "local", "-c", f.cfg+""); code == 2 {
		t.Fatalf("confiado no setup: %s", errs)
	}
	untrust(t)
	if code, _, errs := run(t, false, "plan", "local", "-c", f.cfg); code != 2 || !strings.Contains(errs, "não confiável") {
		t.Fatalf("código %d: %s", code, errs)
	}
}

// A senha lida do arquivo não aparece na saída de um hook.
func TestEnvFilePasswordIsMasked(t *testing.T) {
	f := setup(t, func(cfg, tg map[string]any) {
		cfg["env_file"] = ".env.deploy"
		tg["passphrase_env"] = "DEP_T_PW"
		tg["type"], tg["host"], tg["user"], tg["path"] = "sftp", "127.0.0.1", "u", "/p"
		tg["port"] = 1
		tg["hooks"] = obj{"local": obj{"before": []string{"echo vazou-s3nha"}}}
	})
	write(t, filepath.Join(f.src, ".env.deploy"), "DEP_T_PW=vazou-s3nha\n")
	trustCfg(t, f.cfg)
	_, out, errs := run(t, false, "push", "local", "--yes", "-c", f.cfg)
	if !strings.Contains(out+errs, "***") || strings.Contains(strings.ReplaceAll(out+errs, "echo vazou-s3nha", ""), "vazou-s3nha") {
		t.Fatalf("%s\n%s", out, errs)
	}
}

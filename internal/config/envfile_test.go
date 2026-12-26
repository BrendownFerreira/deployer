package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestParseEnvFile(t *testing.T) {
	got, err := parseEnv([]byte("\xef\xbb\xbf# servidor\r\nA=1\r\n\r\nexport B = dois \nC=\"a b # c\" # nota\nD='x\"y'\nE=pa#ss=1\nF=v # nota\nG=\nH= # nota\nI=#x\nJ=${A}\\n\nA=2"))
	if err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{"A": "2", "B": "dois", "C": "a b # c", "D": `x"y`, "E": "pa#ss=1", "F": "v", "G": "", "H": "", "I": "#x", "J": `${A}\n`} {
		if v, ok := got[k]; !ok || v != want {
			t.Errorf("%s = %q (%v), queria %q", k, v, ok, want)
		}
	}
	// o erro diz a linha e nunca o conteúdo, que pode ser senha
	for in, want := range map[string]string{
		"A=1\nsegredo": "linha 2", "1A=segredo": "linha 1", "A=\"segredo": "aspas", "A='x' segredo": "aspas",
		"A=\xff\xfesegredo": "UTF-8", "A=s\x00egredo": "UTF-8",
	} {
		if _, err := parseEnv([]byte(in)); err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "segredo") {
			t.Errorf("%q: %v", in, err)
		}
	}
}

func envCfg(t *testing.T, body, env string) (*Config, error) {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "deployer.json")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if env != "" {
		if err := os.WriteFile(filepath.Join(dir, ".env.deploy"), []byte(env), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return Load(p)
}

const envBody = `{"env_file":".env.deploy","source":"${DEP_T_SRC}","targets":{
 "p":{"type":"ftp","host":"${DEP_T_HOST}","user":"u","path":"/p","port":"${DEP_T_PORT}","password_env":"DEP_T_PW"}}}`

func TestEnvFileFeedsConfig(t *testing.T) {
	t.Setenv("DEP_T_HOST", "do-terminal") // o terminal vence o arquivo
	cfg, err := envCfg(t, envBody, "DEP_T_SRC=dist\nDEP_T_HOST=do-arquivo\nDEP_T_PORT=2121\nDEP_T_PW=s3nha\nDEPLOYER_SSH_KEY=/tmp/outra\n")
	if err != nil {
		t.Fatal(err)
	}
	tg, err := cfg.Target("p")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(cfg.Source) != "dist" || tg.Host != "do-terminal" || tg.Port != 2121 || tg.Getenv("DEP_T_PW") != "s3nha" {
		t.Errorf("source %q host %q porta %d senha %q", cfg.Source, tg.Host, tg.Port, tg.Getenv("DEP_T_PW"))
	}
	if v := tg.Getenv("DEPLOYER_SSH_KEY"); v != "" { // o arquivo só vale para o que o config cita
		t.Errorf("chave trocada pelo arquivo: %q", v)
	}
	if _, ok := os.LookupEnv("DEP_T_PW"); ok {
		t.Error("o arquivo mudou o ambiente do processo")
	}
}

func TestEnvFileMissing(t *testing.T) {
	t.Setenv("DEP_T_SRC", ".")
	t.Setenv("DEP_T_PORT", "21")
	cfg, err := envCfg(t, envBody, "") // no CI o arquivo não existe: valem as variáveis de lá
	if err != nil {
		t.Fatal(err)
	}
	if _, err = cfg.Target("p"); err == nil || !strings.Contains(err.Error(), "DEP_T_HOST") || !strings.Contains(err.Error(), `o env_file ".env.deploy" não existe`) {
		t.Errorf("%v", err)
	}
	cfg, err = envCfg(t, envBody, "OUTRA=1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = cfg.Target("p"); err == nil || !strings.Contains(err.Error(), `nem no env_file ".env.deploy"`) {
		t.Errorf("%v", err)
	}
}

func TestEnvFileRefused(t *testing.T) {
	const tg = `,"targets":{"p":{"type":"sftp","host":"h","user":"u","path":"/p"}}}`
	cases := map[string]string{`{"env_file":"."` + tg: "não é um arquivo", `{"env_file":"${HOME}/x"` + tg: "não aceita ${", `{"env_file":""` + tg: "env_file"}
	if runtime.GOOS == "windows" {
		cases[`{"env_file":"\\\\host.invalid\\s\\x"`+tg] = "outra máquina" // ler já conectaria, antes da confiança
	}
	for body, want := range cases {
		if _, err := envCfg(t, body, ""); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", body, err)
		}
	}
	if _, err := envCfg(t, `{"env_file":".env.deploy"`+tg, "A=1\nsegredo"); err == nil || !strings.Contains(err.Error(), "linha 2") {
		t.Errorf("%v", err)
	}
}

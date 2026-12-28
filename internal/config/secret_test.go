package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func loadSecret(t *testing.T, dir, fields string) (*Config, error) {
	t.Helper()
	p := filepath.Join(dir, "deployer.json")
	if err := os.WriteFile(p, []byte(`{"targets":{"p":{"type":"sftp","host":"h","user":"u","path":"/p"`+fields+`}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	return Load(p)
}

// Cada forma de escrever a senha e a frase chega ao login com o mesmo valor.
func TestSecretForms(t *testing.T) {
	dir, home := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("DEP_T_SEC", "s3nha fixa")
	for f, s := range map[string]string{filepath.Join(dir, "lf"): "s3nha fixa\n", filepath.Join(home, "crlf"): "\ufeffs3nha fixa\r\n"} {
		if err := os.WriteFile(f, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, field := range []string{"password", "passphrase"} {
		for name, v := range map[string]string{
			"texto":   `,"` + field + `":"s3nha fixa"`,
			"var":     `,"` + field + `":"${DEP_T_SEC}"`,
			"arquivo": `,"` + field + `_file":"lf"`,
			"home":    `,"` + field + `_file":"~/crlf"`,
			"env":     `,"` + field + `_env":"DEP_T_SEC"`,
		} {
			cfg, err := loadSecret(t, dir, v)
			if err != nil {
				t.Fatalf("%s %s: %v", field, name, err)
			}
			tg := cfg.Targets["p"]
			get := tg.LoginPassword
			if field == "passphrase" {
				get = tg.LoginPassphrase
			}
			if got, err := get(tg.Getenv); err != nil || got != "s3nha fixa" {
				t.Errorf("%s %s: %q, %v", field, name, got, err)
			}
		}
	}
}

// Só a quebra de linha do fim sai: espaço e linha do meio podem ser da senha.
func TestSecretFileKeepsRest(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "f"), []byte(" a\nb \n\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadSecret(t, dir, `,"password_file":"f"`)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := cfg.Targets["p"].LoginPassword(os.Getenv); err != nil || got != " a\nb \n" {
		t.Fatalf("%q, %v", got, err)
	}
}

func TestSecretFileErrors(t *testing.T) {
	dir := t.TempDir()
	for f, s := range map[string]string{"vazio": "\n", "grande": strings.Repeat("x", 64<<10+1), "utf16": "\xff\xfes\x00e\x00g\x00"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"falta", ".", "vazio", "grande", "utf16"} {
		cfg, err := loadSecret(t, dir, `,"password_file":"`+f+`"`)
		if err != nil {
			t.Fatalf("%s: o arquivo só é lido no login: %v", f, err)
		}
		if _, err := cfg.Targets["p"].LoginPassword(os.Getenv); err == nil || !strings.Contains(err.Error(), "password_file") || len(err.Error()) > 1000 {
			t.Errorf("%s: %v", f, err)
		}
	}
}

func TestSecretOneFormOnly(t *testing.T) {
	for _, c := range [][2]string{{"password", "password_file"}, {"password", "password_env"}, {"password_file", "password_env"},
		{"passphrase", "passphrase_file"}, {"passphrase_file", "passphrase_env"}, {"key", "key_file"}} {
		_, err := loadSecret(t, t.TempDir(), `,"`+c[0]+`":"vazou-1","`+c[1]+`":"vazou-2"`)
		if err == nil || !strings.Contains(err.Error(), c[0]) || !strings.Contains(err.Error(), c[1]) || strings.Contains(err.Error(), "vazou") {
			t.Errorf("%v: %v", c, err)
		}
	}
}

// Nem um valor do tipo errado nem um ${...} malformado põem a senha na mensagem.
func TestSecretNotInConfigErrors(t *testing.T) {
	for _, v := range []string{`,"password":["vazou-1"]`, `,"password":48151623`, `,"password":"vazou-1${"`, `,"passphrase":{"vazou-1":1}`} {
		_, err := loadSecret(t, t.TempDir(), v)
		if err == nil || strings.Contains(err.Error(), "vazou") || strings.Contains(err.Error(), "48151623") {
			t.Errorf("%s: %v", v, err)
		}
	}
	cfg, err := loadSecret(t, t.TempDir(), `,"password":"${DEP_T_NAO_EXISTE}"`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.Target("p"); err == nil || !strings.Contains(err.Error(), "DEP_T_NAO_EXISTE") {
		t.Fatalf("%v", err)
	}
}

// key_file parte da pasta do config, como os outros arquivos; key segue como sempre foi.
func TestKeyFile(t *testing.T) {
	dir := t.TempDir()
	for v, want := range map[string]string{`,"key_file":"k/id"`: filepath.Join(dir, "k", "id"), `,"key_file":"~/id"`: "~/id", `,"key":"k/id"`: "k/id"} {
		cfg, err := loadSecret(t, dir, v)
		if err != nil {
			t.Fatal(err)
		}
		if got := cfg.Targets["p"].Key; got != want {
			t.Errorf("%s: %q, esperava %q", v, got, want)
		}
	}
}

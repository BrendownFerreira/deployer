package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/BrendownFerreira/deployer/internal/paths"
)

// LoginPassword é a senha do alvo, venha do texto, do arquivo ou da variável; vazia se nenhum foi escrito.
// Só depois da confiança: o arquivo pode ser qualquer um desta máquina.
func (t *Target) LoginPassword(getenv func(string) string) (string, error) {
	return secret("password_file", t.Password, t.PasswordFile, t.PasswordEnv, getenv)
}

// LoginPassphrase é a frase da chave, como LoginPassword.
func (t *Target) LoginPassphrase(getenv func(string) string) (string, error) {
	return secret("passphrase_file", t.Passphrase, t.PassphraseFile, t.PassphraseEnv, getenv)
}

// secret lê o arquivo quando há um. Os erros trazem o campo, nunca o conteúdo.
func secret(field, text, file, env string, getenv func(string) string) (string, error) {
	switch {
	case text != "":
		return text, nil
	case env != "":
		return getenv(env), nil
	case file == "":
		return "", nil
	}
	fi, err := os.Stat(file)
	if err != nil {
		return "", fmt.Errorf("%s: %w", field, err)
	}
	if !fi.Mode().IsRegular() {
		return "", fmt.Errorf("%s: %s não é um arquivo", field, file)
	}
	f, err := os.Open(file)
	if err != nil {
		return "", fmt.Errorf("%s: %w", field, err)
	}
	defer f.Close()
	const limit = 64 << 10
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return "", fmt.Errorf("%s: %w", field, err)
	}
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	b = bytes.TrimSuffix(bytes.TrimSuffix(b, []byte("\n")), []byte("\r"))
	switch {
	case len(b) > limit:
		return "", fmt.Errorf("%s: %s passa de 64 KiB", field, file)
	case len(b) == 0:
		return "", fmt.Errorf("%s: %s está vazio", field, file)
	case !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0: // o ">" do PowerShell 5 grava UTF-16
		return "", fmt.Errorf("%s: %s não é um texto UTF-8", field, file)
	}
	return string(b), nil
}

// checkSecrets recusa duas formas do mesmo segredo: não há uma que vença.
func (t *Target) checkSecrets() error {
	for _, g := range [][]struct{ name, v string }{
		{{"password", t.Password}, {"password_file", t.PasswordFile}, {"password_env", t.PasswordEnv}},
		{{"passphrase", t.Passphrase}, {"passphrase_file", t.PassphraseFile}, {"passphrase_env", t.PassphraseEnv}},
		{{"key", t.Key}, {"key_file", t.KeyFile}},
	} {
		var set []string
		for _, f := range g {
			if f.v != "" {
				set = append(set, f.name)
			}
		}
		if len(set) > 1 {
			return errors.New("use só um destes campos: " + strings.Join(set, ", "))
		}
	}
	return nil
}

// resolveSecrets faz os arquivos partirem da pasta do config. key não muda: sempre partiu da pasta do comando.
func (c *Config) resolveSecrets(t *Target) {
	home, _ := os.UserHomeDir()
	for _, p := range []*string{&t.PasswordFile, &t.PassphraseFile} {
		*p = c.Resolve(paths.ExpandHome(*p, home))
	}
	if t.KeyFile != "" {
		if t.Key = t.KeyFile; paths.ExpandHome(t.Key, c.Dir) == t.Key { // o "~" fica para quem abre a chave
			t.Key = c.Resolve(t.Key)
		}
		t.KeyFile = t.Key
	}
}

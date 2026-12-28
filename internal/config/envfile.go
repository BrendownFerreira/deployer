package config

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/BrendownFerreira/deployer/internal/paths"
)

// envVars são as variáveis do env_file, consultadas depois das do processo.
type envVars struct {
	vals map[string]string
	hint string // completa a mensagem de variável não definida
}

func (e envVars) lookup(name string) (string, bool) {
	if v, ok := os.LookupEnv(name); ok {
		return v, true
	}
	v, ok := e.vals[name]
	return v, ok
}

// over junta e com o env_file da raiz: o do projeto vence.
func (e envVars) over(root envVars) envVars {
	vals := maps.Clone(root.vals)
	if vals == nil {
		vals = map[string]string{}
	}
	maps.Copy(vals, e.vals)
	return envVars{vals, cmp.Or(e.hint, root.hint)}
}

func (e envVars) explain(err error) error {
	if errors.As(err, new(errUndefined)) {
		return fmt.Errorf("%w%s", err, e.hint)
	}
	return err
}

// loadEnv lê o env_file e guarda em c o caminho e o conteúdo. Roda antes da confiança: não toca em outra máquina.
// Arquivo ausente não é erro: no CI as variáveis vêm do próprio ambiente.
func (c *Config) loadEnv() (envVars, error) {
	if c.EnvFile == "" {
		return envVars{}, nil
	}
	c.EnvName = c.EnvFile
	if strings.Contains(c.EnvName, "${") {
		return envVars{}, errors.New("não aceita ${...}: é ele que dá valor às variáveis")
	}
	c.EnvFile = resolveIn(c.Dir, c.EnvName)
	if paths.Remote(c.Base, c.EnvFile) {
		return envVars{}, fmt.Errorf("%q fica em outra máquina; use um arquivo desta", c.EnvName)
	}
	fi, err := os.Stat(c.EnvFile)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return envVars{hint: fmt.Sprintf(", e o env_file %q não existe", c.EnvName)}, nil
	case err != nil:
		return envVars{}, err
	case !fi.Mode().IsRegular():
		return envVars{}, fmt.Errorf("%q não é um arquivo", c.EnvName)
	}
	f, err := os.Open(c.EnvFile)
	if err != nil {
		return envVars{}, err
	}
	defer f.Close()
	const limit = 1 << 20
	if c.EnvData, err = io.ReadAll(io.LimitReader(f, limit+1)); err != nil {
		return envVars{}, err
	}
	if len(c.EnvData) > limit {
		return envVars{}, fmt.Errorf("%q passa de 1 MiB", c.EnvName)
	}
	vals, err := parseEnv(c.EnvData)
	if err != nil {
		return envVars{}, fmt.Errorf("%q: %w", c.EnvName, err)
	}
	return envVars{vals, fmt.Sprintf(" no terminal nem no env_file %q", c.EnvName)}, nil
}

// parseEnv lê linhas NOME=valor. O valor é literal: sem escape e sem trocar ${...}; a última linha de um nome
// vence. Os erros citam só o número da linha, porque o conteúdo pode ser senha.
func parseEnv(data []byte) (map[string]string, error) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 { // o ">" do PowerShell 5 grava UTF-16
		return nil, errors.New("não é um texto UTF-8")
	}
	vals := map[string]string{}
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' {
			continue
		}
		name, val, ok := strings.Cut(line, "=")
		name = strings.TrimSpace(strings.TrimPrefix(name, "export "))
		if names, err := VarNames("${" + name + "}"); !ok || err != nil || len(names) != 1 || names[0] != name {
			return nil, fmt.Errorf("linha %d: use NOME=valor", i+1)
		}
		if v := strings.TrimSpace(val); v != "" && (v[0] == '"' || v[0] == '\'') {
			in, rest, closed := strings.Cut(v[1:], v[:1])
			if rest = strings.TrimSpace(rest); !closed || rest != "" && rest[0] != '#' {
				return nil, fmt.Errorf("linha %d: aspas sem fechar, ou texto depois delas", i+1)
			}
			vals[name] = in
			continue
		}
		for j := 1; j < len(val); j++ { // " #" começa um comentário; "pa#ss" não
			if val[j] == '#' && (val[j-1] == ' ' || val[j-1] == '\t') {
				val = val[:j-1]
				break
			}
		}
		vals[name] = strings.TrimSpace(val)
	}
	return vals, nil
}

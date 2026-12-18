// Package trust decide se um deployer.json é sensível (hooks, files, ${VAR}, source fora da pasta),
// calcula seu hash e guarda os hashes confiáveis em trust.json.
package trust

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/BrendownFerreira/deployer/internal/config"
)

type Var struct{ Field, Name string }

type TargetSummary struct {
	Name  string
	Hooks config.Hooks
	Files map[string]string
	Vars  []Var
}

type Summary struct {
	Sensitive     bool
	SourceOutside string
	Vars          []Var // da raiz: só source
	Targets       []TargetSummary
}

// Hash é o SHA-256 do conteúdo com CRLF normalizado para LF.
func Hash(data []byte) string {
	sum := sha256.Sum256(bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n")))
	return hex.EncodeToString(sum[:])
}

// walk coleta as variáveis das strings de v, com o caminho do campo.
func walk(path string, v any, out *[]Var) error {
	switch x := v.(type) {
	case string:
		names, err := config.VarNames(x)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		for _, n := range names {
			*out = append(*out, Var{path, n})
		}
	case []any:
		for i, e := range x {
			if err := walk(fmt.Sprintf("%s[%d]", path, i), e, out); err != nil {
				return err
			}
		}
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if err := walk(path+"."+k, x[k], out); err != nil {
				return err
			}
		}
	}
	return nil
}

// Assess resume o que o config tem de sensível. Hooks vêm crus de cfg; Files e Vars, dos bytes.
func Assess(cfg *config.Config, data []byte) (Summary, error) {
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		return Summary{}, err
	}
	var s Summary
	if err := walk("source", raw["source"], &s.Vars); err != nil {
		return Summary{}, err
	}
	if rel, err := filepath.Rel(cfg.Dir, cfg.Source); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		s.SourceOutside = cfg.Source
	}
	rawT, _ := raw["targets"].(map[string]any)
	names := make([]string, 0, len(cfg.Targets))
	for n := range cfg.Targets {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		g := TargetSummary{Name: n, Hooks: cfg.Targets[n].Hooks}
		fields, _ := rawT[n].(map[string]any)
		keys := make([]string, 0, len(fields))
		for k := range fields {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			switch k {
			case "tls": // não é expandido
			case "files":
				files, _ := fields[k].(map[string]any)
				fk := make([]string, 0, len(files))
				for name := range files { // só os valores são expandidos
					fk = append(fk, name)
				}
				sort.Strings(fk)
				for _, name := range fk {
					if v, ok := files[name].(string); ok {
						if g.Files == nil {
							g.Files = map[string]string{}
						}
						g.Files[name] = v
					}
					if err := walk(fmt.Sprintf("files[%q]", name), files[name], &g.Vars); err != nil {
						return Summary{}, err
					}
				}
			default:
				if err := walk(k, fields[k], &g.Vars); err != nil {
					return Summary{}, err
				}
			}
		}
		if !g.Hooks.Empty() || len(g.Files) > 0 || len(g.Vars) > 0 {
			s.Targets = append(s.Targets, g)
		}
	}
	s.Sensitive = s.SourceOutside != "" || len(s.Vars) > 0 || len(s.Targets) > 0
	return s, nil
}

func key(cfgPath string) string {
	if abs, err := filepath.Abs(cfgPath); err == nil {
		cfgPath = abs
	}
	return filepath.Clean(cfgPath)
}

// readStore lê trust.json; ausente ou corrompido vale como vazio.
func readStore(dir string) map[string]string {
	m := map[string]string{}
	if b, err := os.ReadFile(filepath.Join(dir, "trust.json")); err == nil && json.Unmarshal(b, &m) != nil {
		return map[string]string{}
	}
	return m
}

func Trusted(dir, cfgPath, hash string) bool {
	h, ok := readStore(dir)[key(cfgPath)]
	return ok && h == hash
}

func Record(dir, cfgPath, hash string) error {
	m := readStore(dir)
	m[key(cfgPath)] = hash
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "trust-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	err = f.Chmod(0o600)
	if err == nil {
		_, err = f.Write(b)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, filepath.Join(dir, "trust.json"))
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

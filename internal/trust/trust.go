// Package trust decide se um deployer.json é sensível (hooks, files, pull, ${VAR}, source fora da pasta),
// calcula seu hash e guarda os hashes confiáveis em trust.json.
package trust

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/paths"
	"github.com/BrendownFerreira/deployer/internal/transport"
)

type Var struct{ Field, Name string }

// PullSummary é uma origem do pull: de onde vem, no servidor, e onde é gravada nesta máquina.
type PullSummary struct {
	Name, From, To string
	Hooks          config.Hooks
}

type TargetSummary struct {
	Name   string
	Server string // para onde o alvo sftp/ftp vai, no texto cru; sozinho não torna o config sensível
	Hooks  config.Hooks
	Files  map[string]string
	Pull   []PullSummary // em ordem de nome
	Links  map[string]config.Link
	Owner  []config.OwnerRule // permissions.owner, na ordem em que vale
	Vars   []Var
	// LocalPath: path de alvo local (texto cru se tiver ${); todo alvo local é sensível, pois um path
	// dentro do projeto (.git/hooks) também executa código depois
	LocalPath string
	// RemoteKey: key que mora em outra máquina (UNC); só ler o arquivo já entrega a conta do Windows ao host
	RemoteKey string
	// SecretFiles: password_file e passphrase_file, como estão no config (Name é o caminho)
	SecretFiles []Var
}

type Summary struct {
	Sensitive     bool
	EnvFile       string // como está no config
	SourceOutside string
	Vars          []Var // da raiz: só source
	Targets       []TargetSummary
	Project       string    // com projects, o projeto deste resumo
	Dir           string    // a pasta do projeto, quando não é a do config: dela saem send_as, env_file e os hooks locais
	Projects      []Summary // com projects, um por projeto e alvo que tem algo sensível
}

// ConfigHash é o hash que a confiança guarda: o do arquivo e, com env_file, também o do conteúdo dele, que escolhe
// servidor e comandos. O NUL não existe num JSON válido, então os dois não se confundem.
func ConfigHash(cfg *config.Config, data []byte) string {
	if len(cfg.Projects) > 0 { // o da raiz e o de cada envio, sempre todos: nenhum passa pelo lugar de outro
		data = slices.Concat(data, []byte("\x00"), cfg.EnvData)
		for _, j := range cfg.Jobs() {
			data = slices.Concat(data, []byte("\x00"), j.Config.EnvData)
		}
		return Hash(data)
	}
	if cfg.EnvFile != "" {
		data = slices.Concat(data, []byte("\x00"), cfg.EnvData)
	}
	return Hash(data)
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

// pullFrom é a origem do pull, só para exibir. Com ${VAR} no path cru não limpa "..": apagaria a variável.
func pullFrom(local bool, root, p string) string {
	raw := strings.Contains(root, "${")
	switch {
	case !local && !raw:
		return transport.Join(root, p)
	case !local:
		return strings.TrimSuffix(root, "/") + "/" + p
	case !raw:
		return filepath.Join(root, p)
	}
	sep := string(filepath.Separator)
	return strings.TrimSuffix(filepath.FromSlash(root), sep) + sep + filepath.FromSlash(p)
}

// Assess resume o que o config tem de sensível. Hooks vêm crus de cfg; Files e Vars, dos bytes.
func Assess(cfg *config.Config, data []byte) (Summary, error) {
	if len(cfg.Projects) == 0 {
		return assess(cfg, data)
	}
	s := Summary{EnvFile: cfg.EnvName}
	for _, j := range cfg.Jobs() {
		p, err := assess(j.Config, j.Data)
		if err != nil {
			return Summary{}, err
		}
		if p.Sensitive {
			p.Project = j.Config.Project
			if j.Config.Dir != j.Config.Base {
				p.Dir = j.Config.Dir
			}
			s.Projects = append(s.Projects, p)
		}
	}
	s.Sensitive = s.EnvFile != "" || len(s.Projects) > 0
	return s, nil
}

func assess(cfg *config.Config, data []byte) (Summary, error) {
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		return Summary{}, err
	}
	s := Summary{EnvFile: cfg.EnvName}
	if err := walk("source", raw["source"], &s.Vars); err != nil {
		return Summary{}, err
	}
	// Resolve antes de tudo: resolver um caminho UNC já conecta ao host, com ${VAR} expandida no nome
	source, out := paths.Resolve(cfg.Base, cfg.Source)
	if !out {
		dir, derr := filepath.EvalSymlinks(cfg.Base)
		src, err := filepath.EvalSymlinks(existing(source))
		out = derr != nil || err != nil || outside(dir, src)
	}
	if out {
		s.SourceOutside = cfg.Source
		if r, _ := raw["source"].(string); strings.Contains(r, "${") {
			s.SourceOutside = r
		}
	}
	rawT, _ := raw["targets"].(map[string]any)
	names := make([]string, 0, len(cfg.Targets))
	for n := range cfg.Targets {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		t := cfg.Targets[n]
		g := TargetSummary{Name: n, Hooks: t.Hooks, Links: cfg.Symlinks}
		for _, p := range []*config.Permissions{cfg.Permissions, t.Permissions} {
			if p != nil {
				g.Owner = append(g.Owner, p.Owner...)
			}
		}
		fields, _ := rawT[n].(map[string]any)
		// password_env manda o valor dessa variável como senha ao host; cru, nunca o expandido por Load
		if r, _ := fields["password_env"].(string); r != "" && !strings.Contains(r, "${") {
			g.Vars = append(g.Vars, Var{"password_env", r})
		}
		if t.Type != "local" {
			g.Server = server(fields)
		}
		if t.Type == "local" {
			g.LocalPath = t.Path
			if r, _ := fields["path"].(string); strings.Contains(r, "${") {
				g.LocalPath = r
			}
		}
		if t.Type == "sftp" && t.Key != "" {
			home, _ := os.UserHomeDir()
			base, k := cfg.Base, paths.ExpandHome(t.Key, home)
			if k != t.Key {
				base = home // a própria home pode morar na rede: não é isso que o config escolheu
			}
			if paths.Remote(base, k) {
				if g.RemoteKey, _ = fields["key_file"].(string); g.RemoteKey == "" {
					g.RemoteKey, _ = fields["key"].(string)
				}
			}
		}
		for name := range t.Files {
			if g.Files == nil {
				g.Files = map[string]string{}
			}
			g.Files[name] = ""
		}
		if len(t.Pull) > 0 {
			root := t.Path
			if r, _ := fields["path"].(string); strings.Contains(r, "${") {
				root = r
			}
			for _, name := range slices.Sorted(maps.Keys(t.Pull)) {
				src := t.Pull[name]
				// To sem seguir links: ainda não há confiança
				g.Pull = append(g.Pull, PullSummary{name, pullFrom(t.Type == "local", root, src.Path), filepath.Join(cfg.Dir, src.To), src.Hooks})
			}
		}
		keys := make([]string, 0, len(fields))
		for k := range fields {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			switch k {
			case "tls": // não é expandido
			case "password_file", "passphrase_file":
				r, _ := fields[k].(string)
				g.SecretFiles = append(g.SecretFiles, Var{k, r})
				if err := walk(k, r, &g.Vars); err != nil {
					return Summary{}, err
				}
			case "files":
				files, _ := fields[k].(map[string]any)
				fk := make([]string, 0, len(files))
				for name := range files { // só os valores são expandidos
					fk = append(fk, name)
				}
				sort.Strings(fk)
				for _, name := range fk {
					if v, ok := files[name].(string); ok && g.Files != nil {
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
		if !g.Hooks.Empty() || len(g.Files) > 0 || len(g.Links) > 0 || len(g.Owner) > 0 || len(g.Pull) > 0 || len(g.Vars) > 0 || g.LocalPath != "" || g.RemoteKey != "" || len(g.SecretFiles) > 0 {
			s.Targets = append(s.Targets, g)
		}
	}
	s.Sensitive = s.EnvFile != "" || s.SourceOutside != "" || len(s.Vars) > 0 || len(s.Targets) > 0
	return s, nil
}

// server descreve o destino com o texto cru dos campos, cada um entre aspas: um valor não imita outro campo.
func server(fields map[string]any) string {
	out := fmt.Sprint(fields["type"])
	sep := " "
	for _, f := range [][2]string{{"host", "host"}, {"port", "porta"}, {"user", "usuário"}, {"path", "path"}} {
		if v := fields[f[0]]; v != nil {
			out += fmt.Sprintf("%s%s %q", sep, f[1], fmt.Sprint(v))
			sep = ", "
		}
	}
	return out
}

// existing é a parte de p que já existe: uma pasta de build que falta fica onde a pasta acima dela está. Um link
// quebrado existe para o Lstat, e o EvalSymlinks falha nele.
func existing(p string) string {
	for {
		_, err := os.Lstat(p)
		up := filepath.Dir(p)
		if !errors.Is(err, fs.ErrNotExist) || up == p {
			return p
		}
		p = up
	}
}

func outside(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	return err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func key(cfgPath string) string {
	if abs, err := filepath.Abs(cfgPath); err == nil {
		cfgPath = abs
	}
	cfgPath = filepath.Clean(cfgPath)
	if runtime.GOOS == "windows" { // como config.overlaps
		cfgPath = strings.ToLower(cfgPath)
	}
	return cfgPath
}

// readStore lê trust.json; ausente ou corrompido vale como vazio. Outro erro de leitura é devolvido.
func readStore(dir string) (map[string]string, error) {
	b, err := os.ReadFile(filepath.Join(dir, "trust.json"))
	m := map[string]string{}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return m, nil
	case err != nil:
		return nil, err
	case json.Unmarshal(b, &m) != nil || m == nil:
		return map[string]string{}, nil
	}
	return m, nil
}

func Trusted(dir, cfgPath, hash string) bool {
	m, err := readStore(dir)
	h, ok := m[key(cfgPath)]
	return err == nil && ok && h == hash
}

func Record(dir, cfgPath, hash string) error {
	m, err := readStore(dir)
	if err != nil {
		return err
	}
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
		// no Windows um antivírus com o arquivo aberto nega o rename por alguns instantes
		for i := 0; i < 10 && runtime.GOOS == "windows" && errors.Is(err, fs.ErrPermission); i++ {
			time.Sleep(30 * time.Millisecond)
			err = os.Rename(tmp, filepath.Join(dir, "trust.json"))
		}
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

// Package config carrega e valida o deployer.json.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/BrendownFerreira/deployer/schema"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// ErrConfig é embrulhado por todo erro de Load/Target (vira código de saída 2).
var ErrConfig = errors.New("config")

type ModePair struct {
	File string `json:"file"`
	Dir  string `json:"dir"`
}

type RuleValue struct{ Both, File, Dir string }

type Rule struct {
	Pattern string
	Value   RuleValue
}

type Permissions struct {
	Preset   string
	Defaults *ModePair
	Rules    []Rule // na ordem do arquivo
}

type Target struct {
	Name          string          `json:"-"`
	Type          string          `json:"type"`
	Host          string          `json:"host"`
	User          string          `json:"user"`
	Path          string          `json:"path"`
	Key           string          `json:"key"`
	PassphraseEnv string          `json:"passphrase_env"`
	PasswordEnv   string          `json:"password_env"`
	TLS           string          `json:"tls"`
	StateDir      string          `json:"state_dir"`
	Port          int             `json:"-"`    // de PortRaw: número, ou texto com ${VAR} expandido em Load
	PortRaw       json.RawMessage `json:"port"` // como está no arquivo
	Keep          int             `json:"keep"`
	Concurrency   int             `json:"concurrency"`
	Exclude       []string
	ExcludeVar    []bool `json:"-"` // exclude[i] tinha ${ (o valor expandido não vai para mensagens)
	Permissions   *Permissions
	Hooks         Hooks             `json:"hooks"`
	Files         map[string]string `json:"files"`
	Git           *Git              `json:"git"`
	Releases      *Releases         `json:"releases"`

	Run         Hooks    `json:"-"` // comandos expandidos; Hooks fica cru, para exibição
	HookSecrets []string `json:"-"` // valores expandidos nos hooks, para o filtro de segredos
	err         error    // variável não definida neste alvo
}

// HookList são comandos executados antes e depois do envio.
type HookList struct {
	Before []string `json:"before"`
	After  []string `json:"after"`
	// Test é só local (pulado por --skip-tests); Activated, Rollback e Undo são só remotos e de releases.
	Test      []string `json:"test"`
	Activated []string `json:"activated"`
	Rollback  []string `json:"rollback"`
	Undo      []string `json:"undo"`
}

func (l HookList) len() int {
	return len(l.Before) + len(l.After) + len(l.Test) + len(l.Activated) + len(l.Rollback) + len(l.Undo)
}

// Git publica o commit atual (git archive) em vez da pasta de trabalho.
type Git struct {
	Branch  string   `json:"branch"`  // vazio = qualquer ramo
	Include []string `json:"include"` // artefatos ignorados pelo git que vão junto (ex.: o build)
}

// Releases publica em releases/<id> com link current.
type Releases struct {
	Keep            int               `json:"keep"`
	RevisionFile    string            `json:"revision_file"`
	Shared          []string          `json:"shared"` // caminhos da release que são links para shared/
	Dirs            []string          `json:"dirs"`   // pastas criadas dentro de shared/
	Links           map[string]string `json:"links"`  // nome (em path) -> alvo relativo
	Checks          []Check           `json:"checks"`
	Tries           int               `json:"tries"`
	IntervalSeconds *int              `json:"interval_seconds"`
	Env             *Env              `json:"env"`
}

// Check é uma URL que precisa responder 200 depois da ativação; {release} vira o id.
type Check struct {
	URL           string `json:"url"`
	ReleaseHeader string `json:"release_header"`
}

// Env confere e monta shared/<File> contra Template.
type Env struct {
	Template string   `json:"template"` // relativo à origem
	File     string   `json:"file"`     // relativo a shared/ (padrão .env)
	Local    string   `json:"local"`    // relativo ao deployer.json (padrão .env)
	Keep     []string `json:"keep"`     // chaves que o servidor nunca perde
	Generate []string `json:"generate"` // chaves que o setup sorteia
}

type Hooks struct {
	Local  HookList `json:"local"`
	Remote HookList `json:"remote"`
}

func (h Hooks) Empty() bool {
	return h.Local.len()+h.Remote.len() == 0
}

type Config struct {
	Dir         string `json:"-"`
	SourceVar   bool   `json:"-"` // o source tinha ${ (o valor expandido não vai para mensagens)
	Source      string `json:"source"`
	Exclude     []string
	Permissions *Permissions
	Targets     map[string]*Target
}

func (v *RuleValue) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		return json.Unmarshal(b, &v.Both)
	}
	var o ModePair
	if err := json.Unmarshal(b, &o); err != nil {
		return err
	}
	v.File, v.Dir = o.File, o.Dir
	return nil
}

func (p *Permissions) UnmarshalJSON(b []byte) error {
	var raw struct {
		Preset   string          `json:"preset"`
		Defaults *ModePair       `json:"defaults"`
		Rules    json.RawMessage `json:"rules"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	p.Preset, p.Defaults, p.Rules = raw.Preset, raw.Defaults, nil
	if len(raw.Rules) == 0 {
		return nil
	}
	// Decoder.Token preserva a ordem das chaves, que um map perderia.
	dec := json.NewDecoder(bytes.NewReader(raw.Rules))
	if _, err := dec.Token(); err != nil { // '{'
		return err
	}
	for dec.More() {
		k, err := dec.Token()
		if err != nil {
			return err
		}
		var v RuleValue
		if err := dec.Decode(&v); err != nil {
			return err
		}
		p.Rules = append(p.Rules, Rule{Pattern: k.(string), Value: v})
	}
	return nil
}

var (
	schemaOnce sync.Once
	compiled   *jsonschema.Schema
	schemaErr  error
)

func compileSchema() (*jsonschema.Schema, error) {
	schemaOnce.Do(func() {
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(schema.JSON))
		if err != nil {
			schemaErr = err
			return
		}
		c := jsonschema.NewCompiler()
		if schemaErr = c.AddResource("deployer.schema.json", doc); schemaErr != nil {
			return
		}
		compiled, schemaErr = c.Compile("deployer.schema.json")
	})
	return compiled, schemaErr
}

func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrConfig, err)
	}
	if err := checkDup(data); err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrConfig, path, err)
	}
	sch, err := compileSchema()
	if err != nil {
		return nil, fmt.Errorf("%w: schema embutido inválido: %v", ErrConfig, err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrConfig, path, err)
	}
	if err := sch.Validate(inst); err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrConfig, path, err)
	}
	c := &Config{}
	if err := json.Unmarshal(data, c); err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrConfig, path, err)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrConfig, err)
	}
	c.Dir = filepath.Dir(abs)
	srcVar := strings.Contains(c.Source, "${")
	c.SourceVar = srcVar
	if c.Source, _, err = expand(c.Source, os.LookupEnv); err != nil {
		return nil, fmt.Errorf("%w: source: %v", ErrConfig, err)
	}
	switch {
	case c.Source == "":
		c.Source = c.Dir
	case !filepath.IsAbs(c.Source):
		c.Source = filepath.Join(c.Dir, c.Source)
	}
	for name, t := range c.Targets {
		t.Name = name
		pathVar := strings.Contains(t.Path, "${")
		t.ExcludeVar = make([]bool, len(t.Exclude))
		for i, e := range t.Exclude {
			t.ExcludeVar[i] = strings.Contains(e, "${")
		}
		if err := expandTarget(t, os.LookupEnv); err != nil {
			return nil, fmt.Errorf("%w: alvo %q: %v", ErrConfig, name, err)
		}
		if t.err != nil {
			t.err = fmt.Errorf("%w: alvo %q: %v", ErrConfig, name, t.err)
		}
		applyDefaults(t)
		if r := t.Releases; r != nil {
			rel := append(append(append([]string{}, r.Shared...), r.Dirs...), r.Env.File)
			if r.RevisionFile != "" {
				rel = append(rel, r.RevisionFile)
			}
			for name, target := range r.Links {
				rel = append(rel, name, target)
			}
			for _, k := range rel {
				if !validDest(k) {
					return nil, fmt.Errorf("%w: alvo %q: releases: %q precisa ser um caminho relativo, com /", ErrConfig, name, k)
				}
			}
		} else if t.Hooks.Remote.len() != len(t.Hooks.Remote.Before)+len(t.Hooks.Remote.After) {
			return nil, fmt.Errorf("%w: alvo %q: hooks.remote.activated, rollback e undo só valem com releases", ErrConfig, name)
		}
		for k := range t.Files {
			if !validDest(k) {
				return nil, fmt.Errorf("%w: alvo %q: destino de files %q: use um caminho relativo ao path, com /", ErrConfig, name, k)
			}
		}
		if t.Type == "local" { // como o source: relativo ao deployer.json (em sftp/ftp é relativo ao login do servidor)
			t.Path, t.StateDir = c.Resolve(t.Path), c.Resolve(t.StateDir)
			// dentro da origem o destino cresce um nível por push; contendo-a, o --mirror apaga o projeto
			if t.err == nil && t.Path != "" && overlaps(c.Source, t.Path) {
				if pathVar || srcVar { // o valor pode ser segredo: só o nome dos campos
					return nil, fmt.Errorf("%w: alvo %q: path e source se sobrepõem (um contém o outro)", ErrConfig, name)
				}
				return nil, fmt.Errorf("%w: alvo %q: path %s e a origem %s se sobrepõem (um contém o outro)", ErrConfig, name, t.Path, c.Source)
			}
		}
	}
	return c, nil
}

// checkDup rejeita chave repetida em qualquer objeto: o json.Unmarshal funde as repetidas num map, e
// quem lê o arquivo cru veria outra coisa. A mensagem traz só o caminho da chave, nunca valores.
func checkDup(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	var walk func(path string) error
	walk = func(path string) error {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		d, ok := tok.(json.Delim)
		if !ok {
			return nil
		}
		seen := map[string]bool{}
		for dec.More() {
			sub := path
			if d == '{' {
				kt, err := dec.Token()
				if err != nil {
					return err
				}
				k := kt.(string)
				if sub = k; path != "" {
					sub = path + "." + k
				}
				if seen[k] {
					return fmt.Errorf("chave duplicada: %s", sub)
				}
				seen[k] = true
			}
			if err := walk(sub); err != nil {
				return err
			}
		}
		_, err = dec.Token()
		return err
	}
	return walk("")
}

// validDest aceita só caminho relativo ao path do alvo, com "/", sem segmentos vazios, "." nem "..".
func validDest(k string) bool {
	if k == "" || k[0] == '/' || strings.ContainsRune(k, '\\') || (len(k) > 1 && k[1] == ':') || strings.HasSuffix(k, "/") {
		return false
	}
	for _, seg := range strings.Split(k, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// overlaps diz se os caminhos absolutos a e b são iguais ou um contém o outro. No Windows e no
// macOS o sistema de arquivos costuma ignorar maiúsculas, então a comparação também ignora.
func overlaps(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		a, b = strings.ToLower(a), strings.ToLower(b)
	}
	under := func(child, parent string) bool {
		return strings.HasPrefix(child, strings.TrimSuffix(parent, string(filepath.Separator))+string(filepath.Separator))
	}
	return a == b || under(a, b) || under(b, a)
}

// Resolve torna p absoluto a partir da pasta do config. "" e caminhos já absolutos ficam como estão;
// um caminho com raiz mas sem unidade ("/x" no Windows) ganha a unidade do diretório atual.
func (c *Config) Resolve(p string) string {
	switch {
	case p == "" || filepath.IsAbs(p):
		return p
	case strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`):
		if abs, err := filepath.Abs(p); err == nil {
			return abs
		}
		return p
	}
	return filepath.Join(c.Dir, p)
}

func applyDefaults(t *Target) {
	if r := t.Releases; r != nil {
		if r.Keep == 0 {
			r.Keep = 3
		}
		if r.Tries == 0 {
			r.Tries = 24
		}
		if r.IntervalSeconds == nil {
			five := 5
			r.IntervalSeconds = &five
		}
		if r.Env == nil {
			r.Env = &Env{}
		}
		if r.Env.File == "" {
			r.Env.File = ".env"
		}
		if r.Env.Local == "" {
			r.Env.Local = ".env"
		}
	}
	if t.Keep == 0 {
		t.Keep = 5
	}
	if t.Port == 0 {
		switch t.Type {
		case "sftp":
			t.Port = 22
		case "ftp":
			t.Port = 21
			if t.TLS == "implicit" {
				t.Port = 990 // porta registrada do FTPS implícito
			}
		}
	}
	if t.Concurrency == 0 {
		t.Concurrency = 8
		if t.Type == "ftp" {
			t.Concurrency = 4
		}
	}
	if t.Type == "ftp" && t.TLS == "" {
		t.TLS = "explicit"
	}
}

func (c *Config) Target(name string) (*Target, error) {
	if t, ok := c.Targets[name]; ok {
		return t, t.err
	}
	names := make([]string, 0, len(c.Targets))
	for n := range c.Targets {
		names = append(names, n)
	}
	sort.Strings(names)
	return nil, fmt.Errorf("%w: alvo %q não existe (alvos: %s)", ErrConfig, name, strings.Join(names, ", "))
}

// TargetErrors lista os alvos com variável de ambiente não definida (para o validate).
func (c *Config) TargetErrors() map[string]error {
	out := map[string]error{}
	for n, t := range c.Targets {
		if t.err != nil {
			out[n] = t.err
		}
	}
	return out
}

// Excludes devolve os padrões da raiz seguidos dos do alvo.
func (c *Config) Excludes(t *Target) []string {
	out := append([]string{}, c.Exclude...)
	if t != nil {
		out = append(out, t.Exclude...)
	}
	return out
}

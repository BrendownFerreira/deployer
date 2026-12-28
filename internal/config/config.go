// Package config carrega e valida o deployer.json.
package config

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"unicode"

	"github.com/BrendownFerreira/deployer/schema"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
)

// ErrConfig é embrulhado por todo erro de Load/Target (vira código de saída 2).
var ErrConfig = errors.New("config")

// ErrUnknownKey acompanha ErrConfig quando o arquivo tem chave fora do schema: ou é erro de digitação, ou
// ele foi escrito para uma versão mais nova do deployer.
var ErrUnknownKey = errors.New("confira a grafia; se a chave é de uma versão mais nova, atualize o deployer: https://github.com/BrendownFerreira/deployer/releases/latest")

type ModePair struct {
	File string `json:"file"`
	Dir  string `json:"dir"`
}

type RuleValue struct{ Both, File, Dir string }

type Rule struct {
	Pattern string
	Value   RuleValue
}

// OwnerRule é uma linha de permissions.owner: Owner é "usuario", "usuario:grupo" ou ":grupo".
type OwnerRule struct{ Pattern, Owner string }

type Permissions struct {
	Preset   string
	Defaults *ModePair
	Rules    []Rule      // na ordem do arquivo
	Owner    []OwnerRule // na ordem do arquivo
}

type Target struct {
	Name           string          `json:"-"`
	Type           string          `json:"type"`
	Host           string          `json:"host"`
	User           string          `json:"user"`
	Path           string          `json:"path"`
	Key            string          `json:"key"`
	PassphraseEnv  string          `json:"passphrase_env"`
	PasswordEnv    string          `json:"password_env"`
	Password       string          `json:"password"`
	PasswordFile   string          `json:"password_file"`
	Passphrase     string          `json:"passphrase"`
	PassphraseFile string          `json:"passphrase_file"`
	KeyFile        string          `json:"key_file"` // depois de Load, igual a Key
	TLS            string          `json:"tls"`
	StateDir       string          `json:"state_dir"`
	Port           int             `json:"-"`    // de PortRaw: número, ou texto com ${VAR} expandido em Load
	PortRaw        json.RawMessage `json:"port"` // como está no arquivo
	PathVar        bool            `json:"-"`    // path tinha ${ (o valor expandido não vai para mensagens)
	// Missing: de host, user, port, path e state_dir, os que ficaram sem valor -> a ${VAR}
	Missing     map[string]string `json:"-"`
	Keep        int               `json:"keep"`
	Concurrency int               `json:"concurrency"`
	Exclude     []string
	ExcludeVar  []bool `json:"-"` // exclude[i] tinha ${ (o valor expandido não vai para mensagens)
	Permissions *Permissions
	Hooks       Hooks             `json:"hooks"`
	Files       map[string]string `json:"files"`
	FilesRaw    map[string]string `json:"-"` // Files como está no config: o valor de uma ${VAR} não vai para mensagens

	Pull map[string]*PullSource `json:"pull"`

	Run         Hooks    `json:"-"` // comandos expandidos; Hooks fica cru, para exibição
	HookSecrets []string `json:"-"` // valores expandidos nos hooks, para o filtro de segredos
	env         envVars  // do env_file
	err         error    // variável não definida neste alvo
	connErr     error    // idem, só nos campos de conexão; ou a sobreposição abaixo, que também impede o pull
	overlapErr  error    // alvo local: path e source se sobrepõem, quando err já traz uma variável ausente
	excErr      error    // idem, só no exclude
	filesErr    error    // idem, só em files e send_as
	lost        []lostPath
}

// lostPath é um arquivo que nunca deveria subir e que não se sabe qual é: falta uma variável no caminho dele.
type lostPath struct{ field, raw string }

// PullSource é uma origem do bloco pull.
type PullSource struct {
	Name    string   `json:"-"`
	Path    string   `json:"path"`
	To      string   `json:"to"`
	Latest  int      `json:"latest"`
	Exclude []string `json:"exclude"`
	Hooks   Hooks    `json:"hooks"`

	Run         Hooks    `json:"-"` // como em Target
	HookSecrets []string `json:"-"`
	err         error    // variável não definida nos hooks desta origem
}

// whole converte o inteiro que o schema aceitou, inclusive 1.0 e 1e0; o teto evita que 1e30 vire negativo.
func whole(f float64) int { return int(min(f, math.MaxInt32)) }

func (t *Target) UnmarshalJSON(b []byte) error {
	type plain Target
	v := struct {
		*plain
		Keep        float64 `json:"keep"`
		Concurrency float64 `json:"concurrency"`
	}{plain: (*plain)(t)}
	err := json.Unmarshal(b, &v)
	t.Keep, t.Concurrency = whole(v.Keep), whole(v.Concurrency)
	return err
}

func (s *PullSource) UnmarshalJSON(b []byte) error {
	type plain PullSource
	v := struct {
		*plain
		Latest float64 `json:"latest"`
	}{plain: (*plain)(s)}
	err := json.Unmarshal(b, &v)
	s.Latest = whole(v.Latest)
	return err
}

// Getenv é o ambiente visto pelo transporte. O env_file só responde pela senha e pela frase que o alvo cita:
// não troca DEPLOYER_SSH_KEY nem o agente SSH.
func (t *Target) Getenv(name string) string {
	if name == t.PasswordEnv || name == t.PassphraseEnv {
		v, _ := t.env.lookup(name)
		return v
	}
	return os.Getenv(name)
}

// ExcludeErr diz se algum exclude do alvo usa variável não definida.
func (t *Target) ExcludeErr() error { return t.excErr }

// RulesErr é a variável não definida no que decide o que sobe: exclude e send_as. Com projects, o explain sem
// --target não cobra as de conexão.
func (t *Target) RulesErr() error { return cmp.Or(t.excErr, t.filesErr) }

// OverlapErr diz se path e source do alvo local se sobrepõem quando Target só mostraria a variável que falta.
func (t *Target) OverlapErr() error { return t.overlapErr }

// PullTarget devolve o alvo e as origens pedidas (todas, se sources for vazio), em ordem de nome.
// Só falha por variável de conexão do alvo ou dos hooks dessas origens, e, em alvo local, por path e source
// que se sobrepõem.
func (c *Config) PullTarget(name string, sources []string) (*Target, []*PullSource, error) {
	t, ok := c.Targets[name]
	if !ok {
		_, err := c.Target(name)
		return nil, nil, err
	}
	if len(t.Pull) == 0 {
		return nil, nil, fmt.Errorf("%w: alvo %q não tem pull", ErrConfig, name)
	}
	if t.connErr != nil {
		return nil, nil, t.connErr
	}
	all := slices.Sorted(maps.Keys(t.Pull))
	if len(sources) == 0 {
		sources = all
	}
	var out []*PullSource
	for _, n := range slices.Compact(slices.Sorted(slices.Values(sources))) {
		s, ok := t.Pull[n]
		if !ok {
			return nil, nil, fmt.Errorf("%w: alvo %q: origem %q não existe (origens: %s)", ErrConfig, name, n, strings.Join(all, ", "))
		}
		if s.err != nil {
			return nil, nil, s.err
		}
		out = append(out, s)
	}
	return t, out, nil
}

// checkPull aplica as regras das origens que o schema não cobre e preenche Name e To.
func (c *Config) checkPull(t *Target) error {
	names := slices.Sorted(maps.Keys(t.Pull))
	for i, n := range names {
		s := t.Pull[n]
		s.Name = n
		bad := func(format string, args ...any) error {
			return fmt.Errorf("%w: alvo %q: origem %q: "+format, append([]any{ErrConfig, t.Name, n}, args...)...)
		}
		if strings.HasPrefix(n, "-") || strings.ContainsAny(n, `/\`) || strings.ContainsFunc(n, unicode.IsControl) {
			return bad("nome com /, \\, caractere de controle ou que começa com -")
		}
		if s.To == "" {
			s.To = s.Path
		}
		// o trust vale pelo hash do arquivo: uma variável mudaria onde se lê e grava sem nova pergunta
		for _, f := range []struct{ name, value string }{{"path", s.Path}, {"to", s.To}, {"exclude", strings.Join(s.Exclude, "\n")}} {
			if strings.Contains(f.value, "${") {
				return bad("%s: ${VAR} só vale em hooks", f.name)
			}
			if f.name != "exclude" && !validDest(f.value) {
				return bad("%s: use um caminho relativo, com /, sem barra no fim nem segmento \".\" ou \"..\"", f.name)
			}
		}
		if runtime.GOOS == "windows" { // "in." grava em "in", e a sobreposição textual abaixo não veria
			for _, seg := range strings.Split(s.To, "/") {
				if strings.TrimRight(seg, ". ") != seg {
					return bad("to: o Windows ignora ponto ou espaço no fim de %q e gravaria em outra pasta", seg)
				}
			}
		}
		for _, o := range names[:i] {
			if overlaps(filepath.Join(c.Dir, t.Pull[o].To), filepath.Join(c.Dir, s.To)) {
				return fmt.Errorf("%w: alvo %q: os destinos das origens %q e %q se sobrepõem (um contém o outro)", ErrConfig, t.Name, o, n)
			}
		}
	}
	return nil
}

// HookList são comandos executados antes e depois do envio.
type HookList struct {
	Before []string `json:"before"`
	After  []string `json:"after"`
}

type Hooks struct {
	Local  HookList `json:"local"`
	Remote HookList `json:"remote"`
}

func (h Hooks) Empty() bool {
	return len(h.Local.Before)+len(h.Local.After)+len(h.Remote.Before)+len(h.Remote.After) == 0
}

type Config struct {
	EnvFile     string            `json:"env_file"` // caminho absoluto depois do Load; "" = sem arquivo
	EnvName     string            `json:"-"`        // como está no config, para mensagens
	EnvData     []byte            `json:"-"`        // o conteúdo que o Load usou: a confiança vale para ele
	Dir         string            `json:"-"`        // pasta do projeto; sem projects, a do deployer.json
	Base        string            `json:"-"`        // pasta do deployer.json: dela partem o path local, a chave e os arquivos de senha
	Project     string            `json:"-"`        // o projeto deste envio; "" sem projects
	Folders     map[string]Folder `json:"-"`        // pastas do destino a criar
	KeepFiles   map[string]bool   `json:"-"`        // destinos de Files que, se já existem, ficam como estão
	Symlinks    map[string]Link   `json:"-"`        // links do destino
	Projects    []string          `json:"-"`        // nomes, na ordem do arquivo; vazio sem projects
	jobs        []Job
	siblings    []*Config // o config e todos os envios dele, para Private
	to          string    // subpasta do projeto no path do alvo
	SourceVar   bool      `json:"-"` // o source tinha ${ (o valor expandido não vai para mensagens)
	Source      string    `json:"source"`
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
		Owner    json.RawMessage `json:"owner"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	p.Preset, p.Defaults, p.Rules, p.Owner = raw.Preset, raw.Defaults, nil, nil
	if err := pairs(raw.Rules, func(k string, v RuleValue) { p.Rules = append(p.Rules, Rule{Pattern: k, Value: v}) }); err != nil {
		return err
	}
	return pairs(raw.Owner, func(k, v string) { p.Owner = append(p.Owner, OwnerRule{k, v}) })
}

// pairs chama add para cada chave de um objeto JSON, na ordem do arquivo, que um map perderia. Ausente não é erro.
func pairs[V any](raw json.RawMessage, add func(string, V)) error {
	if len(raw) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if _, err := dec.Token(); err != nil { // '{'
		return err
	}
	for dec.More() {
		k, err := dec.Token()
		if err != nil {
			return err
		}
		var v V
		if err := dec.Decode(&v); err != nil {
			return err
		}
		add(k.(string), v)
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
		if ve := (*jsonschema.ValidationError)(nil); errors.As(err, &ve) && unknownKey(ve) {
			return nil, fmt.Errorf("%w: %s: %w\n%w", ErrConfig, path, newSchemaError(ve), ErrUnknownKey)
		} else if ve != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrConfig, path, newSchemaError(ve))
		}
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
	c.Base = c.Dir
	env, err := c.loadEnv()
	if err != nil {
		return nil, fmt.Errorf("%w: env_file: %v", ErrConfig, err)
	}
	if err := c.loadProjects(data, env); err != nil {
		if errors.Is(err, ErrConfig) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %v", ErrConfig, err)
	}
	if len(c.Projects) == 0 {
		if err := c.finish(env); err != nil {
			return nil, err
		}
	}
	return c, nil
}

// finish expande as variáveis e confere o que o schema não cobre, em source e em cada alvo.
func (c *Config) finish(env envVars) (err error) {
	srcVar := strings.Contains(c.Source, "${")
	c.SourceVar = srcVar
	if c.Source, _, err = expand(c.Source, env.lookup); err != nil {
		return fmt.Errorf("%w: source: %v", ErrConfig, env.explain(err))
	}
	switch {
	case c.Source == "":
		c.Source = c.Dir
	case !filepath.IsAbs(c.Source):
		c.Source = filepath.Join(c.Dir, c.Source)
	}
	for name, t := range c.Targets {
		t.Name, t.env = name, env
		if err := t.checkSecrets(); err != nil {
			return fmt.Errorf("%w: alvo %q: %v", ErrConfig, name, err)
		}
		t.PathVar = strings.Contains(t.Path, "${")
		t.ExcludeVar = make([]bool, len(t.Exclude))
		for i, e := range t.Exclude {
			t.ExcludeVar[i] = strings.Contains(e, "${")
		}
		if err := expandTarget(t, env, c.FilesField); err != nil {
			return fmt.Errorf("%w: alvo %q: %v", ErrConfig, name, err)
		}
		for _, e := range []*error{&t.err, &t.connErr, &t.excErr, &t.filesErr} {
			if *e != nil {
				*e = fmt.Errorf("%w: alvo %q: %v", ErrConfig, name, *e)
			}
		}
		if err := c.checkPull(t); err != nil {
			return err
		}
		c.joinTo(t)
		applyDefaults(t)
		c.resolveSecrets(t)
		for k := range t.Files {
			if !validDest(k) {
				return fmt.Errorf("%w: alvo %q: destino de %s %q: use um caminho relativo ao path, com /", ErrConfig, name, c.FilesKey(), k)
			}
		}
		if t.Type == "local" { // como o source: relativo ao deployer.json (em sftp/ftp é relativo ao login do servidor)
			t.Path, t.StateDir = c.Resolve(t.Path), c.Resolve(t.StateDir)
			// dentro da origem o destino cresce um nível por push; contendo-a, o --mirror apaga o projeto
			if t.connErr == nil && t.Path != "" && overlaps(c.Source, t.Path) {
				err := fmt.Errorf("%w: alvo %q: path %s e a origem %s se sobrepõem (um contém o outro)", ErrConfig, name, t.Path, c.Source)
				if t.PathVar || srcVar { // o valor pode ser segredo: só o nome dos campos
					err = fmt.Errorf("%w: alvo %q: path e source se sobrepõem (um contém o outro)", ErrConfig, name)
				}
				if t.err == nil {
					return err
				}
				t.connErr, t.overlapErr = err, err // o push segue mostrando a variável ausente; o pull e o validate param aqui
			}
		}
	}
	return nil
}

func unknownKey(e *jsonschema.ValidationError) bool {
	if _, ok := e.ErrorKind.(*kind.AdditionalProperties); ok {
		return true
	}
	return slices.ContainsFunc(e.Causes, unknownKey)
}

// SchemaError tem uma linha por problema do arquivo. As quebras são daqui: o validador põe entre aspas, com
// escape, tudo o que veio do arquivo.
type SchemaError struct{ lines []string }

func (e SchemaError) Error() string {
	return "fora do formato do deployer.json:\n" + strings.Join(e.lines, "\n")
}

func newSchemaError(e *jsonschema.ValidationError) SchemaError {
	var lines []string
	for _, b := range schemaLines(e, "  ") {
		lines = append(lines, b...)
	}
	return SchemaError{lines}
}

// schemaLines devolve um bloco de linhas por problema, em ordem fixa (a do validador vem de um map). Os nós que só
// agrupam somem; num oneOf ou anyOf as causas são alternativas, e ficam recuadas debaixo dele.
func schemaLines(e *jsonschema.ValidationError, indent string) [][]string {
	group := false
	switch k := e.ErrorKind.(type) {
	case *kind.Schema, *kind.Group, *kind.Reference, *kind.AllOf:
		group = len(e.Causes) > 0
	case *kind.AdditionalProperties:
		slices.Sort(k.Properties)
	}
	sub := indent
	if !group {
		sub += "  "
	}
	var blocks [][]string
	for _, c := range e.Causes {
		blocks = append(blocks, schemaLines(c, sub)...)
	}
	slices.SortFunc(blocks, slices.Compare[[]string])
	if group {
		return blocks
	}
	one := *e
	one.Causes = nil
	msg := strings.TrimPrefix(one.Error(), "at '': ")
	if _, ok := e.ErrorKind.(*kind.FalseSchema); ok { // no schema, só hooks.remote fora de sftp
		msg = strings.TrimSuffix(msg, "false schema") + "só vale em alvo sftp"
	}
	lines := []string{indent + "- " + msg}
	return [][]string{append(lines, slices.Concat(blocks...)...)}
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

// overlaps diz se os caminhos absolutos a e b são iguais ou um contém o outro. No Windows
// o sistema de arquivos costuma ignorar maiúsculas, então a comparação também ignora.
func overlaps(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		a, b = strings.ToLower(a), strings.ToLower(b)
	}
	under := func(child, parent string) bool {
		return strings.HasPrefix(child, strings.TrimSuffix(parent, string(filepath.Separator))+string(filepath.Separator))
	}
	return a == b || under(a, b) || under(b, a)
}

// Resolve torna p absoluto a partir da pasta do deployer.json. "" e caminhos já absolutos ficam como estão;
// um caminho com raiz mas sem unidade ("/x" no Windows) ganha a unidade do diretório atual.
func (c *Config) Resolve(p string) string { return resolveIn(c.Base, p) }

// FilesKey é o nome, no formato do arquivo, da chave que preenche Target.Files.
func (c *Config) FilesKey() string {
	if c.Project != "" {
		return "send_as"
	}
	return "files"
}

// FilesField é o campo de Target.Files[dest] nas mensagens. A chave do send_as é a origem, e não o destino.
func (c *Config) FilesField(dest string) string {
	if c.Project != "" {
		return fmt.Sprintf("send_as para %q", dest)
	}
	return fmt.Sprintf("files[%q]", dest)
}

// FromProject é o Resolve a partir da pasta do projeto: a origem de files e de send_as.
func (c *Config) FromProject(p string) string { return resolveIn(c.Dir, p) }

func resolveIn(dir, p string) string {
	switch {
	case p == "" || filepath.IsAbs(p):
		return p
	case strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`):
		if abs, err := filepath.Abs(p); err == nil {
			return abs
		}
		return p
	}
	return filepath.Join(dir, p)
}

func applyDefaults(t *Target) {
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

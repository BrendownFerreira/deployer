package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"unicode"

	"github.com/BrendownFerreira/deployer/internal/paths"
)

// Job é um envio: um projeto num alvo. Config e Target têm a forma do formato sem projects, já resolvidos.
type Job struct {
	Config *Config
	Target *Target
	Data   []byte // só com projects: este envio escrito no formato sem projects, com os textos crus
}

type fields = map[string]json.RawMessage

// targetOnlyOld são as chaves que, com projects, moram no projeto e não no alvo.
var targetOnlyOld = []string{"exclude", "files", "hooks", "permissions", "pull"}

// Jobs lista os envios: na ordem do arquivo com projects; sem ele, um por alvo, em ordem de nome.
func (c *Config) Jobs() []Job {
	if len(c.Projects) > 0 {
		return c.jobs
	}
	var out []Job
	for _, n := range slices.Sorted(maps.Keys(c.Targets)) {
		out = append(out, Job{Config: c, Target: c.Targets[n]})
	}
	return out
}

// Private são os arquivos citados no config que nunca sobem com o próprio nome: env_file, chave, senha, frase e
// origens de send_as, de todos os projetos e alvos, porque um projeto pode ter na origem o segredo de outro.
func (c *Config) Private() []string {
	all := c.siblings
	if all == nil {
		all = []*Config{c}
	}
	home, _ := os.UserHomeDir()
	var out []string
	add := func(p string) {
		if p != "" && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	for _, s := range all {
		add(s.EnvFile)
		for _, n := range slices.Sorted(maps.Keys(s.Targets)) {
			t := s.Targets[n]
			add(t.PasswordFile)
			add(t.PassphraseFile)
			if s.Project != "" {
				for _, dest := range slices.Sorted(maps.Keys(t.Files)) {
					if f := t.Files[dest]; f != "" { // vazia: variável ausente
						add(s.FromProject(f))
					}
				}
			}
			if t.Key != "" { // Key traz também o key_file; relativa, parte da pasta do comando, como no login
				if k, err := filepath.Abs(paths.ExpandHome(t.Key, home)); err == nil {
					add(k)
				}
			}
		}
	}
	return out
}

// LostPrivate é o erro de um envio cuja origem pode conter um arquivo de segredo de outro projeto ou alvo que não se
// sabe qual é, porque falta uma variável no caminho dele: sem isto ele subiria com o próprio nome. Sem projects,
// key e files já eram assim em versões publicadas, e um config que funcionava não passa a ser recusado: key só
// vira aviso, e files fica como era. O envio de c já foi cobrado das variáveis dele antes daqui.
func (c *Config) LostPrivate() (warnings []string, err error) {
	home, _ := os.UserHomeDir()
	all := c.siblings
	if all == nil { // sem projects
		all = []*Config{c}
	}
	used := map[string]bool{} // alvo de projeto vale como cada envio o expandiu, com o env_file dele
	for _, s := range all {
		if s.Project != "" {
			for n := range s.Targets {
				used[n] = true
			}
		}
	}
	for _, s := range all {
		for _, n := range slices.Sorted(maps.Keys(s.Targets)) {
			if s.Project == "" && used[n] {
				continue
			}
			for _, l := range s.Targets[n].lost {
				if l.field == "send_as" && c.siblings == nil {
					continue
				}
				dir, _, _ := strings.Cut(l.raw, "${")
				// a parte do caminho que se conhece. Se ele começa pela variável, vale como relativo
				dir = dir[:strings.LastIndexAny(dir, `/\`)+1] + "."
				switch l.field { // cada campo parte da mesma pasta que em Private
				case "send_as":
					dir = s.FromProject(dir)
				case "key":
					dir, _ = filepath.Abs(paths.ExpandHome(dir, home))
				default:
					dir = s.Resolve(paths.ExpandHome(dir, home))
				}
				_, in := paths.Under(c.Source, dir)
				_, over := paths.Under(dir, c.Source)
				switch {
				case !in && !over:
				case l.field == "key" && c.siblings == nil:
					warnings = append(warnings, fmt.Sprintf("alvo %q: falta a variável de key %q, e a chave desse alvo pode subir neste envio; defina-a", n, l.raw))
				default:
					return warnings, InProject(s.Project, fmt.Errorf("%w: alvo %q: %s: %q pode estar na pasta que este envio publica, e falta a variável que diz qual arquivo é; defina-a", ErrConfig, n, l.field, l.raw))
				}
			}
		}
	}
	return warnings, nil
}

// InProject põe o nome do projeto em err; "" devolve err como veio.
func InProject(name string, err error) error {
	at := fmt.Sprintf("projeto %q", name)
	if err == nil || name == "" || strings.Contains(err.Error(), at) {
		return err
	}
	return fmt.Errorf("%w: %s: %v", ErrConfig, at, strings.TrimPrefix(err.Error(), ErrConfig.Error()+": "))
}

// ordered lê um objeto JSON sem perder a ordem das chaves.
func ordered(data json.RawMessage) (names []string, vals map[string]fields, err error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	if _, err = dec.Token(); err != nil { // '{'
		return nil, nil, err
	}
	vals = map[string]fields{}
	for dec.More() {
		k, err := dec.Token()
		if err != nil {
			return nil, nil, err
		}
		var f fields
		if err := dec.Decode(&f); err != nil {
			return nil, nil, err
		}
		names = append(names, k.(string))
		vals[k.(string)] = f
	}
	return names, vals, nil
}

// inherit aplica o extends: chave escrita substitui a herdada inteira, e só o exclude soma.
func inherit(name string, all map[string]fields, seen []string) (fields, error) {
	own := all[name]
	var parent string
	if own["extends"] == nil {
		return own, nil
	}
	if err := json.Unmarshal(own["extends"], &parent); err != nil {
		return nil, err
	}
	seen = append(seen, name)
	if slices.Contains(seen, parent) {
		return nil, fmt.Errorf("extends em círculo: %s", strings.Join(append(seen, parent), " → "))
	}
	if all[parent] == nil {
		return nil, fmt.Errorf("extends: o projeto %q não existe", parent)
	}
	base, err := inherit(parent, all, seen)
	if err != nil {
		return nil, err
	}
	out := maps.Clone(base)
	maps.Copy(out, own)
	if base["exclude"] != nil && own["exclude"] != nil {
		var a, b []string
		if err := errors.Join(json.Unmarshal(base["exclude"], &a), json.Unmarshal(own["exclude"], &b)); err != nil {
			return nil, err
		}
		if out["exclude"], err = json.Marshal(append(a, b...)); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// projectFields são as chaves do projeto que não passam cruas para o formato sem projects.
type projectFields struct {
	Path        string                     `json:"path"`
	To          string                     `json:"to"`
	EnvFile     string                     `json:"env_file"`
	Targets     []string                   `json:"targets"`
	SendAs      map[string]json.RawMessage `json:"send_as"`
	Folders     fields                     `json:"folders"`
	Symlinks    map[string]json.RawMessage `json:"symlinks"`
	Permissions struct {
		Owner fields `json:"owner"`
	} `json:"permissions"`
	Hooks Hooks                  `json:"hooks"`
	Pull  map[string]*PullSource `json:"pull"`
}

// Folder é uma pasta de folders. Keep: se ela já existe, nem o modo muda.
type Folder struct {
	Mode string
	Keep bool
}

// Link é um link de symlinks: To parte da pasta dele. IfExists vazio: uma pasta ou arquivo no lugar é erro.
type Link struct{ To, IfExists string }

// value lê um valor de send_as, folders ou symlinks: texto, ou objeto com o texto em key.
func value(b json.RawMessage, key string) (text, ifExists string, err error) {
	if json.Unmarshal(b, &text) == nil {
		return text, "", nil
	}
	var o map[string]string
	err = json.Unmarshal(b, &o)
	return o[key], o["if_exists"], err
}

// apply lê para c as chaves que não existem no formato sem projects; check já as conferiu.
func (p *projectFields) apply(c *Config) {
	c.Folders, c.KeepFiles = map[string]Folder{}, map[string]bool{}
	for k, b := range p.Folders {
		mode, ifExists, _ := value(b, "mode")
		c.Folders[k] = Folder{mode, ifExists == "keep"}
	}
	c.Symlinks = map[string]Link{}
	for k, b := range p.Symlinks {
		to, ifExists, _ := value(b, "to")
		c.Symlinks[k] = Link{to, ifExists}
	}
	for _, b := range p.SendAs {
		to, ifExists, _ := value(b, "to")
		c.KeepFiles[to] = ifExists == "keep"
	}
}

// check aplica as regras que o schema não cobre e devolve o send_as como files (destino -> origem).
func (p *projectFields) check() (map[string]string, error) {
	dest := func(field, v string) error {
		if strings.Contains(v, "${") {
			return fmt.Errorf("%s: não aceita ${VAR}", field)
		}
		if !validDest(v) {
			return fmt.Errorf("%s: %q: use um caminho relativo, com /, sem barra no fim nem segmento \".\" ou \"..\"", field, v)
		}
		return nil
	}
	if strings.Contains(p.Path, "${") {
		return nil, errors.New("path: não aceita ${VAR}: é dele que sai o env_file")
	}
	if p.To != "" {
		if err := dest("to", p.To); err != nil {
			return nil, err
		}
	}
	files := map[string]string{}
	for _, src := range slices.Sorted(maps.Keys(p.SendAs)) {
		to, _, err := value(p.SendAs[src], "to")
		if err == nil {
			err = dest("send_as", to)
		}
		if err != nil {
			return nil, err
		}
		if o, dup := files[to]; dup {
			return nil, fmt.Errorf("send_as: %q e %q vão para o mesmo destino %q", o, src, to)
		}
		files[to] = src
	}
	for _, k := range slices.Sorted(maps.Keys(p.Folders)) {
		if err := dest("folders", k); err != nil {
			return nil, err
		}
	}
	for _, k := range slices.Sorted(maps.Keys(p.Symlinks)) {
		if err := dest("symlinks", k); err != nil {
			return nil, err
		}
		to, _, err := value(p.Symlinks[k], "to")
		if err != nil {
			return nil, err
		}
		if strings.Contains(to, "${") {
			return nil, errors.New("symlinks: não aceita ${VAR}")
		}
		if !path.IsAbs(to) && strings.HasPrefix(path.Join(path.Dir(k), to)+"/", k+"/") {
			return nil, fmt.Errorf("symlinks: %q aponta para ele mesmo ou para dentro dele", k)
		}
		for _, o := range slices.Concat(slices.Sorted(maps.Keys(files)), slices.Sorted(maps.Keys(p.Folders)), slices.Sorted(maps.Keys(p.Symlinks))) {
			if strings.HasPrefix(o+"/", k+"/") && (o != k || files[o] != "" || p.Folders[o] != nil) {
				return nil, fmt.Errorf("symlinks: %q é um link, e %q ficaria no lugar dele ou dentro dele", k, o)
			}
		}
	}
	for to := range files { // nada cabe dentro de um arquivo
		for _, o := range slices.Concat(slices.Sorted(maps.Keys(files)), slices.Sorted(maps.Keys(p.Folders)), slices.Sorted(maps.Keys(p.Symlinks))) {
			if strings.HasPrefix(o+"/", to+"/") && (o != to || p.Folders[o] != nil) {
				return nil, fmt.Errorf("send_as grava o arquivo %q, e %q precisa que ele seja uma pasta", to, o)
			}
		}
	}
	return files, nil
}

// supports diz o que o tipo do alvo não faz. O schema não alcança: a chave está no projeto e o tipo, no alvo.
func (p *projectFields) supports(typ string, rootOwner bool) error {
	if len(p.Symlinks) > 0 && typ == "ftp" {
		return errors.New("symlinks não existe em alvo ftp")
	}
	if len(p.Permissions.Owner) > 0 || rootOwner {
		if typ == "ftp" {
			return errors.New("permissions.owner não existe em alvo ftp")
		}
		if typ == "local" && runtime.GOOS == "windows" {
			return errors.New("permissions.owner não existe em alvo local no Windows")
		}
	}
	remote := func(h Hooks) bool { return len(h.Remote.Before)+len(h.Remote.After) > 0 }
	if typ != "sftp" {
		if remote(p.Hooks) {
			return fmt.Errorf("hooks.remote só vale em alvo sftp, e este é %s", typ)
		}
		for _, n := range slices.Sorted(maps.Keys(p.Pull)) {
			if remote(p.Pull[n].Hooks) {
				return fmt.Errorf("origem %q: hooks.remote só vale em alvo sftp, e este é %s", n, typ)
			}
		}
	}
	return nil
}

func hasOwner(permissions json.RawMessage) bool {
	var p struct {
		Owner fields `json:"owner"`
	}
	return permissions != nil && json.Unmarshal(permissions, &p) == nil && len(p.Owner) > 0
}

// loadProjects preenche Projects e jobs. Cada projeto em cada alvo vira um config no formato sem projects e
// passa pelo mesmo finish, para as duas formas nunca divergirem nas regras.
func (c *Config) loadProjects(data []byte, env envVars) error {
	var raw struct {
		Source      *string           `json:"source"`
		Exclude     json.RawMessage   `json:"exclude"`
		Permissions json.RawMessage   `json:"permissions"`
		Projects    json.RawMessage   `json:"projects"`
		Targets     map[string]fields `json:"targets"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	owner := hasOwner(raw.Permissions)
	if raw.Projects == nil { // formato sem projects: só falta o que o schema aceita por dividir a definição
		for _, n := range slices.Sorted(maps.Keys(raw.Targets)) {
			owner = owner || hasOwner(raw.Targets[n]["permissions"])
		}
		if owner {
			return errors.New("permissions.owner só vale com projects")
		}
		return nil
	}
	if raw.Source != nil {
		return errors.New("com projects, source fica dentro do projeto, e não na raiz")
	}
	c.siblings = []*Config{c}
	for _, n := range slices.Sorted(maps.Keys(raw.Targets)) {
		for _, k := range targetOnlyOld {
			if raw.Targets[n][k] != nil {
				if k == "files" {
					k = "files (agora send_as)"
				}
				return fmt.Errorf("alvo %q: com projects, %s fica dentro do projeto; o alvo só tem a conexão", n, k)
			}
		}
		t := c.Targets[n] // aqui só para conferir e para Private: quem envia usa o alvo de cada job
		t.Name, t.env = n, env
		err := t.checkSecrets()
		if err == nil {
			err = expandTarget(t, env, c.FilesField)
		}
		if err != nil {
			return fmt.Errorf("alvo %q: %v", n, err)
		}
		c.resolveSecrets(t)
	}
	names, all, err := ordered(raw.Projects)
	if err != nil {
		return err
	}
	c.Projects = names
	for _, name := range names {
		if err := c.loadProject(name, all, raw.Exclude, raw.Permissions, raw.Targets, env); err != nil {
			return InProject(name, err)
		}
	}
	for _, j := range c.jobs {
		j.Config.siblings = c.siblings
	}
	return nil
}

func (c *Config) loadProject(name string, all map[string]fields, exclude, permissions json.RawMessage, targets map[string]fields, root envVars) error {
	if strings.HasPrefix(name, "-") || strings.ContainsFunc(name, unicode.IsControl) {
		return errors.New("nome com caractere de controle ou que começa com -")
	}
	own, err := inherit(name, all, nil)
	if err != nil {
		return err
	}
	var p projectFields
	b, err := json.Marshal(own)
	if err == nil {
		err = json.Unmarshal(b, &p)
	}
	if err != nil {
		return err
	}
	if len(p.Targets) == 0 {
		return errors.New("falta targets, a lista de alvos")
	}
	files, err := p.check()
	if err != nil {
		return err
	}
	base := Config{Project: name, Base: c.Base, Dir: c.Base, EnvFile: p.EnvFile}
	if p.Path != "" {
		base.Dir = filepath.Clean(c.Resolve(p.Path))
	}
	env, err := base.loadEnv()
	if err != nil {
		return fmt.Errorf("env_file: %v", err)
	}
	env = env.over(root)
	p.apply(&base)
	for _, tn := range p.Targets {
		conn, ok := targets[tn]
		if !ok {
			return fmt.Errorf("alvo %q não existe (alvos: %s)", tn, strings.Join(slices.Sorted(maps.Keys(targets)), ", "))
		}
		if err := p.supports(c.Targets[tn].Type, hasOwner(permissions)); err != nil {
			return fmt.Errorf("alvo %q: %w", tn, err)
		}
		t := maps.Clone(conn)
		for _, k := range []string{"exclude", "permissions", "hooks", "pull"} {
			if own[k] != nil {
				t[k] = own[k]
			}
		}
		if len(files) > 0 {
			if t["files"], err = json.Marshal(files); err != nil {
				return err
			}
		}
		doc := map[string]any{"targets": map[string]fields{tn: t}}
		for k, v := range (fields{"source": own["source"], "exclude": exclude, "permissions": permissions}) {
			if v != nil {
				doc[k] = v
			}
		}
		if b, err = json.Marshal(doc); err != nil {
			return err
		}
		jc := base
		if err := json.Unmarshal(b, &jc); err != nil {
			return err
		}
		jc.to = p.To
		if err := jc.finish(env); err != nil {
			return err
		}
		tg := jc.Targets[tn]
		for _, e := range []*error{&tg.err, &tg.connErr, &tg.excErr, &tg.filesErr, &tg.overlapErr} {
			*e = InProject(name, *e)
		}
		for _, s := range tg.Pull {
			s.err = InProject(name, s.err)
		}
		if p.To != "" { // para a confiança mostrar o destino inteiro, sem expandir nada
			var dst string
			if err := json.Unmarshal(conn["path"], &dst); err != nil {
				return err
			}
			if t["path"], err = json.Marshal(strings.TrimRight(dst, "/") + "/" + p.To); err != nil {
				return err
			}
			if b, err = json.Marshal(doc); err != nil {
				return err
			}
		}
		c.jobs = append(c.jobs, Job{Config: &jc, Target: tg, Data: b})
		c.siblings = append(c.siblings, &jc)
	}
	return nil
}

// joinTo põe a subpasta do projeto no path do alvo. Path vazio fica vazio: virar "/sub" publicaria na raiz.
func (c *Config) joinTo(t *Target) {
	switch {
	case c.to == "" || t.Path == "":
	case t.Type == "local":
		t.Path = filepath.Join(t.Path, filepath.FromSlash(c.to))
	default:
		t.Path = path.Join(t.Path, c.to)
	}
}

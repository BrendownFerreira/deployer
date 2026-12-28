package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/match"
	"github.com/BrendownFerreira/deployer/internal/paths"
	"github.com/BrendownFerreira/deployer/internal/transport"
)

// Situações de um envio no --json de projects.
const (
	statusPlanned    = "planned"
	statusDone       = "done"
	statusFailed     = "failed"
	statusNotStarted = "not_started"
)

// usageError é uso incorreto que só se descobre lendo o config: os argumentos dependem do formato dele.
type usageError struct{ msg string }

func (e usageError) Error() string { return e.msg }

// jobError diz em qual envio err aconteceu.
type jobError struct {
	label string
	err   error
}

func (e jobError) Error() string { return e.label + ": " + e.err.Error() }
func (e jobError) project() string {
	p, _, _ := strings.Cut(e.label, " → ")
	return p
}
func (e jobError) Unwrap() error { return e.err }

// exec é o plan e o push: todos os envios passam por uma fase antes de qualquer um ir para a seguinte, e nada
// é enviado antes de todos terem um plano.
func (a *app) exec(ctx context.Context, o opts, rep *report) (err error) {
	cfg, err := config.Load(o.config)
	if err != nil {
		if _, serr := os.Stat(o.config); len(o.args) != 1 && o.tname == "" && errors.Is(serr, fs.ErrNotExist) {
			rep.Command, rep.Target = o.name, ""
			return usage(o.name, len(o.args)) // sem config não há como saber o formato: vale o de sempre
		}
		return err
	}
	if len(cfg.Projects) > 0 {
		rep.Target = ""
	} else if o.tname != "" {
		rep.Command, rep.Target = o.name, ""
		c, _ := findCommand(o.name)
		return usageError{"--target só vale com projects; uso: " + c.usage()}
	} else if len(o.args) != 1 {
		rep.Command, rep.Target = o.name, ""
		return usage(o.name, len(o.args))
	}
	if err := a.gate(ctx, o, cfg); err != nil {
		return err
	}
	jobs, err := pickJobs(cfg, o)
	if err != nil {
		return err
	}
	var mirrored []config.Job
	if o.mirror {
		mirrored = jobs
	}
	if err := checkDestinations(cfg, o.config, true, mirrored...); err != nil {
		return err
	}
	if !o.noHooks {
		if err := sameSource(jobs); err != nil {
			return err
		}
	}
	defer a.startStatus(o.json)()

	ds := make([]*deploy, len(jobs))
	for i, j := range jobs {
		a.addSecrets(j.Target, j.Target.HookSecrets)
		ds[i] = a.newDeploy(ctx, o, rep, j)
		ds[i].all = cfg.Jobs()
		if i > 0 && jobs[i-1].Config.Project == j.Config.Project { // os hooks locais são do projeto, e não de cada alvo
			ds[i].hk.Local.Before = nil
			ds[i-1].hk.Local.After = nil
		}
	}
	conns := map[connKey]*conn{}
	defer func() {
		for _, c := range conns {
			c.t.Close()
		}
	}()
	defer func() {
		for _, d := range ds { // antes de as conexões fecharem: é por elas que as travas saem
			_ = d.end(nil)
			if d.cfg.Project != "" {
				rep.Projects = append(rep.Projects, jsonProject{d.cfg.Project, d.tg.Name, d.status, d.rep.Plan, d.rep.Result, d.rep.Warnings, d.rep.Error})
			}
		}
	}()
	each := func(step func(*deploy) error) error {
		for _, d := range ds {
			if err := step(d); err != nil {
				return d.fail(err)
			}
		}
		return nil
	}
	if err := each((*deploy).check); err != nil {
		return err
	}
	if err := each((*deploy).before); err != nil {
		return err
	}
	if err := each((*deploy).scan); err != nil {
		return err
	}
	if err := each(func(d *deploy) error {
		k := keyOf(d.tg)
		opened := conns[k] == nil
		if opened {
			a.status.stage("Conectando em " + d.tg.Name + "...")
			t, err := a.env.Connect(ctx, d.tg, o.acceptNewHost)
			if err != nil {
				return err
			}
			conns[k] = &conn{t: t}
		}
		d.conn, d.t = conns[k], conns[k].t
		if opened && d.cfg.Project != "" { // o aviso do login é de quem conectou, e não do próximo a olhar
			d.transportWarnings()
		}
		return d.plan()
	}); err != nil {
		return err
	}
	if o.cmd == "plan" {
		return nil
	}
	if slices.ContainsFunc(ds, func(d *deploy) bool { return d.todo }) {
		qctx, stop := context.WithCancel(ctx) // perder a trava de um deles também encerra a pergunta
		defer stop()
		for _, d := range ds {
			defer context.AfterFunc(d.ctx, stop)()
		}
		if err := a.confirm(qctx, o); err != nil {
			for _, d := range ds {
				if d.lost.Load() {
					return d.fail(err)
				}
			}
			return err
		}
	}
	for i, d := range ds {
		if i > 0 && ctx.Err() != nil {
			err = ctx.Err()
		} else {
			if i == 0 || !d.lockLost() { // o envio dos anteriores pode ter demorado
				err = d.applyJob()
			}
			if err = d.end(err); err != nil {
				err = d.fail(err)
			}
		}
		if err != nil {
			a.printStopped(ds, o.json)
			return err
		}
		d.status = statusDone
	}
	return nil
}

// usage é o mesmo erro do parseCmd, para o comando cujo número de argumentos depende do config.
func usage(cmd string, n int) error {
	c, _ := findCommand(cmd)
	return usageError{fmt.Sprintf("%s espera 1 argumento(s), recebeu %d; uso: %s", cmd, n, c.usage())}
}

// pickJobs escolhe os envios pedidos, na ordem do arquivo, já com as variáveis conferidas.
func pickJobs(cfg *config.Config, o opts) ([]config.Job, error) {
	if len(cfg.Projects) == 0 {
		tg, err := cfg.Target(o.args[0])
		return []config.Job{{Config: cfg, Target: tg}}, err
	}
	for _, n := range o.args {
		if !slices.Contains(cfg.Projects, n) {
			return nil, noProject(cfg, n)
		}
	}
	if o.tname != "" && cfg.Targets[o.tname] == nil {
		_, err := cfg.Target(o.tname)
		return nil, err
	}
	var out []config.Job
	for _, j := range cfg.Jobs() {
		if len(o.args) > 0 && !slices.Contains(o.args, j.Config.Project) || o.tname != "" && j.Target.Name != o.tname {
			continue
		}
		if _, err := j.Config.Target(j.Target.Name); err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: nenhum dos projetos pedidos usa o alvo %q", config.ErrConfig, o.tname)
	}
	return out, nil
}

func noProject(cfg *config.Config, n string) error {
	hint := ""
	if cfg.Targets[n] != nil {
		hint = fmt.Sprintf("; %s é um alvo: use --target %s", n, n)
	}
	return fmt.Errorf("%w: projeto %q não existe (projetos: %s)%s", config.ErrConfig, n, strings.Join(cfg.Projects, ", "), hint)
}

// projectJobs são os envios do projeto name, só o do alvo target se escrito. Não cobra as variáveis: cada comando
// cobra as suas.
func projectJobs(cfg *config.Config, name, target string) ([]config.Job, error) {
	if !slices.Contains(cfg.Projects, name) {
		return nil, noProject(cfg, name)
	}
	if target != "" && cfg.Targets[target] == nil {
		_, err := cfg.Target(target)
		return nil, err
	}
	var out []config.Job
	var names []string
	for _, j := range cfg.Jobs() {
		if j.Config.Project != name {
			continue
		}
		names = append(names, j.Target.Name)
		if target == "" || j.Target.Name == target {
			out = append(out, j)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: projeto %q não usa o alvo %q (alvos dele: %s)", config.ErrConfig, name, target, strings.Join(names, ", "))
	}
	return out, nil
}

// sameSource recusa dois projetos que mandam a mesma pasta com builds diferentes: todos os builds rodam antes de
// ler as origens, e o último iria para os dois destinos.
func sameSource(jobs []config.Job) error {
	for i, a := range jobs {
		for _, b := range jobs[i+1:] {
			ha, hb := a.Target.Run.Local.Before, b.Target.Run.Local.Before
			if a.Config.Project != b.Config.Project && len(ha) > 0 && len(hb) > 0 && !slices.Equal(ha, hb) &&
				paths.Real(a.Config.Source) == paths.Real(b.Config.Source) {
				return fmt.Errorf("%w: %q e %q enviam a mesma pasta com hooks.local.before diferentes, e o último build iria para os dois; envie um de cada vez", config.ErrConfig, a.Config.Project, b.Config.Project)
			}
		}
	}
	return nil
}

// checkDestinations recusa dois envios no mesmo destino, ou um dentro do outro sem que o de fora o exclua: cada um
// apagaria ou cobriria o que é do outro. Também o destino local em cima da origem de outro projeto. Confere o
// arquivo inteiro, também o que não foi pedido agora.
// mirrored são os envios pedidos com --mirror: nenhum pode ter no destino o de um envio que não se sabe qual é.
// trusted: o config já passou pelo gate; sem isso, os links não são seguidos.
func checkDestinations(cfg *config.Config, cfgPath string, trusted bool, mirrored ...config.Job) error {
	if len(cfg.Projects) == 0 {
		return nil
	}
	disk := func(p string) string {
		if trusted {
			p = paths.Real(p)
		}
		return filepath.ToSlash(filepath.Clean(p))
	}
	type dest struct {
		j         config.Job
		srv, path string
		fold      bool
	}
	destOf := func(j config.Job) dest {
		tg := j.Target
		d := dest{j: j, srv: server(tg) + "\x00" + tg.User, path: path.Clean(tg.Path)}
		if tg.Type == "local" {
			d.path, d.fold = disk(tg.Path), runtime.GOOS == "windows"
		}
		return d
	}
	var all []dest
	for _, j := range cfg.Jobs() {
		// variável ausente deixa o campo vazio: sem destino não há o que comparar, e quem o usa já recebe o erro
		if tg := j.Target; tg.Path != "" && (tg.Type == "local" || tg.Host != "") {
			all = append(all, destOf(j))
		}
	}
	name := func(d dest) string { return jobLabel(d.j) }
	for _, d := range all {
		for _, o := range cfg.Jobs() {
			if d.j.Target.Type != "local" || o.Config.Project == d.j.Config.Project || o.Config.Source == "" {
				continue
			}
			if _, ok := below(d.path, disk(o.Config.Source), d.fold); ok {
				return fmt.Errorf("%w: o destino de %s é, ou contém, a pasta que o projeto %q envia", config.ErrConfig, name(d), o.Config.Project)
			}
		}
	}
	// clash é o erro de in ser o destino de out, ou ficar dentro dele sem que out o deixe em paz
	clash := func(out, in dest) error {
		rel, ok := below(out.path, in.path, out.fold)
		if !ok {
			return nil
		}
		if rel == "" {
			return fmt.Errorf("%w: %s e %s vão para o mesmo destino; mude o \"to\" de um deles", config.ErrConfig, name(out), name(in))
		}
		m, _, err := compileRules(out.j.Config, out.j.Target, cfgPath, trusted)
		if err != nil {
			return config.InProject(out.j.Config.Project, err)
		}
		if !m.Excluded(rel, true) {
			fix := fmt.Sprintf("acrescente %q ao exclude de %q", match.Literal(rel)+"/", out.j.Config.Project)
			if in.j.Target.PathVar || out.j.Target.PathVar { // o valor pode ser segredo
				fix = fmt.Sprintf("acrescente essa pasta ao exclude de %q", out.j.Config.Project)
			}
			return fmt.Errorf("%w: o destino de %s fica dentro do de %s; %s", config.ErrConfig, name(in), name(out), fix)
		}
		for _, f := range slices.Sorted(maps.Keys(out.j.Target.Files)) { // o send_as não obedece ao exclude
			if _, ok := below(rel, f, out.fold); ok {
				return fmt.Errorf("%w: o send_as de %s grava %q dentro do destino de %s", config.ErrConfig, name(out), f, name(in))
			}
		}
		for _, l := range slices.Sorted(maps.Keys(out.j.Config.Symlinks)) { // trocar a pasta por um link levaria o outro projeto junto
			_, over := below(l, rel, out.fold)
			if _, ok := below(rel, l, out.fold); ok || over {
				return fmt.Errorf("%w: o symlinks de %s cria %q no destino de %s, ou no caminho dele", config.ErrConfig, name(out), l, name(in))
			}
		}
		for _, f := range slices.Sorted(maps.Keys(out.j.Config.Folders)) {
			if sub, ok := below(rel, f, out.fold); ok && sub != "" { // a própria pasta do outro projeto pode ser criada
				return fmt.Errorf("%w: o folders de %s cria %q dentro do destino de %s", config.ErrConfig, name(out), f, name(in))
			}
		}
		return nil
	}
	for i, out := range all {
		for k, in := range all {
			if i == k || out.srv != in.srv {
				continue
			}
			if err := clash(out, in); err != nil {
				return err
			}
		}
	}
	for _, j := range mirrored {
		for _, u := range cfg.Jobs() {
			tg, other := j.Target, u.Target
			if other == tg || len(other.Missing) == 0 || !maySameServer(tg, other) {
				continue
			}
			risk := stateAtRisk(tg, other)
			if !risk && (other.Missing["user"] != "" || other.User == tg.User) {
				risk = other.Missing["path"] != ""
				if !risk {
					mine, theirs := destOf(j), destOf(u)
					risk = clash(mine, theirs) != nil || clash(theirs, mine) != nil
				}
			}
			if risk {
				return fmt.Errorf("%w: --mirror recusado: falta valor para %s em %s, que pode ter arquivos ou histórico no destino de %s, e o --mirror os apagaria; defina a variável ou envie sem --mirror",
					config.ErrConfig, missing(other), jobLabel(u), jobLabel(j))
			}
		}
	}
	return nil
}

// maySameServer diz se other pode ser o servidor de tg: o que falta pode ser igual, e o que se sabe e difere não é.
func maySameServer(tg, other *config.Target) bool {
	return other.Type == tg.Type && (other.Missing["host"] != "" || strings.EqualFold(other.Host, tg.Host)) &&
		(other.Missing["port"] != "" || other.Port == tg.Port)
}

// stateAtRisk diz se falta a variável sem a qual não se sabe se o histórico de other fica no destino de tg.
func stateAtRisk(tg, other *config.Target) bool {
	if other == tg || !maySameServer(tg, other) {
		return false
	}
	if other.Missing["state_dir"] != "" {
		return true
	}
	if other.StateDir == "" || other.StateDir == tg.StateDir || other.Missing["host"] == "" && other.Missing["port"] == "" {
		return false // com o servidor e a pasta conhecidos, ou iguais aos de tg, o plano já o poupa
	}
	_, in := below(path.Clean(tg.Path), path.Clean(other.StateDir), false)
	return in || transport.IsAbs(tg.Path) != transport.IsAbs(other.StateDir)
}

// missing lista as variáveis que faltam em tg: só os nomes, nunca os valores.
func missing(tg *config.Target) string {
	var vars []string
	for _, f := range []string{"host", "user", "port", "path", "state_dir"} {
		if v := tg.Missing[f]; v != "" {
			vars = append(vars, v+" ("+f+")")
		}
	}
	return strings.Join(vars, ", ")
}

// server identifica o servidor de um alvo, sem o usuário.
func server(tg *config.Target) string {
	return fmt.Sprintf("%s\x00%s\x00%d", tg.Type, strings.ToLower(tg.Host), tg.Port)
}

// below devolve in relativo a out, com a grafia de in, se in é out ("") ou fica dentro. "." é a pasta do login:
// contém todo caminho relativo que não sobe.
func below(out, in string, fold bool) (string, bool) {
	if out == "." && in != "." {
		return in, !path.IsAbs(in) && in != ".." && !strings.HasPrefix(in, "../")
	}
	a, b := strings.Split(strings.TrimSuffix(out, "/"), "/"), strings.Split(strings.TrimSuffix(in, "/"), "/")
	if len(b) < len(a) {
		return "", false
	}
	for i := range a {
		if a[i] != b[i] && !(fold && strings.EqualFold(a[i], b[i])) {
			return "", false
		}
	}
	return strings.Join(b[len(a):], "/"), true
}

// connKey junta o que faz duas conexões serem a mesma. A senha entra porque o mesmo alvo pode ter outra em cada projeto.
type connKey struct {
	typ, host, user, key, tls, password, passphrase string
	port, concurrency                               int
}

func keyOf(tg *config.Target) connKey {
	pw, _ := tg.LoginPassword(tg.Getenv) // o erro aparece no login
	pp, _ := tg.LoginPassphrase(tg.Getenv)
	return connKey{tg.Type, tg.Host, tg.User, tg.Key, tg.TLS, pw, pp, tg.Port, tg.Concurrency}
}

// conn é uma conexão, que envios diferentes podem dividir: há hospedagem que só aceita umas poucas.
type conn struct {
	t    transport.Transport
	seen int // avisos do transporte já entregues a algum envio
}

func jobLabel(j config.Job) string {
	if j.Config.Project == "" {
		return j.Target.Name
	}
	return j.Config.Project + " → " + j.Target.Name
}

// fail encerra o envio com err e devolve o erro que o comando mostra.
func (d *deploy) fail(err error) error {
	err = d.end(err)
	d.status = statusFailed
	if d.cfg.Project == "" {
		return err
	}
	_, msg := errText(err)
	d.rep.Error = d.a.scrub(msg)
	return jobError{d.label, err}
}

// applyJob é o apply com o nome do envio na frente, quando há mais de um.
func (d *deploy) applyJob() error {
	if d.todo && d.cfg.Project != "" && !d.o.json {
		fmt.Fprintf(d.a.out, "\n%s:\n", esc(d.label))
	}
	return d.apply()
}

// printStopped diz o que já está no ar e o que não chegou a ir, quando um push de projetos para no meio.
func (a *app) printStopped(ds []*deploy, json bool) {
	if json || ds[0].cfg.Project == "" {
		return
	}
	text := map[string]string{statusDone: "concluído", statusFailed: "falhou", statusNotStarted: "não começou"}
	for _, d := range ds {
		fmt.Fprintf(a.err, "%s: %s\n", text[d.status], esc(d.label))
	}
}

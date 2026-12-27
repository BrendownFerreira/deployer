package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/hooks"
	"github.com/BrendownFerreira/deployer/internal/match"
	"github.com/BrendownFerreira/deployer/internal/paths"
	"github.com/BrendownFerreira/deployer/internal/pull"
	"github.com/BrendownFerreira/deployer/internal/state"
	"github.com/BrendownFerreira/deployer/internal/transport"
)

// busyError: push em andamento e uma origem que roda comando no servidor (código 3, com a própria mensagem).
type busyError struct{ msg string }

func (e busyError) Error() string { return e.msg }

// leakError tem uma linha por item: escErr passa esc em cada uma, porque as quebras são daqui.
type leakError struct{ lines []string }

func (e leakError) Error() string { return strings.Join(e.lines, "\n") }
func (e leakError) Unwrap() error { return config.ErrConfig }

func (a *app) pull(ctx context.Context, o opts, rep *report) (err error) {
	file, err := config.Load(o.config)
	if err != nil {
		if hasProjects(o.config) { // o primeiro argumento não é o alvo
			rep.Target, rep.Project = o.tname, o.args[0]
		}
		return err
	}
	switch {
	case len(file.Projects) > 0: // o primeiro argumento é o projeto, e não o alvo
		rep.Target, rep.Project = o.tname, o.args[0]
	case o.tname != "":
		c, _ := findCommand("pull")
		return usageError{"--target só vale com projects; uso: " + c.usage()}
	}
	if err := a.gate(ctx, o, file); err != nil {
		return err
	}
	// cfg é o config do que se traz: com projects, o do projeto pedido, na forma do formato sem projects
	cfg, target := file, o.target
	if len(file.Projects) > 0 {
		jobs, err := projectJobs(file, o.args[0], o.tname)
		if err != nil {
			return err
		}
		if len(jobs) > 1 {
			var l []string
			for _, j := range jobs {
				l = append(l, j.Target.Name)
			}
			return fmt.Errorf("%w: projeto %q tem mais de um alvo: use --target (alvos: %s)", config.ErrConfig, o.args[0], strings.Join(l, ", "))
		}
		cfg, target = jobs[0].Config, jobs[0].Target.Name
		rep.Target = target
	}
	names, asks := pull.ParseAsks(o.sources)
	tg, list, err := cfg.PullTarget(target, names)
	if err != nil {
		return config.InProject(cfg.Project, err)
	}
	if o.force && len(names) == 0 {
		return fmt.Errorf("%w: --force exige ao menos uma origem escrita na linha", config.ErrConfig)
	}
	var secrets []string
	for _, src := range list {
		if len(asks[src.Name].Paths) > 0 && !src.Hooks.Empty() {
			return config.InProject(cfg.Project, fmt.Errorf("%w: alvo %q: origem %q tem hooks: peça a origem inteira", config.ErrConfig, tg.Name, src.Name))
		}
		secrets = append(secrets, src.HookSecrets...)
	}
	a.addSecrets(tg, secrets)
	for _, src := range list {
		if err := pull.CheckDest(cfg, o.config, tg, src); err != nil {
			return config.InProject(cfg.Project, err)
		}
		if _, err := match.NewBare(src.Exclude); err != nil {
			return config.InProject(cfg.Project, fmt.Errorf("%w: alvo %q: origem %q: %v", config.ErrConfig, tg.Name, src.Name, err))
		}
	}
	rules, err := rulesOfPush(file, o.config)
	if err != nil {
		return err
	}
	stateDir, err := paths.StateDir()
	if err != nil {
		return err
	}

	defer func() {
		if err != nil && ctx.Err() != nil { // o resto dos erros é só consequência do cancelamento
			err = errors.New("cancelado")
		}
	}()
	t, err := a.env.Connect(ctx, tg, o.acceptNewHost)
	if err != nil {
		return err
	}
	defer t.Close()
	warn := func(msgs ...string) { a.warn(rep, o.json, msgs...) }
	p := &puller{a: a, o: o, cfg: cfg, tg: tg, t: t, stateDir: stateDir, rules: rules, asks: asks, warn: warn,
		links: map[string]map[string]bool{}, gitWarned: map[string]bool{},
		res: &jsonPullResult{Downloaded: []jsonPulled{}, Verified: []jsonPulled{}, Failed: []jsonFailure{}, Hooks: []jsonPullHook{}}}
	defer func() {
		if w, ok := t.(interface{ Warnings() []string }); ok {
			warn(w.Warnings()...)
		}
	}()
	if err := a.checkLock(ctx, o, tg, list, t, warn); err != nil {
		return err
	}
	if !t.Caps().MTime {
		warn(noMTimeMsg)
	}

	var srcs []*pull.Source
	for _, src := range list {
		s, err := p.read(ctx, src)
		if err != nil {
			return err
		}
		srcs = append(srcs, s)
	}
	rep.Plan = toJSONPull(srcs)
	if !o.json {
		a.printPull(srcs, o.verbose)
	}
	failed := false
	for _, s := range srcs { // antes da pergunta: o plano em texto não mostra a origem em erro
		if s.State == pull.StateError {
			failed = true
			a.printFailure(s.Cfg.Name, "source", s.Err, s.Err.Error())
		}
	}
	if err := checkLeaks(ctx, cfg, srcs, rules, o.verbose); err != nil {
		return err
	}
	for _, s := range srcs {
		if err := p.gitCheck(ctx, s); err != nil {
			return err
		}
	}
	if o.dryRun {
		if failed {
			return errFailed
		}
		return nil
	}
	if slices.ContainsFunc(list, func(src *config.PullSource) bool { return hasRemote(src.Hooks) }) {
		rn, ok := t.(transport.Runner)
		if !ok {
			return errNoRunner
		}
		p.remote = hooks.Remote(rn, tg.Path)
	}
	if !o.yes && slices.ContainsFunc(srcs, hasWork) {
		if o.json { // com --json o plano não é mostrado, então não há o que confirmar
			return errors.New("pull --json precisa de --yes")
		}
		if !a.env.IsTTY() {
			return errors.New("pull precisa de --yes quando não há terminal")
		}
		fmt.Fprint(a.out, "Baixar? [s/N] ")
		if !yes(a.line(ctx)) {
			return errors.New("cancelado")
		}
	}
	rep.Result = p.res
	return p.run(ctx, srcs)
}

func hasBefore(h config.Hooks) bool { return len(h.Local.Before)+len(h.Remote.Before) > 0 }
func hasRemote(h config.Hooks) bool { return len(h.Remote.Before)+len(h.Remote.After) > 0 }

func has(s *pull.Source, actions ...pull.Action) bool {
	return slices.ContainsFunc(s.Items, func(it pull.Item) bool { return slices.Contains(actions, it.Action) })
}

// hasWork diz se s tem algo a baixar ou um hook que vai rodar.
func hasWork(s *pull.Source) bool {
	blocked := has(s, pull.Conflict, pull.Refused)
	switch {
	case s.State == pull.StateError:
		return false
	case hasBefore(s.Cfg.Hooks):
		return !blocked
	case !s.Cfg.Hooks.Empty() && !blocked && len(s.Skipped) == 0:
		return true
	}
	return has(s, pull.Download, pull.Verify)
}

// puller é o que a leitura e a execução das origens têm em comum.
type puller struct {
	a        *app
	o        opts
	cfg      *config.Config
	tg       *config.Target
	t        transport.Transport
	remote   hooks.Exec // nil quando nenhuma origem tem hooks.remote
	stateDir string
	rules    []pushRules
	asks     map[string]pull.Ask
	warn     func(...string)
	res      *jsonPullResult
	same     int
	bytes    int64
	pending  bool // algum after não rodou

	links     map[string]map[string]bool // por origem, os links pulados já avisados
	gitWarned map[string]bool            // origens que já receberam a linha do .gitignore
}

func (p *puller) registry(src *config.PullSource) *pull.Registry {
	return pull.OpenRegistry(p.stateDir, pull.KeyOf(p.o.config, p.tg, filepath.Join(p.cfg.Dir, filepath.FromSlash(src.To)), src))
}

// list lê a origem, sem avisos. O erro é só o que para tudo; o da origem fica em Source.Err, já sem segredos.
func (p *puller) list(ctx context.Context, src *config.PullSource) (*pull.Source, error) {
	s := pull.Read(ctx, pull.Params{T: p.t, Root: p.tg.Path, Project: p.cfg.Dir, Ask: p.asks[src.Name], All: p.o.all, Force: p.o.force,
		Reg: p.registry(src)}, src)
	if s.State == pull.StateError {
		if stops(ctx, s.Err) {
			return nil, fmt.Errorf("origem %q: %w", src.Name, s.Err)
		}
		s.Err = errors.New(p.a.scrub(destMsg(src.To, s.Err)))
	}
	return s, nil
}

// read é o list que também mostra os avisos da origem.
func (p *puller) read(ctx context.Context, src *config.PullSource) (*pull.Source, error) {
	s, err := p.list(ctx, src)
	if err != nil {
		return nil, err
	}
	if p.links[src.Name] == nil {
		p.links[src.Name] = map[string]bool{}
	}
	p.warn(sourceWarnings(p.tg, s, p.links[src.Name], p.o.verbose)...)
	return s, nil
}

// gitCheck avisa, uma vez por origem, quando o git não ignora o que vem dela. O erro é só cancelamento.
func (p *puller) gitCheck(ctx context.Context, s *pull.Source) error {
	rels := locals(s)
	if len(rels) == 0 || p.gitWarned[s.Cfg.Name] {
		return nil
	}
	left, err := pull.NotIgnored(ctx, p.cfg.Dir, rels)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		p.warn("não deu para conferir o .gitignore: " + err.Error())
	} else if len(left) > 0 {
		p.gitWarned[s.Cfg.Name] = true
		line := match.Literal(s.Cfg.To)
		if !s.File {
			line += "/"
		}
		p.warn(fmt.Sprintf("origem %s: o git não ignora o que vem do servidor; acrescente ao .gitignore: %s", s.Cfg.Name, line))
	}
	return nil
}

// stops diz se err para o comando inteiro, e não só a origem ou o arquivo.
func stops(ctx context.Context, err error) bool {
	return ctx.Err() != nil || errors.Is(err, transport.ErrLost) || errors.Is(err, transport.ErrSink)
}

func (p *puller) run(ctx context.Context, srcs []*pull.Source) (err error) {
	for _, s := range srcs {
		if err = p.source(ctx, s); err != nil {
			break
		}
	}
	if !p.o.json {
		head := "Concluído"
		if err != nil { // o que faltou não está em failed: "Concluído ... 0 falhas" enganaria
			head = "Interrompido"
		}
		fmt.Fprintf(p.a.out, "%s: %s (%s), %d em dia", head, count(len(p.res.Downloaded), "baixado"), size(p.bytes), p.same)
		if n := len(p.res.Verified); n > 0 {
			fmt.Fprint(p.a.out, ", "+count(n, "conferido"))
		}
		fmt.Fprintln(p.a.out, ", "+count(len(p.res.Failed), "falha"))
	}
	if err == nil && (len(p.res.Failed) > 0 || p.pending) {
		return errFailed
	}
	return err
}

func count(n int, one string) string {
	if n != 1 {
		one += "s"
	}
	return fmt.Sprintf("%d %s", n, one)
}

// failure anota uma falha em result.failed, sem imprimir.
func (p *puller) failure(path, op string, err error) jsonFailure {
	f := jsonFailure{p.a.scrub(path), op, p.a.scrub(err.Error())}
	p.res.Failed = append(p.res.Failed, f)
	return f
}

func (p *puller) fail(path, op string, err error) {
	f := p.failure(path, op, err)
	p.a.printFailure(f.Path, op, err, f.Err)
}

// source traz uma origem. O erro é só o que para tudo; o resto vai para result.failed.
func (p *puller) source(ctx context.Context, s *pull.Source) error {
	name, hk, run := s.Cfg.Name, s.Cfg.Hooks, s.Cfg.Run
	if s.State != pull.StateError && hasBefore(hk) && has(s, pull.Conflict, pull.Refused) {
		p.settle(s)
		p.warn(fmt.Sprintf("origem %s pulada: resolva os conflitos antes; nenhum comando rodou", name))
		return nil
	}

	after := []hookPhase{{"remote", "after", hk.Remote.After, run.Remote.After}, {"local", "after", hk.Local.After, run.Local.After}}
	defer func() { // sobra em after o que não rodou, qualquer que tenha sido a saída
		for i, label := range []string{"remoto", "local"} {
			for _, c := range after[i].shown {
				p.pending = true
				p.warn(fmt.Sprintf("origem %s: não rodou [%s] depois: %s; pode ter sobrado arquivo no servidor", name, label, c))
			}
		}
	}()
	if s.State == pull.StateError { // já impressa antes da pergunta
		p.failure(name, "source", s.Err)
		return nil
	}

	for _, h := range []hookPhase{{"local", "before", hk.Local.Before, run.Local.Before}, {"remote", "before", hk.Remote.Before, run.Remote.Before}} {
		if _, err := p.hooks(ctx, name, h); err != nil {
			if stops(ctx, err) {
				return err
			}
			p.fail(name, "source", err)
			p.warn(fmt.Sprintf("origem %s: hooks.%s.before falhou; pode ter sobrado arquivo no servidor", name, h.where))
			return nil
		}
	}
	if hasBefore(hk) {
		shown := s.Items
		var err error
		if s, err = p.read(ctx, s.Cfg); err != nil {
			return err
		}
		if err = p.recheck(ctx, s, shown); err != nil {
			if stops(ctx, err) {
				return err
			}
			p.fail(name, "source", err)
			return nil
		}
		if err = p.gitCheck(ctx, s); err != nil { // o que o before criou não estava no plano
			return err
		}
	}

	failed := len(p.res.Failed)
	p.settle(s)
	if has(s, pull.Download, pull.Verify) {
		if err := p.transfer(ctx, s); err != nil {
			return err
		}
	}
	if len(p.res.Failed) > failed || len(s.Skipped) > 0 {
		return nil
	}
	if len(after[0].shown)+len(after[1].shown) > 0 { // só antes do primeiro: ele pode apagar a origem
		now, err := p.list(ctx, s.Cfg)
		if err != nil {
			return err
		}
		if err := unchanged(s, now); err != nil {
			p.fail(name, "source", err)
			return nil
		}
	}
	for i, h := range after {
		n, err := p.hooks(ctx, name, h)
		after[i].shown = h.shown[n:]
		if err != nil {
			if stops(ctx, err) {
				return err
			}
			p.fail(name, "source", err)
			return nil
		}
	}
	return nil
}

// unchanged diz se now, relida depois da cópia, é a origem que veio: um after apagaria o que nasceu ou mudou no meio.
func unchanged(s, now *pull.Source) error {
	const msg = "a origem mudou no servidor durante a cópia; rode de novo"
	if now.State == pull.StateError {
		return fmt.Errorf("%s (%w)", msg, now.Err)
	}
	if now.State != s.State || now.AvailFiles != s.AvailFiles || !slices.Equal(now.Skipped, s.Skipped) ||
		!slices.EqualFunc(now.Items, s.Items, func(a, b pull.Item) bool {
			return a.Remote.Path == b.Remote.Path && a.Remote.Size == b.Remote.Size && a.Remote.MTime.Equal(b.Remote.MTime)
		}) {
		return errors.New(msg)
	}
	return nil
}

// settle conta os em dia e leva os conflitos e os recusados para result.failed.
func (p *puller) settle(s *pull.Source) {
	for _, it := range s.Items {
		switch it.Action {
		case pull.Same:
			p.same++
		case pull.Conflict, pull.Refused:
			p.fail(s.Cfg.Name+"/"+it.Remote.Path, string(it.Action), errors.New(it.Reason))
		}
	}
}

// recheck confere a origem relida depois do before contra o plano mostrado.
func (p *puller) recheck(ctx context.Context, s *pull.Source, shown []pull.Item) error {
	switch s.State {
	case pull.StateError:
		return s.Err
	case pull.StateHook:
		return errors.New("não existe no servidor")
	}
	pull.Recheck(shown, s.Items)
	if err := pull.CheckDest(p.cfg, p.o.config, p.tg, s.Cfg); err != nil {
		return err
	}
	return checkLeaks(ctx, p.cfg, []*pull.Source{s}, p.rules, p.o.verbose)
}

type hookPhase struct {
	where, phase string
	shown, run   []string
}

// hooks roda uma fase e diz quantos comandos dela foram até o fim, com ou sem sucesso.
func (p *puller) hooks(ctx context.Context, name string, h hookPhase) (int, error) {
	ex := p.remote
	if h.where == "local" {
		ex = hooks.Local(p.cfg.Dir)
	}
	res, err := p.a.runHooks(ctx, ex, p.o.json, h.where, h.phase, h.shown, h.run)
	n := 0
	for _, r := range res {
		p.res.Hooks = append(p.res.Hooks, jsonPullHook{name, r})
		if r.ExitCode != nil {
			n++
		}
	}
	return n, err
}

// transfer baixa o que falta de s e grava o registro. O erro é só o que para tudo.
func (p *puller) transfer(ctx context.Context, s *pull.Source) error {
	name := s.Cfg.Name
	d, err := pull.OpenDest(p.cfg.Dir, s.Dir())
	if err != nil {
		p.fail(name, "source", errors.New(destMsg(s.Cfg.To, err)))
		return nil
	}
	defer d.Close()
	const grew = "cresceu durante a cópia: veio até o tamanho listado"
	reg := p.registry(s.Cfg)
	out, err := pull.Transfer(ctx, p.t, p.tg.Path, s, d, reg, p.tg.Concurrency, func(o pull.Outcome) {
		if o.Err != nil {
			return
		}
		path := name + "/" + o.Item.Remote.Path
		if p.o.verbose && !p.o.json {
			fmt.Fprintf(p.a.err, "download %s\n", esc(path))
		}
		if o.Got.Grew {
			p.warn(path + " " + grew)
		}
	})
	for _, o := range out { // em ordem de nome, para o JSON não depender de quem chegou antes
		r := o.Item.Remote
		path := name + "/" + r.Path
		if o.Err != nil {
			op := "download"
			if errors.Is(o.Err, pull.ErrLocalChanged) || errors.Is(o.Err, pull.ErrDiffers) {
				op = "conflict"
			}
			p.fail(path, op, errors.New(destMsg(s.Cfg.To, o.Err)))
			continue
		}
		got := jsonPulled{Source: name, Path: r.Path, Local: s.Local(r.Path), Bytes: r.Size, Grew: o.Got.Grew}
		if o.Got.Same {
			p.res.Verified = append(p.res.Verified, got)
		} else {
			p.res.Downloaded = append(p.res.Downloaded, got)
			p.bytes = pull.AddBytes(p.bytes, r.Size)
		}
		if h := s.Cfg.Hooks; o.Got.Grew && len(h.Remote.After)+len(h.Local.After) > 0 {
			p.fail(path, "download", errors.New(grew))
		}
	}
	if err := reg.Save(context.WithoutCancel(ctx)); err != nil {
		p.warn(fmt.Sprintf("origem %s: registro não gravado: %v; o próximo pull compara os arquivos", name, err))
	}
	return err
}

// checkLock só consulta a trava do push. Ocupada, ela barra as origens que rodam comando no servidor.
func (a *app) checkLock(ctx context.Context, o opts, tg *config.Target, list []*config.PullSource, t transport.Transport, warn func(...string)) error {
	loc, err := state.Locate(ctx, tg, t) // loc.Warning fica de fora: o pull não guarda estado de deploy
	if err != nil {
		return err
	}
	li, err := state.Peek(ctx, loc)
	if err != nil || li == nil {
		return err
	}
	msg := lockedMsg(*li)
	if li.Abandoned(a.env.Now()) {
		warn(fmt.Sprintf("lock abandonado (%s)", msg))
		return nil
	}
	var remote []string
	for _, src := range list {
		if hasRemote(src.Hooks) {
			remote = append(remote, src.Name)
		}
	}
	if len(remote) > 0 && !o.dryRun {
		return busyError{fmt.Sprintf("%s; com comando no servidor: %s; espere o push terminar ou peça as outras pelo nome", msg, strings.Join(remote, ", "))}
	}
	warn(msg)
	return nil
}

// destMsg é o texto de err, de uma origem gravada em to.
func destMsg(to string, err error) string {
	if strings.Contains(err.Error(), "path escapes from parent") { // o os.Root não exporta este erro
		return fmt.Sprintf("o destino %s passa por um link que o pull não segue; aponte to para a pasta real", to)
	}
	return err.Error()
}

// sourceWarnings são os avisos da leitura de s. links são os pulados já avisados numa leitura anterior:
// eles contam no limite e não se repetem.
func sourceWarnings(tg *config.Target, s *pull.Source, links map[string]bool, verbose bool) (out []string) {
	if s.State != pull.StateOK {
		return nil
	}
	name := s.Cfg.Name
	if s.AvailFiles+len(s.Items)+len(s.Skipped) == 0 {
		msg := fmt.Sprintf("origem %s vazia", name)
		if tg.Type == "ftp" { // muitos servidores listam vazio em vez de negar
			msg += " ou sem permissão"
		}
		out = append(out, msg)
	}
	rest := 0
	for _, p := range s.Skipped {
		switch {
		case links[p]:
		case len(links) < listLimit || verbose:
			links[p] = true
			out = append(out, fmt.Sprintf("link ou arquivo especial pulado: %s/%s", name, p))
		default:
			rest++
		}
	}
	if rest > 0 {
		out = append(out, fmt.Sprintf("links ou arquivos especiais pulados em %s: mais %d (use -v para listar tudo)", name, rest))
	}
	if s.Left > 0 && len(s.Cfg.Hooks.Remote.After) > 0 {
		msg := fmt.Sprintf("%d arquivos não serão baixados, e hooks.remote.after pode apagá-los", s.Left)
		if s.Left == 1 {
			msg = "1 arquivo não será baixado, e hooks.remote.after pode apagá-lo"
		}
		out = append(out, fmt.Sprintf("origem %s: %s", name, msg))
	}
	return out
}

// locals são os caminhos daqui, relativos ao projeto, do que foi pedido e não foi recusado.
func locals(s *pull.Source) (out []string) {
	if s.State != pull.StateOK {
		return nil
	}
	for _, it := range s.Items {
		if it.Action != pull.Refused {
			out = append(out, s.Local(it.Remote.Path))
		}
	}
	return out
}

// hasProjects diz se o arquivo que o Load recusou é JSON com projects. Ilegível ou JSON quebrado: false.
func hasProjects(cfgPath string) bool {
	var v struct{ Projects json.RawMessage }
	data, err := os.ReadFile(cfgPath)
	return err == nil && json.Unmarshal(data, &v) == nil && v.Projects != nil
}

// pushRules é o que o próximo push de um projeto deixa de fora, por alvo. Sem projects há um só, sem nome.
type pushRules struct {
	project, source string
	targets         []pull.PushExclude
}

// rulesOfPush monta as regras de todos os projetos e alvos: o "to" de um pode cair no source de outro.
func rulesOfPush(file *config.Config, cfgPath string) (out []pushRules, err error) {
	for _, j := range file.Jobs() {
		cfg, tg := j.Config, j.Target
		if len(out) == 0 || out[len(out)-1].project != cfg.Project {
			out = append(out, pushRules{project: cfg.Project, source: cfg.Source})
		}
		x := pull.PushExclude{Target: tg.Name, Err: tg.ExcludeErr()}
		if x.Err == nil { // com a variável ausente o padrão ficou vazio, e o match falharia sem citá-la
			pats := pushExcludes(cfg, tg, cfgPath)
			if x.M, err = match.New(pats); err != nil {
				return nil, config.InProject(cfg.Project, inTarget(tg.Name, patternErr(cfg, tg, pats, err)))
			}
		}
		out[len(out)-1].targets = append(out[len(out)-1].targets, x)
	}
	return out, nil
}

// checkLeaks barra o que o próximo push enviaria de volta, com as linhas de exclude que faltam. cfg é o do que se
// traz; rules, o de todos os pushes.
func checkLeaks(ctx context.Context, cfg *config.Config, srcs []*pull.Source, rules []pushRules, verbose bool) error {
	var out []string
	add := func(l []string, s string) []string {
		if slices.Contains(l, s) {
			return l
		}
		return append(l, s)
	}
	lines := false
	for _, r := range rules {
		// sem projects, um bloco por alvo; com eles, um por projeto, que cita os alvos: o exclude é do projeto
		missing := map[string][]string{} // por alvo; com projects, tudo em ""
		calls := [][]pull.PushExclude{r.targets}
		if r.project != "" {
			calls = slices.Collect(slices.Chunk(r.targets, 1))
		}
		var names []string       // os alvos que enviariam, só com projects
		for _, s := range srcs { // uma chamada por origem: o erro do to igual ao source não diz de qual é
			rels := locals(s)
			if s.State == pull.StateHook {
				rels = []string{s.Cfg.To + "/"}
			}
			var leaks []pull.Leak
			for _, c := range calls {
				leaks = append(leaks, pull.Leaks(r.source, cfg.Dir, rels, c)...)
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			for _, l := range leaks {
				switch {
				case l.Err != nil && l.Target == "":
					of := ""
					if r.project != "" {
						of = fmt.Sprintf(" (source do projeto %q)", r.project)
					}
					out = add(out, fmt.Sprintf("origem %q: %v%s", s.Cfg.Name, l.Err, of))
				case l.Err != nil:
					out = add(out, l.Err.Error()+" (o pull confere o exclude de todos os alvos, para o que veio do servidor não voltar num push)")
				case r.project != "":
					names = add(names, fmt.Sprintf("%q", l.Target))
					missing[""] = add(missing[""], jsonLine(l.Line))
				default:
					missing[l.Target] = add(missing[l.Target], jsonLine(l.Line))
				}
			}
		}
		for _, n := range slices.Sorted(maps.Keys(missing)) {
			lines = true
			head := fmt.Sprintf("o próximo push para %q enviaria o que veio do servidor; acrescente ao exclude do deployer.json:", n)
			if r.project != "" {
				head = fmt.Sprintf("o próximo push de %q para %s enviaria o que veio do servidor; acrescente ao exclude do projeto %[1]q no deployer.json:", r.project, strings.Join(names, ", "))
			}
			out = append(out, head)
			for i, l := range missing[n] {
				if i == listLimit && !verbose {
					out = append(out, more(len(missing[n]), ""))
					break
				}
				out = append(out, "  "+l)
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	if lines {
		out = append(out, "excluir do push não apaga nada no servidor")
	}
	return leakError{out}
}

// jsonLine é s como string JSON, para colar no deployer.json: um "\[" cru ali seria inválido. Os controles que
// o encoding/json deixa crus saem como \uNNNN, porque o esc do terminal os trocaria por \xNN, também inválido.
func jsonLine(s string) string {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false) // "\u0026" no lugar de "&" vale, mas ninguém reconhece a linha
	_ = enc.Encode(s)
	var out strings.Builder
	for _, r := range strings.TrimSuffix(b.String(), "\n") {
		if !escapable(r) {
			out.WriteRune(r)
			continue
		}
		for _, u := range utf16.AppendRune(nil, r) {
			fmt.Fprintf(&out, `\u%04x`, u)
		}
	}
	return out.String()
}

type jsonPull struct {
	Sources       []jsonPullSource `json:"sources"`
	Files         []jsonPullFile   `json:"files"`
	DownloadFiles int              `json:"download_files"`
	DownloadBytes int64            `json:"download_bytes"`
}

type jsonPullSource struct {
	Name           string    `json:"name"`
	State          string    `json:"state"`
	Error          string    `json:"error,omitempty"`
	Path           string    `json:"path"`
	To             string    `json:"to"`
	AvailableFiles int       `json:"available_files"`
	AvailableBytes int64     `json:"available_bytes"`
	Same           int       `json:"same"`
	Hooks          jsonHooks `json:"hooks"`
}

type jsonPullFile struct {
	Source     string     `json:"source"`
	Path       string     `json:"path"`
	Size       int64      `json:"size"`
	MTime      *time.Time `json:"mtime"` // null quando o alvo não informa data
	Action     string     `json:"action"`
	Reason     string     `json:"reason,omitempty"`         // só em conflict e refused
	Overwrites bool       `json:"overwrites,omitempty"`     // coberto pelo --force: conflito, ou verify que pode dar diferente
	Replaces   *int64     `json:"replaces_bytes,omitempty"` // tamanho do arquivo daqui que o download substitui; ponteiro porque 0 também sai
}

type jsonPullResult struct {
	Downloaded []jsonPulled   `json:"downloaded"`
	Verified   []jsonPulled   `json:"verified"` // já eram iguais aqui, e só foram registrados
	Failed     []jsonFailure  `json:"failed"`
	Hooks      []jsonPullHook `json:"hooks"`
}

type jsonPulled struct {
	Source string `json:"source"`
	Path   string `json:"path"`
	Local  string `json:"local"` // relativo à pasta do projeto
	Bytes  int64  `json:"bytes"`
	Grew   bool   `json:"grew,omitempty"`
}

type jsonPullHook struct {
	Source string `json:"source"`
	hooks.Result
}

// listed diz se it aparece na lista: os em dia só onde servem para saber qual é o atual.
func listed(s *pull.Source, it pull.Item) bool {
	return it.Action != pull.Same || s.Cfg.Latest > 0 || s.ByPath
}

func toJSONPull(srcs []*pull.Source) *jsonPull {
	p := &jsonPull{Sources: []jsonPullSource{}, Files: []jsonPullFile{}}
	for _, s := range srcs {
		js := jsonPullSource{Name: s.Cfg.Name, State: s.State, Path: s.Cfg.Path, To: s.Cfg.To, Hooks: newJSONHooks(s.Cfg.Hooks)}
		if s.State == pull.StateError { // os números ficaram pela metade
			js.Error = s.Err.Error()
			p.Sources = append(p.Sources, js)
			continue
		}
		js.AvailableFiles, js.AvailableBytes = s.AvailFiles, s.AvailBytes
		for _, it := range s.Items {
			switch it.Action {
			case pull.Same:
				js.Same++
			case pull.Download, pull.Verify:
				p.DownloadFiles++
				p.DownloadBytes = pull.AddBytes(p.DownloadBytes, it.Remote.Size)
			}
			if !listed(s, it) {
				continue
			}
			f := jsonPullFile{Source: s.Cfg.Name, Path: it.Remote.Path, Size: it.Remote.Size, Action: string(it.Action),
				Overwrites: it.Force}
			if it.Action == pull.Download && it.Local != nil {
				n := it.Local.Size()
				f.Replaces = &n
			}
			if it.Remote.HasMTime {
				when := it.Remote.MTime.UTC()
				f.MTime = &when
			}
			if it.Action == pull.Conflict || it.Action == pull.Refused { // o download forçado guarda o motivo do conflito
				f.Reason = it.Reason
			}
			p.Files = append(p.Files, f)
		}
		p.Sources = append(p.Sources, js)
	}
	return p
}

func (a *app) printPull(srcs []*pull.Source, verbose bool) {
	conflicts, refused, failed, cmds := 0, 0, false, false
	for _, s := range srcs {
		if s.State == pull.StateError {
			failed = true
			continue
		}
		cmds = cmds || !s.Cfg.Hooks.Empty()
		head := fmt.Sprintf("%s: %s -> %s", esc(s.Cfg.Name), esc(s.Cfg.Path), esc(s.Cfg.To))
		if s.State == pull.StateHook {
			fmt.Fprintf(a.out, "%s (ainda não existe; o before a cria)\n", head)
			continue
		}
		asked, same, plain, hidden := 0, 0, 0, 0 // hidden: os que substituem arquivo daqui e ficam fora da lista
		var rows []string
		for _, it := range s.Items {
			if !it.Remote.Dir { // pasta recusada não está em AvailFiles
				asked++
			}
			sz, when := "  "+size(it.Remote.Size), ""
			if it.Remote.HasMTime {
				when = "  " + it.Remote.MTime.Local().Format("02/01/2006 15:04")
			}
			mark, rest := "!", "  "+it.Reason
			switch {
			case it.Action == pull.Download && it.Force:
				rest = sz + rest + "; será sobrescrito"
			case it.Action == pull.Download:
				if plain++; plain > listLimit && !verbose {
					if it.Local != nil {
						hidden++
					}
					continue
				}
				mark, rest = "+", sz+when
				if it.Local != nil {
					rest += "  substitui o daqui (" + size(it.Local.Size()) + ")"
				}
			case it.Action == pull.Verify:
				mark, rest = "?", sz+"  existe aqui com o mesmo tamanho; será comparado"
				if it.Force {
					rest += " e, se for diferente, sobrescrito"
				}
			case it.Action == pull.Same:
				if same++; !listed(s, it) {
					continue
				}
				mark, rest = "=", sz+when+"  em dia"
			case it.Action == pull.Refused:
				refused++
			default:
				if conflicts++; it.Local.Mode().IsRegular() {
					rest = sz + rest + "; --force sobrescreve"
				}
			}
			rows = append(rows, fmt.Sprintf("  %s %s%s", mark, esc(it.Remote.Path), esc(rest)))
		}
		if plain > listLimit && !verbose {
			note := ""
			if hidden == 1 {
				note = ", 1 substitui arquivo daqui"
			} else if hidden > 1 {
				note = fmt.Sprintf(", %d substituem arquivos daqui", hidden)
			}
			rows = append(rows, more(plain, note))
		}
		fmt.Fprintf(a.out, "%s (%d de %d", head, asked, s.AvailFiles)
		if same > 0 {
			fmt.Fprintf(a.out, "; %d em dia", same)
		}
		if s.Left > 0 {
			fmt.Fprint(a.out, "; --all mostra todos")
		}
		fmt.Fprintln(a.out, ")")
		for _, r := range rows {
			fmt.Fprintln(a.out, r)
		}
	}
	if cmds {
		fmt.Fprintln(a.out, "Comandos:")
		for _, s := range srcs {
			if s.State != pull.StateError {
				a.printCommands(esc(s.Cfg.Name)+" ", s.Cfg.Hooks)
			}
		}
	}
	p := toJSONPull(srcs)
	if p.DownloadFiles+conflicts+refused == 0 && !cmds && !failed {
		fmt.Fprintln(a.out, "Nada a baixar.")
		return
	}
	unit := "arquivos"
	if p.DownloadFiles == 1 {
		unit = "arquivo"
	}
	fmt.Fprintf(a.out, "A baixar: %d %s, %s", p.DownloadFiles, unit, size(p.DownloadBytes))
	if conflicts > 0 {
		fmt.Fprintf(a.out, ". Conflitos: %d", conflicts)
	}
	if refused > 0 {
		fmt.Fprintf(a.out, ". Recusados: %d", refused)
	}
	fmt.Fprintln(a.out)
}

// size escreve n como "4,3 MB" (base 1024).
func size(n int64) string {
	units := []string{"B", "KB", "MB", "GB", "TB"}
	v, u := float64(n), 0
	for ; v >= 1023.95 && u < len(units)-1; u++ { // 1023.95 já sairia como "1024,0"
		v /= 1024
	}
	if u == 0 {
		return fmt.Sprintf("%d B", n)
	}
	return strings.Replace(fmt.Sprintf("%.1f %s", v, units[u]), ".", ",", 1)
}

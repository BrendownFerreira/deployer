package cli

import (
	"bufio"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/BrendownFerreira/deployer/internal/apply"
	"github.com/BrendownFerreira/deployer/internal/buildinfo"
	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/hooks"
	"github.com/BrendownFerreira/deployer/internal/manifest"
	"github.com/BrendownFerreira/deployer/internal/match"
	"github.com/BrendownFerreira/deployer/internal/paths"
	"github.com/BrendownFerreira/deployer/internal/perm"
	"github.com/BrendownFerreira/deployer/internal/plan"
	"github.com/BrendownFerreira/deployer/internal/scan"
	"github.com/BrendownFerreira/deployer/internal/state"
	"github.com/BrendownFerreira/deployer/internal/transport"
	"github.com/BrendownFerreira/deployer/internal/trust"
	"github.com/BrendownFerreira/deployer/internal/update"
)

const (
	hashAlgo = "xxh3-128" // vai em manifest.Hash (design §6.2)

	noMTimeMsg = "a detecção de divergência neste alvo é só por tamanho (sem data de modificação)"
)

// errFailed marca "houve falhas" (código 1): o detalhe já foi impresso e está em result.failed ou no plano.
var errFailed = errors.New("falhas durante o envio")

var errNoRunner = fmt.Errorf("%w: hooks.remote exige um alvo que execute comandos (sftp)", config.ErrConfig)

// errLockLost: o push para no meio porque o lock deixou de ser dele.
var errLockLost = errors.New("outro push assumiu o lock deste alvo (ou o arquivo foi apagado); este parou no meio: rode plan para conferir o destino")

// opts guarda os valores das flags de todos os comandos; bindFlags (cli.go) diz quais flags cada comando tem.
type opts struct {
	global
	name, cmd, target                                                                 string
	yes, mirror, acceptNewHost, dryRun, forceUnlock, noHooks, allowEmpty, forceDelete bool
	force, check                                                                      bool     // init e pull --force, version --check
	all                                                                               bool     // pull --all
	sources                                                                           []string // origem[/caminho] do pull
	args                                                                              []string // plan e push: o alvo ou, com projects, os projetos
	tname                                                                             string   // --target
	proj                                                                              string   // explain --project
	dir                                                                               string   // skill install --dir
	project, userWide, noReference, agentSet                                          bool     // skill install --project, --global, --no-reference
	agent                                                                             string   // skill install --agent
}

func newReport(cmd, target string) *report {
	return &report{Format: 1, Command: cmd, Target: target, Warnings: []string{}, warned: map[string]bool{}}
}

// finish traduz err em código de saída e imprime o erro e, com --json, o objeto único.
func (a *app) finish(rep *report, g global, err error) int {
	code, msg := errText(err)
	if msg != "" {
		if je := (jobError{}); errors.As(err, &je) && !strings.Contains(msg, je.label) && !strings.Contains(msg, fmt.Sprintf("projeto %q", je.project())) {
			msg = je.label + ": " + msg
		}
		msg = a.scrub(msg)
		rep.Error = msg
		fmt.Fprintln(a.err, "erro: "+escErr(err, msg))
	}
	if g.json {
		a.writeJSON(rep)
	}
	return code
}

// errText é o código de saída e a mensagem de err; "" quando o detalhe já foi impresso.
func errText(err error) (code int, msg string) {
	var locked state.ErrLocked
	var busy busyError
	var use usageError
	switch {
	case err == nil:
	case errors.Is(err, errFailed):
		code = 1
	case errors.As(err, &use):
		code, msg = 2, use.msg
	case errors.Is(err, config.ErrConfig):
		code, msg = 2, err.Error()
	case errors.As(err, &locked):
		code, msg = 3, lockedMsg(locked.Info)
	case errors.As(err, &busy):
		code, msg = 3, busy.msg
	default:
		code, msg = 1, err.Error()
	}
	return code, msg
}

// joinErr é o errors.Join numa linha só: a quebra dele sairia escapada (\x0a) no terminal.
func joinErr(a, b error) error {
	if a == nil || b == nil {
		return cmp.Or(a, b)
	}
	return fmt.Errorf("%w; %w", a, b)
}

// escErr é o esc de msg, o texto de err; só as quebras de linha de um leakError ou SchemaError são daqui e ficam.
func escErr(err error, msg string) string {
	if !errors.As(err, new(leakError)) && !errors.As(err, new(config.SchemaError)) {
		return esc(msg)
	}
	lines := strings.Split(msg, "\n")
	for i := range lines {
		lines[i] = esc(lines[i])
	}
	return strings.Join(lines, "\n")
}

// printFailure imprime uma falha de err; path e msg já vêm sem segredos.
func (a *app) printFailure(path, op string, err error, msg string) {
	fmt.Fprintf(a.err, "falha (%s) %s: %s\n", esc(op), esc(path), escErr(err, msg))
}

func lockedMsg(li state.LockInfo) string {
	if li.Token == "" { // vazio: a conexão de quem o criava caiu no meio
		return "alvo em uso por outro push"
	}
	return fmt.Sprintf("alvo em uso por %s (pid %d) desde %s", li.Host, li.PID, li.Time.Local().Format(time.DateTime))
}

func (a *app) cmdRun(ctx context.Context, cmd string, args []string) int {
	o := opts{name: cmd, cmd: cmd}
	f := a.newFlagSet(cmd)
	bindFlags(cmd, f, &o)
	want, run := anyArgs, a.exec // quantos, só o config diz
	if cmd == "pull" {
		want, run = -1, a.pull
	}
	pos, code, ok := a.parseCmd(f, args, want)
	if !ok {
		return code
	}
	o.args = pos
	if len(pos) > 0 {
		o.target, o.sources = pos[0], pos[1:]
	}
	if o.dryRun && cmd == "push" {
		o.cmd = "plan"
	}
	rep := newReport(o.cmd, o.target)
	a.skillHint(rep, o.json)
	// O aviso de versão roda em paralelo ao comando e nunca muda o código de saída (design §7.8).
	uctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var upd <-chan *update.Info
	if a.env.Update != nil {
		upd = a.env.Update.Start(uctx, buildinfo.Version)
	}
	err := run(ctx, o, rep)
	var info *update.Info
	if err == nil || errors.Is(err, config.ErrUnknownKey) { // outra falha não espera pela consulta
		info = waitUpdate(upd)
	}
	return a.finishUpdate(rep, o.global, err, info)
}

// finishUpdate é o finish com o aviso de versão nova no fim.
func (a *app) finishUpdate(rep *report, g global, err error, info *update.Info) int {
	rep.Update = info
	code := a.finish(rep, g, err)
	if info != nil && !g.json {
		fmt.Fprintln(a.err, notice(info))
	}
	return code
}

// warn registra um aviso (sem duplicar, sem segredos) e, em modo texto, o imprime em stderr.
func (a *app) warn(rep *report, jsonMode bool, msgs ...string) {
	for _, m := range msgs {
		m = a.scrub(m)
		if rep.warned[m] {
			continue
		}
		rep.warned[m] = true
		rep.Warnings = append(rep.Warnings, m)
		if !jsonMode {
			fmt.Fprintln(a.err, "aviso: "+rep.label+esc(m))
		}
	}
}

func yes(line string) bool {
	return slices.Contains([]string{"s", "sim", "y", "yes"}, strings.ToLower(strings.TrimSpace(line)))
}

// line lê uma linha de stdin; o leitor é único porque um bufio novo por pergunta perderia o que já leu.
// Cancelar ctx devolve "" (a leitura fica pendente: o comando está terminando).
func (a *app) line(ctx context.Context) string { return a.lineTo(ctx, a.out) }

// lineTo é o line com a quebra de linha que falta escrita em w, onde a pergunta saiu.
func (a *app) lineTo(ctx context.Context, w io.Writer) string {
	if a.rd == nil {
		a.rd = bufio.NewReader(a.in)
	}
	got := make(chan string, 1)
	go func() {
		s, _ := a.rd.ReadString('\n')
		got <- s
	}()
	select {
	case s := <-got:
		if !strings.HasSuffix(s, "\n") { // sem Enter, o que vem depois sairia grudado na pergunta
			fmt.Fprintln(w)
		}
		return s
	case <-ctx.Done():
		fmt.Fprintln(w)
		return ""
	}
}

// assessConfig lê o arquivo, resume o que há de sensível nele e acha a pasta de estado (só quando sensível).
func assessConfig(path string, cfg *config.Config) (data []byte, sum trust.Summary, dir string, err error) {
	if data, err = os.ReadFile(path); err != nil {
		return nil, sum, "", fmt.Errorf("%w: %v", config.ErrConfig, err)
	}
	if sum, err = trust.Assess(cfg, data); err != nil {
		return nil, sum, "", fmt.Errorf("%w: %v", config.ErrConfig, err)
	}
	if !sum.Sensitive {
		return data, sum, "", nil
	}
	if dir, err = paths.StateDir(); err != nil {
		return nil, sum, "", fmt.Errorf("%w: não encontrei a pasta de estado: %v", config.ErrConfig, err)
	}
	return data, sum, dir, nil
}

// gate para antes de qualquer conexão ou comando se o config é sensível e ninguém confiou nele.
// shortcut: o arquivo é lido de novo depois do Load; quem troca o arquivo entre as duas leituras já pode escrever nele.
func (a *app) gate(ctx context.Context, o opts, cfg *config.Config) error {
	data, sum, dir, err := assessConfig(o.config, cfg)
	if err != nil || !sum.Sensitive {
		return err
	}
	hash := trust.ConfigHash(cfg, data)
	if trust.Trusted(dir, o.config, hash) {
		return nil
	}
	if a.env.IsTTY() && !o.json {
		printTrust(a.out, o.config, sum)
		fmt.Fprint(a.out, "Confiar neste deployer.json? [s/N] ")
		if !yes(a.line(ctx)) {
			return fmt.Errorf("%w: cancelado: deployer.json não confiado", config.ErrConfig)
		}
		if err := trust.Record(dir, o.config, hash); err != nil {
			return fmt.Errorf("%w: não consegui gravar a confiança: %v", config.ErrConfig, err)
		}
		return nil
	}
	return fmt.Errorf("%w: deployer.json não confiável: revise-o e rode deployer trust -c \"%s\"", config.ErrConfig, esc(o.config))
}

// addSecrets põe em a.secrets as senhas do alvo e os valores usados nos hooks, para a saída nunca os mostrar.
func (a *app) addSecrets(tg *config.Target, hook []string) {
	for _, e := range []string{tg.PasswordEnv, tg.PassphraseEnv} {
		if e != "" {
			a.secrets = append(a.secrets, a.env.Getenv(e), tg.Getenv(e))
		}
	}
	for _, get := range []func(func(string) string) (string, error){tg.LoginPassword, tg.LoginPassphrase} {
		if s, err := get(tg.Getenv); err == nil { // o erro de leitura aparece no login
			hook = append(slices.Clip(hook), s)
		}
	}
	for _, sec := range hook {
		a.secrets = append(a.secrets, sec)
		if strings.ContainsAny(sec, "\r\n") { // o filtro é por linha: cada linha de um segredo multilinha também vale
			for _, l := range strings.Split(sec, "\n") {
				if l = strings.TrimSpace(l); len(l) >= 4 { // linhas curtas ("{", "a") mascarariam saída legítima
					a.secrets = append(a.secrets, l)
				}
			}
		}
	}
}

// runHooks roda uma fase de hooks e devolve os resultados sem segredos, também quando falha.
func (a *app) runHooks(ctx context.Context, ex hooks.Exec, jsonMode bool, where, phase string, shown, run []string) ([]hooks.Result, error) {
	if len(run) == 0 {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var out io.Writer = io.Discard
	var lw *lineWriter
	if !jsonMode {
		lw = &lineWriter{a: a}
		out = lw
	}
	res, err := hooks.RunPhase(ctx, ex, where, phase, shown, run, out, jsonMode)
	if lw != nil {
		lw.flush()
	}
	for i := range res {
		if len(res[i].Output) >= 64<<10 { // saída cortada: o começo pode ter um pedaço de segredo; descarta até o 1º \n
			_, rest, _ := strings.Cut(res[i].Output, "\n")
			res[i].Output = rest
		}
		res[i].Output = a.scrub(plain(res[i].Output))
	}
	return res, err
}

// deploy é um envio: um projeto num alvo. Cada fase deixa aqui o que a seguinte usa.
type deploy struct {
	a        *app
	o        opts
	rep      *report
	cfg      *config.Config
	tg       *config.Target
	hk       config.Hooks // o que o plano mostra e o push executa
	label    string       // o alvo; com projects, "projeto → alvo"
	status   string
	useHooks bool

	ctx    context.Context // cancelado quando a trava é perdida
	cancel context.CancelFunc
	lock   *state.Lock
	lost   atomic.Bool

	m       *match.Matcher
	r       *perm.Resolver
	entries []manifest.Entry
	noFiles bool              // a origem não tem nenhum arquivo, fora os de files
	fsrc    map[string]string // files: destino -> origem absoluta
	fdirs   []string          // pastas de files e folders que a origem não tem
	kept    map[string]bool   // pastas de folders com keep que já existem: nem modo nem dono mudam

	conn    *conn
	all     []config.Job        // todos os envios do config, também os que não foram pedidos
	t       transport.Transport // o de conn
	loc     state.Location
	prev    *manifest.Manifest
	remote  map[string]transport.Info
	orphans []string // temporários de envios interrompidos: fora do plano, apagados em todo push
	p       plan.Plan
	todo    bool // há o que aplicar ou rodar
	rex     hooks.Exec

	hres []hooks.Result
	res  *jsonResult
}

// newDeploy prepara o envio de j. Com projects, ele escreve num relatório próprio, que vira um item de rep.Projects.
func (a *app) newDeploy(ctx context.Context, o opts, rep *report, j config.Job) *deploy {
	d := &deploy{a: a, o: o, rep: rep, cfg: j.Config, tg: j.Target, hk: j.Target.Hooks, useHooks: o.cmd == "push" && !o.noHooks, label: jobLabel(j), status: statusNotStarted}
	if j.Config.Project != "" {
		d.rep = newReport(o.cmd, d.tg.Name)
		d.rep.label = esc(d.label) + ": "
	}
	if o.noHooks {
		d.hk = config.Hooks{}
	}
	d.ctx, d.cancel = context.WithCancel(ctx)
	return d
}

func (d *deploy) warn(msgs ...string) { d.a.warn(d.rep, d.o.json, msgs...) }

func (d *deploy) setResult(res *jsonResult) { d.res, d.rep.Result = res, res }

func (d *deploy) runHooks(ex hooks.Exec, where, phase string, shown, run []string) error {
	if len(shown) == 0 { // tirados deste envio: rodam em outro alvo do mesmo projeto
		return nil
	}
	res, err := d.a.runHooks(d.ctx, ex, d.o.json, where, phase, shown, run)
	d.hres = append(d.hres, res...)
	return err
}

// lockLost confere no destino: a renovação só nota a perda até um minuto depois.
func (d *deploy) lockLost() bool {
	if !d.lost.Load() && d.lock != nil && !d.lock.Held(context.WithoutCancel(d.ctx)) {
		d.lost.Store(true)
	}
	return d.lost.Load()
}

// end solta a trava, completa o relatório e devolve o erro final. A conexão ainda precisa estar aberta.
func (d *deploy) end(err error) error {
	defer d.cancel()
	if d.lock != nil {
		if rerr := d.lock.Release(); rerr != nil {
			d.warn(fmt.Sprintf("a trava do alvo não foi apagada (%v); se o próximo push for recusado, tente de novo em 3 minutos", rerr))
		}
		d.lock = nil
	}
	if len(d.hres) > 0 {
		if d.res == nil {
			d.setResult(newResult(apply.Result{}))
		}
		d.res.Hooks = d.hres
	}
	if d.lost.Load() { // o resto dos erros é só consequência do cancelamento
		return errLockLost
	}
	return err
}

// confirm pergunta antes de aplicar, a menos que --yes já tenha respondido.
func (a *app) confirm(ctx context.Context, o opts) error {
	if !o.yes {
		if o.json { // com --json o plano não é mostrado, então não há o que confirmar
			return errors.New("push --json precisa de --yes")
		}
		if !a.env.IsTTY() {
			return errors.New("push precisa de --yes quando não há terminal")
		}
		fmt.Fprint(a.out, "Aplicar? [s/N] ")
		if !yes(a.line(ctx)) {
			return errors.New("cancelado")
		}
	}
	return nil
}

// check confere as regras e a origem de files, sem conectar nem rodar nada.
func (d *deploy) check() (err error) {
	cfg, tg := d.cfg, d.tg
	warnings, err := cfg.LostPrivate()
	d.warn(warnings...)
	if err != nil {
		return err
	}
	if d.m, d.r, err = compileRules(cfg, tg, d.o.config, true); err != nil {
		return err
	}
	for dest := range tg.Files { // antes de qualquer hook: origem ausente não pode deixar o build rodar
		if _, err := filesSource(cfg, tg, dest); err != nil {
			return err
		}
	}
	return nil
}

// before roda hooks.local.before.
func (d *deploy) before() error {
	if d.o.cmd == "plan" && len(d.hk.Local.Before) > 0 {
		d.warn("o plano não reflete o build: hooks.local.before só roda no push")
	}
	if d.useHooks {
		if err := d.runHooks(hooks.Local(d.cfg.Dir), "local", "before", d.hk.Local.Before, d.tg.Run.Local.Before); err != nil {
			return err
		}
		d.a.addSecrets(d.tg, nil) // o hook pode ter acabado de gravar o arquivo da senha
	}
	return nil
}

// scan lê a origem, depois de local.before.
func (d *deploy) scan() error {
	a, cfg, tg, ctx := d.a, d.cfg, d.tg, d.ctx
	// o Load compara só o texto, porque roda antes da confiança; aqui os links já podem ser seguidos
	if tg.Type == "local" {
		_, in := paths.Under(cfg.Source, tg.Path)
		_, over := paths.Under(tg.Path, cfg.Source)
		if in || over {
			return fmt.Errorf("%w: alvo %q: path e source se sobrepõem (um contém o outro) quando os links são seguidos", config.ErrConfig, tg.Name)
		}
	}

	cacheFile := ""
	if dir, err := paths.CacheDir(); err == nil { // sem pasta de cache o scan só roda sem cache
		sum := sha256.Sum256([]byte(paths.Real(cfg.Source))) // um link trocado de alvo não pode reusar o cache do anterior
		cacheFile = filepath.Join(dir, "hash-cache", hex.EncodeToString(sum[:])[:16]+".json")
	}
	a.status.stage("Lendo os arquivos do projeto...")
	sc, err := scan.Scan(ctx, cfg.Source, d.m, d.r, cacheFile)
	if err != nil {
		return err
	}
	d.warn(sc.Warnings...)
	d.noFiles = !slices.ContainsFunc(sc.Entries, func(e manifest.Entry) bool { return e.Kind == manifest.File })
	if d.fsrc, d.fdirs, err = addFiles(cfg, tg, d.r, &sc); err != nil {
		return err
	}
	d.entries = sc.Entries
	return d.addFolders()
}

func (d *deploy) transportWarnings() {
	if w, ok := d.t.(interface{ Warnings() []string }); ok {
		l := w.Warnings()
		d.warn(l[min(d.conn.seen, len(l)):]...)
		d.conn.seen = len(l)
	}
}

// plan pega a trava (no push), lê o destino por d.t, monta o plano e o mostra.
func (d *deploy) plan() error {
	a, o, tg, ctx, t := d.a, d.o, d.tg, d.ctx, d.t
	loc, err := state.Locate(ctx, tg, t)
	if err != nil {
		return err
	}
	d.loc = loc
	if loc.Warning != "" {
		d.warn(loc.Warning)
	}
	guard, undecided := newStateGuard(ctx, t, tg, loc)
	for _, j := range d.all { // o histórico dos outros envios também não é lixo do destino
		if o := j.Target; o != tg && o.StateDir != "" && server(o) == server(tg) {
			g, u := newStateGuard(ctx, t, tg, state.Location{Dir: transport.Join(o.StateDir, state.TargetID(o)), Remote: true})
			guard.rels = append(guard.rels, g.rels...)
			undecided = undecided || u && d.cfg.Project != ""
		}
		// com projects, checkDestinations já recusou; sem ele, versões publicadas aceitavam, e só avisa
		if d.cfg.Project == "" && d.o.cmd == "push" && d.o.mirror && stateAtRisk(tg, j.Target) {
			d.warn(fmt.Sprintf("falta valor para %s em %s, e o --mirror pode apagar o histórico desse alvo", missing(j.Target), jobLabel(j)))
		}
	}
	if undecided {
		const msg = "não dá para saber se a pasta de estado fica dentro de path (um é relativo e o destino não informa a home); use caminhos absolutos em path e state_dir"
		if o.cmd == "push" && o.mirror {
			return fmt.Errorf("%w: --mirror recusado: %s", config.ErrConfig, msg)
		}
		d.warn(msg)
	}
	if !t.Caps().MTime {
		d.warn(noMTimeMsg)
	}

	if o.cmd == "plan" {
		li, err := state.Peek(ctx, loc)
		if err != nil {
			return err
		}
		if li != nil {
			if li.Abandoned(a.env.Now()) {
				d.warn(fmt.Sprintf("lock abandonado (%s); o próximo push assume sozinho", lockedMsg(*li)))
			} else {
				d.warn(lockedMsg(*li))
			}
		}
	} else {
		var stale *state.LockInfo
		d.lock, stale, err = state.Acquire(ctx, loc, o.forceUnlock, func() { d.lost.Store(true); d.cancel() })
		if err != nil {
			return err
		}
		if stale != nil {
			d.warn(fmt.Sprintf("assumindo lock anterior (%s)", lockedMsg(*stale)))
		}
	}

	var prevWarn string
	d.prev, prevWarn, err = state.Latest(ctx, loc)
	if err != nil {
		return err
	}
	if prevWarn != "" {
		d.warn(prevWarn)
	}
	a.status.stage("Lendo o destino...")
	seen, prune := 0, guard.prune(d.m)
	infos, err := t.List(ctx, tg.Path, func(rel string, dir bool) bool { // chamado para cada item: serve de contador
		if prune(rel, dir) {
			return true
		}
		seen++
		a.status.update(func() string { return fmt.Sprintf("Lendo o destino... %d itens", seen) })
		return false
	})
	if err != nil {
		return err
	}
	remote := make(map[string]transport.Info, len(infos))
	d.remote = remote
	for _, i := range infos {
		if !i.Dir && transport.IsTemp(i.Path) {
			d.orphans = append(d.orphans, i.Path)
			continue
		}
		remote[i.Path] = i
	}
	for dest := range d.fsrc { // a listagem não os traz (estão no exclude): sem isto todo push os reenvia
		switch i, err := t.Stat(ctx, transport.Join(tg.Path, dest)); {
		case err == nil:
			if d.cfg.KeepFiles[dest] { // não é nem comparado: o que está lá é do destino
				d.entries = slices.DeleteFunc(d.entries, func(e manifest.Entry) bool { return e.Path == dest })
				continue
			}
			i.Path = dest
			remote[dest] = i
		case !errors.Is(err, fs.ErrNotExist):
			return fmt.Errorf("stat de %s: %w", dest, err)
		}
	}
	for _, dir := range d.fdirs { // pasta que a origem não tem (em geral excluída): existente vale como está, sem mkdir nem chmod
		switch i, err := t.Stat(ctx, transport.Join(tg.Path, dir)); {
		case err == nil && i.Dir:
			i.Path = dir
			remote[dir] = i
			if _, ok := d.cfg.Folders[dir]; ok {
				continue
			}
			for k := range d.entries {
				if d.entries[k].Path == dir {
					d.entries[k].Mode = ""
				}
			}
		case err == nil: // um link levaria o arquivo, que costuma ser segredo, para fora da raiz do destino
			return fmt.Errorf("a pasta %q no destino é um link ou não é uma pasta: %s não grava através dela; aponte %[2]s para a pasta real", dir, d.dirKey(dir))
		case !errors.Is(err, fs.ErrNotExist):
			return fmt.Errorf("stat de %s: %w", dir, err)
		}
	}
	d.keepFolders()
	links, err := d.planLinks(guard, undecided)
	if err != nil {
		return err
	}
	if len(d.orphans) > 0 {
		d.warn(fmt.Sprintf("temporários órfãos no destino: %d", len(d.orphans)))
	}
	var linked []string
	for _, e := range d.entries { // o plano não grava através do link, e sozinho sairia com 0 deixando o destino velho
		if e.Kind == manifest.Dir && d.remote[e.Path].Symlink {
			d.warn(e.Path + ": é um link no destino; nada abaixo dela será enviado (aponte o alvo para a pasta real, ou apague o link)")
			linked = append(linked, e.Path)
		}
	}
	owners, err := d.owners()
	if err != nil {
		return err
	}
	p := plan.Build(plan.Input{Local: d.entries, Prev: d.prev, Remote: d.remote, Caps: t.Caps(), Mirror: o.mirror, Keep: d.protected(), Owners: owners})
	guard.filter(&p)
	links = d.ready(links, p)
	p.Links = links
	d.p = p
	jp := toJSONPlan(p, d.fsrc)
	if d.cfg.Project != "" {
		jp.Folders, jp.Symlinks, jp.Owner = d.foldersPlan(), linksPlan(links), ownerPlan(p.Chown)
	}
	jp.Hooks = newJSONHooks(d.hk)
	d.rep.Plan = jp
	if !o.json {
		if d.cfg.Project != "" {
			fmt.Fprintln(a.out)
		}
		shown := p // o link barrado não será sobrescrito, que é o que o título das divergências diz
		shown.Drift = slices.DeleteFunc(slices.Clone(p.Drift), func(d string) bool { return slices.Contains(linked, d) })
		a.printPlan(d.label, shown, d.cfg.FilesKey(), d.filesShown(), jp.Folders, d.hk, o.verbose)
	}
	del := len(p.Delete)
	for _, l := range links {
		if l.Action == plan.LinkReplace {
			del += max(1, len(l.Items))
		}
	}
	if d.noFiles && del > 0 && !o.allowEmpty { // em geral um build que falhou calado
		msg := fmt.Sprintf("a origem não tem nenhum arquivo e o push apagaria %d no destino; se é isso mesmo, use push --allow-empty", del)
		if o.cmd == "push" {
			return errors.New(msg)
		}
		d.warn(msg)
	}
	if o.cmd == "plan" {
		d.status = statusPlanned
	}
	d.todo = o.cmd == "push" && (!p.Empty() || d.useHooks && needsRun(d.hk))
	if !d.todo {
		d.transportWarnings()
		return nil
	}
	if d.useHooks && len(d.hk.Remote.Before)+len(d.hk.Remote.After) > 0 {
		rn, ok := t.(transport.Runner)
		if !ok {
			return errNoRunner
		}
		d.rex = hooks.Remote(rn, tg.Path)
	}
	return nil
}

// removeOrphans só roda com o lock; falha vira aviso.
func (d *deploy) removeOrphans() {
	for _, o := range d.orphans {
		if err := d.t.Remove(d.ctx, transport.Join(d.tg.Path, o)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			d.warn(fmt.Sprintf("temporário órfão não apagado: %s: %v", o, err))
		}
	}
}

// apply envia o que o plano mostrou, grava o estado e roda os hooks que faltam.
func (d *deploy) apply() error {
	if !d.todo {
		d.removeOrphans()
		d.setResult(newResult(apply.Result{}))
		return d.saveMarks()
	}
	a, o, tg, ctx, t, p := d.a, d.o, d.tg, d.ctx, d.t, d.p
	d.removeOrphans()
	d.setResult(newResult(apply.Result{}))
	var saveErr error
	sctx := context.WithoutCancel(ctx)
	writeLog := func(hooksOK bool) {
		if d.lockLost() {
			return
		}
		host, _ := os.Hostname()
		line := struct {
			Time     string `json:"time"`
			Origin   string `json:"origin"`
			Target   string `json:"target"`
			Uploaded int    `json:"uploaded"`
			Deleted  int    `json:"deleted"`
			Chmodded int    `json:"chmodded"`
			Failed   int    `json:"failed"`
			Hooks    int    `json:"hooks"`
			HooksOK  bool   `json:"hooks_ok"`
			OK       bool   `json:"ok"`
		}{a.env.Now().UTC().Format(time.RFC3339), host, tg.Name, len(d.res.Uploaded), len(d.res.Deleted), len(d.res.Chmodded), len(d.res.Failed), len(d.hres), hooksOK, len(d.res.Failed) == 0 && hooksOK}
		if err := state.AppendLog(sctx, d.loc, line); err != nil {
			saveErr = joinErr(saveErr, fmt.Errorf("deploys.log não gravado: %w", err))
		}
	}
	if d.useHooks {
		// o hook remoto roda com "cd <path> || exit 1": no 1º deploy o path ainda não existe (o envio o criaria)
		if d.rex != nil {
			if err := t.Mkdir(ctx, tg.Path); err != nil {
				writeLog(false)
				return joinErr(fmt.Errorf("não consegui criar o path antes dos hooks remotos: %w", err), saveErr)
			}
		}
		if err := d.runHooks(d.rex, "remote", "before", d.hk.Remote.Before, tg.Run.Remote.Before); err != nil {
			writeLog(false)
			return joinErr(err, saveErr)
		}
	}
	if !p.Empty() {
		show, sent := a.applyStatus(p, d.entries)
		progress := func(op, p string) {
			if o.verbose && !o.json {
				fmt.Fprintf(a.err, "%s %s\n", op, esc(p))
			}
			show(op, p)
		}
		pr := d.params()
		pr.ForceDelete, pr.Progress, pr.Sent = o.forceDelete, progress, sent
		ares, man := apply.Run(ctx, pr)
		d.warn(ares.Warnings...)
		d.transportWarnings()
		if tg.Type == "ftp" && !t.Caps().Chmod { // o aviso do transporte é geral; o de um segredo cita o arquivo
			idx := man.Index()
			for _, e := range d.entries {
				if g := idx[e.Path]; e.Files && g != nil && g.Mode != e.Mode {
					d.warn(fmt.Sprintf("%s: pode ter ficado sem a permissão %s, que o servidor não aplica; confira quem pode ler esse arquivo", e.Path, e.Mode))
				}
			}
		}

		d.setResult(a.buildResult(ares))
		if !o.json {
			fmt.Fprintf(a.out, "Concluído: %d enviados, %d apagados, %d chmod, %d falhas\n", len(d.res.Uploaded), len(d.res.Deleted), len(d.res.Chmodded), len(d.res.Failed))
		}

		// O manifesto parcial e o log valem mesmo com Ctrl-C ou falhas: é o que permite retomar.
		if d.lockLost() {
			return errLockLost // o estado agora é do outro push: gravar aqui passaria por cima do dele
		}
		saveErr = d.save(man)
	} else {
		saveErr = d.saveMarks()
		d.transportWarnings() // plano vazio com hooks: os avisos do transporte também valem
	}

	// Falha de envio ou de gravação do manifesto: os hooks after não rodam.
	var hookErr error
	if d.useHooks && len(d.res.Failed) == 0 && saveErr == nil {
		if hookErr = d.runHooks(d.rex, "remote", "after", d.hk.Remote.After, tg.Run.Remote.After); hookErr == nil {
			hookErr = d.runHooks(hooks.Local(d.cfg.Dir), "local", "after", d.hk.Local.After, tg.Run.Local.After)
		}
	}
	if !p.Empty() || len(d.hres) > 0 {
		writeLog(hookErr == nil)
	}
	if saveErr != nil {
		return saveErr
	}
	if len(d.res.Failed) > 0 {
		return errFailed
	}
	return hookErr
}

func (d *deploy) params() apply.Params {
	return apply.Params{T: d.t, Root: d.tg.Path, Src: d.cfg.Source, Plan: d.p, Local: d.entries, Prev: d.prev, Remote: d.remote,
		Files: d.fsrc, FilesKey: d.cfg.FilesKey(), Keep: d.cfg.KeepFiles, Concurrency: d.tg.Concurrency, OwnerRules: d.ownerRules()}
}

func (d *deploy) save(man *manifest.Manifest) error {
	host, _ := os.Hostname()
	man.Hash, man.Origin = hashAlgo, host
	if err := state.Save(context.WithoutCancel(d.ctx), d.loc, man, d.tg.Keep); err != nil {
		return fmt.Errorf("manifesto não gravado: %w", err)
	}
	return nil
}

// saveMarks grava o histórico de um push sem nada a enviar quando ele ainda não sabe que um item nunca pode ser
// apagado: depois de o item sair do config, só o histórico lembra disso.
func (d *deploy) saveMarks() error {
	if d.o.cmd != "push" {
		return nil
	}
	prev := map[string]*manifest.Entry{}
	if d.prev != nil {
		prev = d.prev.Index()
	}
	marked := func(p string) bool { return prev[p] != nil && prev[p].Files }
	// sem nada a enviar, nenhuma troca de dono está pendente: quem a fez à mão tira a marca
	pending := d.prev != nil && slices.ContainsFunc(d.prev.Entries, func(e manifest.Entry) bool { return e.Chown })
	if !pending && !slices.ContainsFunc(d.entries, func(e manifest.Entry) bool { return e.Files && !marked(e.Path) }) &&
		!slices.ContainsFunc(slices.Collect(maps.Keys(d.cfg.KeepFiles)), func(p string) bool { return !marked(p) }) {
		return nil
	}
	if d.lockLost() {
		return errLockLost
	}
	return d.save(apply.Manifest(d.params()))
}

// buildResult monta o result do JSON e imprime cada falha em stderr, sem segredos.
func (a *app) buildResult(ares apply.Result) *jsonResult {
	res := newResult(ares)
	for i, f := range res.Failed {
		res.Failed[i].Path, res.Failed[i].Err = a.scrub(f.Path), a.scrub(f.Err)
		a.printFailure(res.Failed[i].Path, f.Op, nil, res.Failed[i].Err)
	}
	return res
}

func newResult(ares apply.Result) *jsonResult {
	res := &jsonResult{Uploaded: nz(ares.Uploaded), Deleted: nz(ares.Deleted), Chmodded: nz(ares.Chmodded), Failed: []jsonFailure{}, Hooks: []hooks.Result{}}
	for _, f := range ares.Failed {
		res.Failed = append(res.Failed, jsonFailure{f.Path, f.Op, f.Err})
	}
	return res
}

// stateGuard protege a pasta de estado quando ela mora dentro de tg.Path: fica fora da listagem
// (senão o --mirror apagaria manifestos e lock) e as pastas acima dela, que nunca estão vazias de verdade,
// saem de RemoveDir e Foreign do plano.
type stateGuard struct {
	rels []string // pastas de estado relativas a tg.Path; vazia = fora de path
	fold func(string) string
}

// newStateGuard decide a contenção. undecided: um lado é relativo, o outro absoluto e o destino não informa a home.
func newStateGuard(ctx context.Context, t transport.Transport, tg *config.Target, loc state.Location) (g stateGuard, undecided bool) {
	g.fold = func(s string) string { return s }
	if !loc.Remote && tg.Type != "local" { // o estado local de um alvo remoto não está no destino
		return g, false
	}
	root, dir := tg.Path, loc.Dir
	if tg.Type == "local" {
		root, dir = filepath.ToSlash(root), filepath.ToSlash(dir)
		if runtime.GOOS == "windows" {
			g.fold = strings.ToLower
		}
	}
	if transport.IsAbs(root) != transport.IsAbs(dir) {
		home, err := t.Home(ctx)
		if err != nil {
			return g, true
		}
		if transport.IsAbs(root) {
			dir = path.Join(home, dir)
		} else {
			root = path.Join(home, root)
		}
	}
	root, dir = g.fold(path.Clean(root)), g.fold(path.Clean(dir))
	if root == "." { // a raiz é o login (caso comum no FTP): contém tudo que não sobe com ".."
		if dir != "." && dir != ".." && !strings.HasPrefix(dir, "../") && !path.IsAbs(dir) {
			g.rels = []string{dir}
		}
	} else if rel, ok := strings.CutPrefix(dir, strings.TrimSuffix(root, "/")+"/"); ok {
		g.rels = []string{rel}
	} else if tg.Type == "local" { // path ou state_dir pode ser um link que leva para dentro do outro
		if rel, ok := paths.Under(tg.Path, loc.Dir); ok && rel != "." {
			g.rels = []string{g.fold(filepath.ToSlash(rel))}
		}
	}
	return g, false
}

// prune é o filtro da listagem do destino: exclude e a pasta do estado.
func (g stateGuard) prune(m *match.Matcher) func(string, bool) bool {
	return func(rel string, dir bool) bool {
		return m.Excluded(rel, dir) || g.state(g.fold(rel))
	}
}

var stateID = regexp.MustCompile(`^[0-9a-f]{12}$`) // o nome que state.TargetID dá

// state diz se rel é a pasta de estado deste alvo, ou a de outro que usa o mesmo state_dir.
func (g stateGuard) state(rel string) bool {
	return slices.ContainsFunc(g.rels, func(own string) bool {
		return rel == own || path.Dir(rel) == path.Dir(own) && stateID.MatchString(path.Base(rel))
	})
}

func (g stateGuard) filter(p *plan.Plan) {
	ancestor := func(s string) bool {
		return slices.ContainsFunc(g.rels, func(own string) bool { return strings.HasPrefix(own, g.fold(s)+"/") })
	}
	p.Delete = slices.DeleteFunc(p.Delete, ancestor) // um link do destino acima do estado
	p.RemoveDir = slices.DeleteFunc(p.RemoveDir, ancestor)
	p.Foreign = slices.DeleteFunc(p.Foreign, ancestor)
}

// filesShown são as linhas de files no plano: o destino e, no send_as, também a origem.
func (d *deploy) filesShown() map[string]string {
	out := make(map[string]string, len(d.fsrc))
	for dest := range d.fsrc {
		out[dest] = dest
		if d.cfg.Project != "" {
			out[dest] = d.tg.FilesRaw[dest] + " → " + dest
		}
	}
	return out
}

// filesSource confere que a origem de files para dest existe e é um arquivo comum.
func filesSource(cfg *config.Config, tg *config.Target, dest string) (os.FileInfo, error) {
	st, err := os.Stat(cfg.FromProject(tg.Files[dest]))
	if err != nil || !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: arquivo de %s para %q: não encontrado ou não é arquivo", config.ErrConfig, cfg.FilesKey(), dest)
	}
	return st, nil
}

// addFiles põe as entradas de tg.Files (e as pastas de destino que a origem não tem) em sc e devolve
// destino -> origem absoluta e as pastas acrescentadas. Nenhum erro carrega o caminho da origem nem o conteúdo (segredos).
func addFiles(cfg *config.Config, tg *config.Target, r *perm.Resolver, sc *scan.Result) (files map[string]string, dirs []string, err error) {
	if len(tg.Files) == 0 {
		return nil, nil, nil
	}
	out := make(map[string]string, len(tg.Files))
	have := make(map[string]bool, len(sc.Entries))
	for _, e := range sc.Entries {
		have[e.Path] = true
	}
	for _, dest := range slices.Sorted(maps.Keys(tg.Files)) {
		src := cfg.FromProject(tg.Files[dest])
		st, err := filesSource(cfg, tg, dest)
		if err != nil {
			return nil, nil, err
		}
		h, err := scan.HashFile(src)
		if err != nil {
			return nil, nil, fmt.Errorf("arquivo de %s para %q: não foi possível ler", cfg.FilesKey(), dest)
		}
		out[dest] = src
		sc.Entries = append(sc.Entries, manifest.Entry{Path: dest, Kind: manifest.File, Size: st.Size(), Hash: h,
			Mode: manifest.ModeString(r.FilesMode(dest)), Files: true})
		dirs = append(dirs, addDirs(path.Dir(dest), r, have, &sc.Entries)...)
	}
	return out, dirs, nil
}

// addDirs acrescenta a entries dir e as pastas acima dela que ainda não estão em have, e as devolve.
func addDirs(dir string, r *perm.Resolver, have map[string]bool, entries *[]manifest.Entry) (dirs []string) {
	for d := dir; d != "."; d = path.Dir(d) {
		if !have[d] {
			have[d] = true
			dirs = append(dirs, d)
			*entries = append(*entries, manifest.Entry{Path: d, Kind: manifest.Dir, Mode: manifest.ModeString(r.Mode(d, true))})
		}
	}
	return dirs
}

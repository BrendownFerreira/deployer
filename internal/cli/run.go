package cli

import (
	"bufio"
	"bytes"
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
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/BrendownFerreira/deployer/internal/apply"
	"github.com/BrendownFerreira/deployer/internal/buildinfo"
	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/gitsrc"
	"github.com/BrendownFerreira/deployer/internal/hooks"
	"github.com/BrendownFerreira/deployer/internal/manifest"
	"github.com/BrendownFerreira/deployer/internal/match"
	"github.com/BrendownFerreira/deployer/internal/paths"
	"github.com/BrendownFerreira/deployer/internal/perm"
	"github.com/BrendownFerreira/deployer/internal/plan"
	"github.com/BrendownFerreira/deployer/internal/release"
	"github.com/BrendownFerreira/deployer/internal/scan"
	"github.com/BrendownFerreira/deployer/internal/state"
	"github.com/BrendownFerreira/deployer/internal/transport"
	"github.com/BrendownFerreira/deployer/internal/trust"
	"github.com/BrendownFerreira/deployer/internal/update"
)

const (
	staleLock = 30 * time.Minute // o mesmo limite de state.Acquire (design §7.6)
	hashAlgo  = "xxh3-128"       // vai em manifest.Hash (design §6.2)
)

// errFailed marca "houve falhas no push" (código 1): o detalhe já foi impresso e está em result.failed.
var errFailed = errors.New("falhas durante o envio")

// opts guarda os valores das flags de todos os comandos; bindFlags (cli.go) diz quais flags cada comando tem.
type opts struct {
	global
	cmd, target                                              string
	yes, mirror, acceptNewHost, dryRun, forceUnlock, noHooks bool
	force, check                                             bool   // init --force, version --check
	tname                                                    string // explain --target
	skipTests, anyBranch, sendEnv, undo                      bool
	dir                                                      string // skill install --dir
	project                                                  bool   // skill install --project
}

func newReport(cmd, target string) *report {
	return &report{Format: 1, Command: cmd, Target: target, Warnings: []string{}}
}

// finish traduz err em código de saída e imprime o erro e, com --json, o objeto único.
func (a *app) finish(rep *report, g global, err error) int {
	code := 0
	var locked state.ErrLocked
	msg := ""
	switch {
	case err == nil:
	case errors.Is(err, errFailed):
		code = 1
	case errors.Is(err, config.ErrConfig):
		code, msg = 2, err.Error()
	case errors.As(err, &locked):
		code, msg = 3, lockedMsg(locked.Info)
	default:
		code, msg = 1, err.Error()
	}
	if msg != "" {
		msg = a.scrub(msg)
		rep.Error = msg
		fmt.Fprintln(a.err, "erro: "+esc(msg))
	}
	if g.json {
		a.writeJSON(rep)
	}
	return code
}

func lockedMsg(li state.LockInfo) string {
	return fmt.Sprintf("alvo em uso por %s (pid %d) desde %s", li.Host, li.PID, li.Time.Local().Format(time.DateTime))
}

func (a *app) cmdRun(ctx context.Context, cmd string, args []string) int {
	o := opts{cmd: cmd}
	f := a.newFlagSet(cmd)
	bindFlags(cmd, f, &o)
	pos, code, ok := a.parseCmd(f, args, 1)
	if !ok {
		return code
	}
	o.target = pos[0]
	if o.dryRun {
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
	err := a.exec(ctx, o, rep)
	var info *update.Info
	if err == nil { // comando que falhou não espera pela consulta
		info = waitUpdate(upd)
	}
	rep.Update = info
	code = a.finish(rep, o.global, err)
	if info != nil && !o.json {
		fmt.Fprintln(a.err, notice(info))
	}
	return code
}

// warn registra um aviso (sem duplicar, sem segredos) e, em modo texto, o imprime em stderr.
func (a *app) warn(rep *report, jsonMode bool, msgs ...string) {
	for _, m := range msgs {
		m = a.scrub(m)
		if slices.Contains(rep.Warnings, m) {
			continue
		}
		rep.Warnings = append(rep.Warnings, m)
		if !jsonMode {
			fmt.Fprintln(a.err, "aviso: "+esc(m))
		}
	}
}

func yes(line string) bool {
	return slices.Contains([]string{"s", "sim", "y", "yes"}, strings.ToLower(strings.TrimSpace(line)))
}

// line lê uma linha de stdin; o leitor é único porque um bufio novo por pergunta perderia o que já leu.
func (a *app) line() string {
	if a.rd == nil {
		a.rd = bufio.NewReader(a.in)
	}
	s, _ := a.rd.ReadString('\n')
	return s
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
func (a *app) gate(o opts, cfg *config.Config) error {
	data, sum, dir, err := assessConfig(o.config, cfg)
	if err != nil || !sum.Sensitive {
		return err
	}
	hash := trust.Hash(data)
	if trust.Trusted(dir, o.config, hash) {
		return nil
	}
	if a.env.IsTTY() && !o.json {
		printTrust(a.out, o.config, sum)
		fmt.Fprint(a.out, "Confiar neste deployer.json? [s/N] ")
		if !yes(a.line()) {
			return fmt.Errorf("%w: cancelado: deployer.json não confiado", config.ErrConfig)
		}
		if err := trust.Record(dir, o.config, hash); err != nil {
			return fmt.Errorf("%w: não consegui gravar a confiança: %v", config.ErrConfig, err)
		}
		return nil
	}
	return fmt.Errorf("%w: deployer.json não confiável: revise-o e rode deployer trust -c \"%s\"", config.ErrConfig, esc(o.config))
}

func (a *app) addSecrets(tg *config.Target) {
	for _, e := range []string{tg.PasswordEnv, tg.PassphraseEnv} {
		if e != "" {
			a.secrets = append(a.secrets, a.env.Getenv(e))
		}
	}
	for _, sec := range tg.HookSecrets {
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

func (a *app) exec(ctx context.Context, o opts, rep *report) error {
	cfg, err := config.Load(o.config)
	if err != nil {
		return err
	}
	if err := a.gate(o, cfg); err != nil {
		return err
	}
	tg, err := cfg.Target(o.target)
	if err != nil {
		return err
	}
	a.addSecrets(tg)
	warn := func(msgs ...string) { a.warn(rep, o.json, msgs...) }
	rl := tg.Releases
	if rl != nil && o.noHooks {
		return fmt.Errorf("%w: --no-hooks não vale com releases: a release sairia sem os passos dela", config.ErrConfig)
	}
	if o.sendEnv && (rl == nil || rl.Env.Template == "") {
		return fmt.Errorf("%w: --send-env exige releases.env no alvo", config.ErrConfig)
	}
	if o.sendEnv && o.cmd == "push" && (o.json || !a.env.IsTTY()) {
		return errors.New("--send-env precisa de um terminal para a confirmação")
	}
	// antes dos testes e do build: árvore suja ou ramo errado param já
	var head gitsrc.Head
	if tg.Git != nil {
		if head, err = gitsrc.Inspect(cfg.Dir, tg.Git.Branch, o.anyBranch); err != nil {
			return err
		}
		rep.Release = &jsonRelease{Revision: head.Short, Branch: head.Branch}
		if !o.json {
			fmt.Fprintf(a.out, "Commit %s do ramo %s\n", head.Short, esc(head.Branch))
		}
		if !head.OnRemote {
			warn("o commit não está em nenhum ramo remoto; o que sobe não está no servidor git")
		}
	}
	m, r, err := compileRules(cfg, tg, o.config)
	if err != nil {
		return err
	}

	useHooks := o.cmd == "push" && !o.noHooks
	hk := tg.Hooks // o que o plano mostra e o push executa
	if o.noHooks {
		hk = config.Hooks{}
	}
	var hres []hooks.Result
	defer func() {
		if len(hres) > 0 {
			if rep.Result == nil {
				rep.Result = newResult(apply.Result{})
			}
			rep.Result.Hooks = hres
		}
	}()
	for dest := range tg.Files { // antes de qualquer hook: origem ausente não pode deixar o build rodar
		if _, err := filesSource(cfg, tg, dest); err != nil {
			return err
		}
	}
	runHooks := func(ex hooks.Exec, where, phase string, shown, run []string) error {
		if len(run) == 0 {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		var out io.Writer = io.Discard
		var lw *lineWriter
		if !o.json {
			lw = &lineWriter{a: a}
			out = lw
		}
		res, err := hooks.RunPhase(ctx, ex, where, phase, shown, run, out, o.json)
		if lw != nil {
			lw.flush()
		}
		for i := range res {
			if len(res[i].Output) >= 64<<10 { // saída cortada: o começo pode ter um pedaço de segredo; descarta até o 1º \n
				_, rest, _ := strings.Cut(res[i].Output, "\n")
				res[i].Output = rest
			}
			res[i].Output = a.scrub(res[i].Output)
		}
		hres = append(hres, res...)
		return err
	}
	if o.cmd == "plan" && len(hk.Local.Before) > 0 {
		warn("o plano não reflete o build: hooks.local.before só roda no push")
	}
	if useHooks {
		if !o.skipTests {
			if err := runHooks(hooks.Local(cfg.Dir), "local", "test", hk.Local.Test, tg.Run.Local.Test); err != nil {
				return err
			}
		}
		if err := runHooks(hooks.Local(cfg.Dir), "local", "before", hk.Local.Before, tg.Run.Local.Before); err != nil {
			return err
		}
	}
	if tg.Git != nil {
		tmp, err := os.MkdirTemp("", "deployer-src-*")
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmp)
		include := tg.Git.Include
		if o.cmd == "plan" { // o plan não roda o build: artefato ausente não é erro
			include = nil
			for _, inc := range tg.Git.Include {
				if _, err := os.Stat(filepath.Join(cfg.Dir, inc)); err == nil {
					include = append(include, inc)
				} else {
					warn("o plano não inclui " + inc + " (ainda não gerado)")
				}
			}
		}
		// o commit conferido antes dos hooks, mesmo que o HEAD tenha andado durante os testes
		ws, err := gitsrc.Export(cfg.Dir, head.Commit, tmp, include)
		if err != nil {
			return err
		}
		warn(ws...)
		exported := *cfg
		exported.Source = tmp
		cfg = &exported
	}

	cacheFile := ""
	if dir, err := paths.CacheDir(); err == nil && tg.Git == nil { // sem pasta de cache o scan só roda sem cache
		sum := sha256.Sum256([]byte(cfg.Source))
		cacheFile = filepath.Join(dir, "hash-cache", hex.EncodeToString(sum[:])[:16]+".json")
	}
	sc, err := scan.Scan(ctx, cfg.Source, m, r, cacheFile)
	if err != nil {
		return err
	}
	warn(sc.Warnings...)
	fsrc, fdirs, err := addFiles(cfg, tg, r, &sc)
	if err != nil {
		return err
	}

	t, err := a.env.Connect(ctx, tg, o.acceptNewHost)
	if err != nil {
		return err
	}
	defer t.Close()
	transportWarnings := func() {
		if w, ok := t.(interface{ Warnings() []string }); ok {
			warn(w.Warnings()...)
		}
	}
	sync := tg // o alvo do espelho: com releases, <path>/source
	if rl != nil {
		c := *tg
		c.Path = transport.Join(tg.Path, release.SourceDir)
		sync, o.mirror = &c, true
	}
	loc, err := state.Locate(ctx, sync, t)
	if err != nil {
		return err
	}
	if loc.Warning != "" {
		warn(loc.Warning)
	}
	guard, undecided := newStateGuard(ctx, t, sync, loc)
	if undecided {
		const msg = "não dá para saber se a pasta de estado fica dentro de path (um é relativo e o destino não informa a home); use caminhos absolutos em path e state_dir"
		if o.cmd == "push" && o.mirror {
			return fmt.Errorf("%w: --mirror recusado: %s", config.ErrConfig, msg)
		}
		warn(msg)
	}
	if !t.Caps().MTime {
		warn("a detecção de divergência neste alvo é só por tamanho (sem data de modificação)")
	}

	if o.cmd == "plan" {
		li, err := state.Peek(ctx, loc)
		if err != nil {
			return err
		}
		if li != nil {
			if a.env.Now().Sub(li.Time) > staleLock {
				warn(fmt.Sprintf("lock abandonado (%s); use push --force-unlock", lockedMsg(*li)))
			} else {
				warn(lockedMsg(*li))
			}
		}
	} else {
		release, stale, err := state.Acquire(ctx, loc, o.forceUnlock)
		if err != nil {
			return err
		}
		defer release()
		if stale != nil {
			warn(fmt.Sprintf("assumindo lock anterior (%s)", lockedMsg(*stale)))
		}
	}

	prev, prevWarn, err := state.Latest(ctx, loc)
	if err != nil {
		return err
	}
	if prevWarn != "" {
		warn(prevWarn)
	}
	infos, err := t.List(ctx, sync.Path, guard.prune(m))
	if err != nil {
		return err
	}
	remote := make(map[string]transport.Info, len(infos))
	var orphans []string // temporários de envios interrompidos: fora do plano, apagados em todo push
	for _, i := range infos {
		if !i.Dir && transport.IsTemp(i.Path) {
			orphans = append(orphans, i.Path)
			continue
		}
		remote[i.Path] = i
	}
	for dest := range fsrc { // a listagem não os traz (estão no exclude): sem isto todo push os reenvia
		switch i, err := t.Stat(ctx, transport.Join(sync.Path, dest)); {
		case err == nil:
			i.Path = dest
			remote[dest] = i
		case !errors.Is(err, fs.ErrNotExist):
			return fmt.Errorf("stat de %s: %w", dest, err)
		}
	}
	for _, d := range fdirs { // pasta que a origem não tem (em geral excluída): existente vale como está, sem mkdir nem chmod
		switch i, err := t.Stat(ctx, transport.Join(sync.Path, d)); {
		case err == nil && i.Dir:
			i.Path = d
			remote[d] = i
			for k := range sc.Entries {
				if sc.Entries[k].Path == d {
					sc.Entries[k].Mode = ""
				}
			}
		case err != nil && !errors.Is(err, fs.ErrNotExist):
			return fmt.Errorf("stat de %s: %w", d, err)
		}
	}
	if len(orphans) > 0 {
		warn(fmt.Sprintf("temporários órfãos no destino: %d", len(orphans)))
	}
	removeOrphans := func() { // só com o lock; falha vira aviso
		for _, o := range orphans {
			if err := t.Remove(ctx, transport.Join(sync.Path, o)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				warn(fmt.Sprintf("temporário órfão não apagado: %s: %v", o, err))
			}
		}
	}

	p := plan.Build(plan.Input{Local: sc.Entries, Prev: prev, Remote: remote, Caps: t.Caps(), Mirror: o.mirror})
	guard.filter(&p)
	rep.Plan = toJSONPlan(p, fsrc)
	rep.Plan.Hooks = newJSONHooks(hk)
	if !o.json {
		a.printPlan(o.target, p, slices.Sorted(maps.Keys(fsrc)), hk, o.verbose)
	}
	var srv *release.Server
	var envNext []byte
	if rl != nil {
		rn, ok := t.(transport.Runner)
		if !ok {
			return fmt.Errorf("%w: releases exige um alvo que execute comandos (sftp)", config.ErrConfig)
		}
		srv = &release.Server{Run: rn, Base: tg.Path, Opt: *rl, Out: a.err}
		if envNext, err = a.envStep(ctx, o, cfg, srv); err != nil {
			return err
		}
	}
	if o.cmd == "plan" || (rl == nil && p.Empty() && !(useHooks && needsRun(hk))) {
		if o.cmd == "push" {
			removeOrphans()
			rep.Result = newResult(apply.Result{})
		}
		transportWarnings()
		return nil
	}

	var rex hooks.Exec
	if useHooks && len(hk.Remote.Before)+len(hk.Remote.After)+len(hk.Remote.Activated)+len(hk.Remote.Rollback) > 0 {
		rn, ok := t.(transport.Runner)
		if !ok {
			return fmt.Errorf("%w: hooks.remote exige um alvo que execute comandos (sftp)", config.ErrConfig)
		}
		rex = hooks.Remote(rn, tg.Path)
	}

	if !o.yes {
		if o.json { // com --json o plano não é mostrado, então não há o que confirmar
			return errors.New("push --json precisa de --yes")
		}
		if !a.env.IsTTY() {
			return errors.New("push precisa de --yes quando não há terminal")
		}
		fmt.Fprint(a.out, "Aplicar? [s/N] ")
		if !yes(a.line()) {
			return errors.New("cancelado")
		}
	}

	if envNext != nil {
		id := release.ID(a.env.Now())
		file := rl.Env.File
		if err := srv.BackupShared(ctx, file, id); err != nil {
			return fmt.Errorf("falha ao guardar o %s anterior: %w", file, err)
		}
		if err := t.Write(ctx, transport.Join(tg.Path, "shared", file), bytes.NewReader(envNext), 0o600); err != nil {
			return fmt.Errorf("falha ao gravar shared/%s: %w", file, err)
		}
		fmt.Fprintf(a.out, "shared/%s gravado; cópia do anterior em shared/%s.bak-%s\n", file, file, id)
	}
	removeOrphans()
	res := newResult(apply.Result{})
	rep.Result = res
	var saveErr error
	sctx := context.WithoutCancel(ctx)
	writeLog := func(hooksOK bool) {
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
		}{a.env.Now().UTC().Format(time.RFC3339), host, o.target, len(res.Uploaded), len(res.Deleted), len(res.Chmodded), len(res.Failed), len(hres), hooksOK, len(res.Failed) == 0 && hooksOK}
		if err := state.AppendLog(sctx, loc, line); err != nil {
			saveErr = errors.Join(saveErr, fmt.Errorf("deploys.log não gravado: %w", err))
		}
	}
	if useHooks {
		// o hook remoto roda com "cd <path> || exit 1": no 1º deploy o path ainda não existe (o envio o criaria)
		if rex != nil || srv != nil {
			if err := t.Mkdir(ctx, sync.Path); err != nil {
				writeLog(false)
				return errors.Join(fmt.Errorf("não consegui criar o path antes dos hooks remotos: %w", err), saveErr)
			}
		}
		if err := runHooks(rex, "remote", "before", hk.Remote.Before, tg.Run.Remote.Before); err != nil {
			writeLog(false)
			return errors.Join(err, saveErr)
		}
	}
	if !p.Empty() {
		progress := func(op, p string) {
			if o.verbose && !o.json {
				fmt.Fprintf(a.err, "%s %s\n", op, esc(p))
			}
		}
		ares, man := apply.Run(ctx, apply.Params{T: t, Root: sync.Path, Src: cfg.Source, Plan: p, Local: sc.Entries,
			Prev: prev, Remote: remote, Files: fsrc, Concurrency: tg.Concurrency, Progress: progress})
		warn(ares.Warnings...)
		transportWarnings()

		res = a.buildResult(ares)
		rep.Result = res
		if !o.json {
			fmt.Fprintf(a.out, "Concluído: %d enviados, %d apagados, %d chmod, %d falhas\n", len(res.Uploaded), len(res.Deleted), len(res.Chmodded), len(res.Failed))
		}

		// O manifesto parcial e o log valem mesmo com Ctrl-C ou falhas: é o que permite retomar.
		host, _ := os.Hostname()
		man.Hash, man.Origin = hashAlgo, host
		if err := state.Save(sctx, loc, man, tg.Keep); err != nil {
			saveErr = fmt.Errorf("manifesto não gravado: %w", err)
		}
	} else {
		transportWarnings() // plano vazio com hooks: os avisos do transporte também valem
	}

	// Falha de envio ou de gravação do manifesto: os hooks after não rodam.
	var hookErr error
	if useHooks && len(res.Failed) == 0 && saveErr == nil {
		if srv != nil {
			hookErr = a.deploy(ctx, o, rep, srv, tg, head.Short, runHooks)
		} else {
			hookErr = runHooks(rex, "remote", "after", hk.Remote.After, tg.Run.Remote.After)
		}
		if hookErr == nil {
			hookErr = runHooks(hooks.Local(cfg.Dir), "local", "after", hk.Local.After, tg.Run.Local.After)
		}
	}
	if !p.Empty() || len(hres) > 0 || srv != nil {
		writeLog(hookErr == nil)
	}
	if saveErr != nil {
		return saveErr
	}
	if len(res.Failed) > 0 {
		return errFailed
	}
	return hookErr
}

// buildResult monta o result do JSON e imprime cada falha em stderr, sem segredos.
func (a *app) buildResult(ares apply.Result) *jsonResult {
	res := newResult(ares)
	for i, f := range res.Failed {
		res.Failed[i].Path, res.Failed[i].Err = a.scrub(f.Path), a.scrub(f.Err)
		fmt.Fprintf(a.err, "falha (%s) %s: %s\n", esc(f.Op), esc(res.Failed[i].Path), esc(res.Failed[i].Err))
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
	rel  string // pasta do estado relativa a tg.Path; "" = fora de path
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
	isAbs := func(p string) bool { return path.IsAbs(p) || filepath.IsAbs(filepath.FromSlash(p)) }
	if isAbs(root) != isAbs(dir) {
		home, err := t.Home(ctx)
		if err != nil {
			return g, true
		}
		if isAbs(root) {
			dir = path.Join(home, dir)
		} else {
			root = path.Join(home, root)
		}
	}
	root, dir = g.fold(path.Clean(root)), g.fold(path.Clean(dir))
	if root == "." { // a raiz é o login (caso comum no FTP): contém tudo que não sobe com ".."
		if dir != "." && dir != ".." && !strings.HasPrefix(dir, "../") && !path.IsAbs(dir) {
			g.rel = dir
		}
	} else if rel, ok := strings.CutPrefix(dir, strings.TrimSuffix(root, "/")+"/"); ok {
		g.rel = rel
	}
	return g, false
}

// prune é o filtro da listagem do destino: exclude e a pasta do estado.
func (g stateGuard) prune(m *match.Matcher) func(string, bool) bool {
	return func(rel string, dir bool) bool {
		return m.Excluded(rel, dir) || (g.rel != "" && g.fold(rel) == g.rel)
	}
}

func (g stateGuard) filter(p *plan.Plan) {
	if g.rel == "" {
		return
	}
	notAncestor := func(s string) bool { return !strings.HasPrefix(g.rel, g.fold(s)+"/") }
	p.RemoveDir = slices.DeleteFunc(p.RemoveDir, func(s string) bool { return !notAncestor(s) })
	p.Foreign = slices.DeleteFunc(p.Foreign, func(s string) bool { return !notAncestor(s) })
}

// filesSource confere que a origem de files para dest existe e é um arquivo comum.
func filesSource(cfg *config.Config, tg *config.Target, dest string) (os.FileInfo, error) {
	st, err := os.Stat(cfg.Resolve(tg.Files[dest]))
	if err != nil || !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: arquivo de files para %q: não encontrado ou não é arquivo", config.ErrConfig, dest)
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
		src := cfg.Resolve(tg.Files[dest])
		st, err := filesSource(cfg, tg, dest)
		if err != nil {
			return nil, nil, err
		}
		h, err := scan.HashFile(src)
		if err != nil {
			return nil, nil, fmt.Errorf("arquivo de files para %q: não foi possível ler", dest)
		}
		out[dest] = src
		sc.Entries = append(sc.Entries, manifest.Entry{Path: dest, Kind: manifest.File, Size: st.Size(), Hash: h,
			Mode: manifest.ModeString(r.FilesMode(dest)), Files: true})
		for d := path.Dir(dest); d != "."; d = path.Dir(d) {
			if !have[d] {
				have[d] = true
				dirs = append(dirs, d)
				sc.Entries = append(sc.Entries, manifest.Entry{Path: d, Kind: manifest.Dir, Mode: manifest.ModeString(r.Mode(d, true))})
			}
		}
	}
	return out, dirs, nil
}

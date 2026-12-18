package cli

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Br3n0k/deployer/internal/apply"
	"github.com/Br3n0k/deployer/internal/config"
	"github.com/Br3n0k/deployer/internal/connect"
	"github.com/Br3n0k/deployer/internal/match"
	"github.com/Br3n0k/deployer/internal/paths"
	"github.com/Br3n0k/deployer/internal/perm"
	"github.com/Br3n0k/deployer/internal/plan"
	"github.com/Br3n0k/deployer/internal/scan"
	"github.com/Br3n0k/deployer/internal/state"
	"github.com/Br3n0k/deployer/internal/transport"
)

const (
	staleLock = 30 * time.Minute // o mesmo limite de state.Acquire (design §7.6)
	hashAlgo  = "xxh3-128"       // vai em manifest.Hash (design §6.2)
)

// errFailed marca "houve falhas no push" (código 1): o detalhe já foi impresso e está em result.failed.
var errFailed = errors.New("falhas durante o envio")

type opts struct {
	global
	cmd, target                                     string
	yes, mirror, acceptNewHost, dryRun, forceUnlock bool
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
		fmt.Fprintln(a.err, "erro: "+msg)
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
	o.bind(f)
	if cmd == "push" {
		f.BoolVar(&o.yes, "yes", false, "não pergunta antes de aplicar")
		f.BoolVar(&o.mirror, "mirror", false, "apaga também o que não é do deployer")
		f.BoolVar(&o.acceptNewHost, "accept-new-host", false, "grava a chave de um host SFTP desconhecido")
		f.BoolVar(&o.dryRun, "dry-run", false, "só mostra o plano")
		f.BoolVar(&o.forceUnlock, "force-unlock", false, "assume um lock existente")
	}
	pos, code, ok := a.parseCmd(f, args, 1)
	if !ok {
		return code
	}
	o.target = pos[0]
	if o.dryRun {
		o.cmd = "plan"
	}
	rep := newReport(o.cmd, o.target)
	return a.finish(rep, o.global, a.exec(ctx, o, rep))
}

func (a *app) exec(ctx context.Context, o opts, rep *report) error {
	cfg, err := config.Load(o.config)
	if err != nil {
		return err
	}
	tg, err := cfg.Target(o.target)
	if err != nil {
		return err
	}
	for _, e := range []string{tg.PasswordEnv, tg.PassphraseEnv} {
		if e != "" {
			a.secrets = append(a.secrets, a.env.Getenv(e))
		}
	}
	warn := func(msgs ...string) {
		for _, m := range msgs {
			m = a.scrub(m)
			if slices.Contains(rep.Warnings, m) {
				continue
			}
			rep.Warnings = append(rep.Warnings, m)
			if !o.json {
				fmt.Fprintln(a.err, "aviso: "+m)
			}
		}
	}
	bad := func(err error) error { return fmt.Errorf("%w: %v", config.ErrConfig, err) }
	m, err := match.New(cfg.Excludes(tg))
	if err != nil {
		return bad(err)
	}
	r, err := perm.New(cfg.Permissions, tg.Permissions)
	if err != nil {
		return bad(err)
	}

	cacheFile := ""
	if dir, err := paths.CacheDir(); err == nil { // sem pasta de cache o scan só roda sem cache
		sum := sha256.Sum256([]byte(cfg.Source))
		cacheFile = filepath.Join(dir, "hash-cache", hex.EncodeToString(sum[:])[:16]+".json")
	}
	sc, err := scan.Scan(ctx, cfg.Source, m, r, cacheFile)
	if err != nil {
		return err
	}
	warn(sc.Warnings...)

	t, err := connect.Open(ctx, tg, o.acceptNewHost)
	if err != nil {
		return err
	}
	defer t.Close()
	transportWarnings := func() {
		if w, ok := t.(interface{ Warnings() []string }); ok {
			warn(w.Warnings()...)
		}
	}
	loc, err := state.Locate(ctx, tg, t)
	if err != nil {
		return err
	}
	if loc.Warning != "" {
		warn(loc.Warning)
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

	prev, err := state.Latest(ctx, loc)
	if err != nil {
		return err
	}
	infos, err := t.List(ctx, tg.Path, pruner(m, tg, loc))
	if err != nil {
		return err
	}
	remote := make(map[string]transport.Info, len(infos))
	for _, i := range infos {
		remote[i.Path] = i
	}

	p := plan.Build(plan.Input{Local: sc.Entries, Prev: prev, Remote: remote, Caps: t.Caps(), Mirror: o.mirror})
	rep.Plan = toJSONPlan(p)
	if !o.json {
		a.printPlan(o.target, p, o.verbose)
	}
	if o.cmd == "plan" || p.Empty() {
		transportWarnings()
		return nil
	}

	if !o.yes {
		if !a.env.IsTTY() {
			return errors.New("push precisa de --yes quando não há terminal")
		}
		w := a.out
		if o.json {
			w = a.err // stdout é só o objeto JSON
		}
		fmt.Fprint(w, "Aplicar? [s/N] ")
		line, _ := bufio.NewReader(a.in).ReadString('\n')
		if !slices.Contains([]string{"s", "sim", "y", "yes"}, strings.ToLower(strings.TrimSpace(line))) {
			return errors.New("cancelado")
		}
	}

	progress := func(op, p string) {
		if o.verbose && !o.json {
			fmt.Fprintf(a.err, "%s %s\n", op, p)
		}
	}
	ares, man := apply.Run(ctx, apply.Params{T: t, Root: tg.Path, Src: cfg.Source, Plan: p, Local: sc.Entries,
		Prev: prev, Remote: remote, Concurrency: tg.Concurrency, Progress: progress})
	warn(ares.Warnings...)
	transportWarnings()

	res := &jsonResult{Uploaded: nz(ares.Uploaded), Deleted: nz(ares.Deleted), Chmodded: nz(ares.Chmodded), Failed: []jsonFailure{}}
	for _, f := range ares.Failed {
		res.Failed = append(res.Failed, jsonFailure{f.Path, f.Op, a.scrub(f.Err)})
		fmt.Fprintf(a.err, "falha (%s) %s: %s\n", f.Op, f.Path, a.scrub(f.Err))
	}
	rep.Result = res
	if !o.json {
		fmt.Fprintf(a.out, "Concluído: %d enviados, %d apagados, %d chmod, %d falhas\n", len(res.Uploaded), len(res.Deleted), len(res.Chmodded), len(res.Failed))
	}

	// O manifesto parcial e o log valem mesmo com Ctrl-C ou falhas: é o que permite retomar.
	sctx := context.WithoutCancel(ctx)
	host, _ := os.Hostname()
	man.Hash, man.Origin = hashAlgo, host
	var saveErr error
	if err := state.Save(sctx, loc, man, tg.Keep); err != nil {
		saveErr = fmt.Errorf("manifesto não gravado: %w", err)
	}
	line := struct {
		Time     string `json:"time"`
		Origin   string `json:"origin"`
		Target   string `json:"target"`
		Uploaded int    `json:"uploaded"`
		Deleted  int    `json:"deleted"`
		Chmodded int    `json:"chmodded"`
		Failed   int    `json:"failed"`
		OK       bool   `json:"ok"`
	}{a.env.Now().UTC().Format(time.RFC3339), host, o.target, len(res.Uploaded), len(res.Deleted), len(res.Chmodded), len(res.Failed), len(res.Failed) == 0}
	if err := state.AppendLog(sctx, loc, line); err != nil {
		saveErr = errors.Join(saveErr, fmt.Errorf("deploys.log não gravado: %w", err))
	}
	if saveErr != nil {
		return saveErr
	}
	if len(res.Failed) > 0 {
		return errFailed
	}
	return nil
}

// pruner devolve o filtro da listagem do destino: exclude, restos de envio (*.deployer-tmp) e,
// quando o estado mora dentro de tg.Path, a pasta do estado e as pastas acima dela
// (sem isso o --mirror apagaria os manifestos e o lock).
func pruner(m *match.Matcher, tg *config.Target, loc state.Location) func(string, bool) bool {
	fold := func(s string) string { return s }
	root, dir := tg.Path, loc.Dir
	if tg.Type == "local" {
		root, dir = filepath.ToSlash(root), filepath.ToSlash(dir)
		if runtime.GOOS == "windows" {
			fold = strings.ToLower
		}
	}
	stateRel := ""
	if loc.Remote || tg.Type == "local" { // o estado local de um alvo remoto não está no destino
		if rel, ok := strings.CutPrefix(fold(path.Clean(dir)), strings.TrimSuffix(fold(path.Clean(root)), "/")+"/"); ok {
			stateRel = rel
		}
	}
	return func(rel string, dir bool) bool {
		if strings.HasSuffix(rel, ".deployer-tmp") || m.Excluded(rel, dir) {
			return true
		}
		f := fold(rel)
		return stateRel != "" && (f == stateRel || strings.HasPrefix(stateRel, f+"/"))
	}
}

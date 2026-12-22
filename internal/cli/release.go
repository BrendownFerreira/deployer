package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/envfile"
	"github.com/BrendownFerreira/deployer/internal/hooks"
	"github.com/BrendownFerreira/deployer/internal/release"
	"github.com/BrendownFerreira/deployer/internal/state"
	"github.com/BrendownFerreira/deployer/internal/transport"
)

// runner é o runHooks do exec (registra a saída no relatório e filtra segredos).
type runner func(ex hooks.Exec, where, phase string, shown, run []string) error

// envStep confere shared/.env contra o molde. Com --send-env devolve o conteúdo novo, já confirmado
// (no push), ou nil quando não há o que mudar. Só nomes de chaves aparecem.
func (a *app) envStep(ctx context.Context, o opts, cfg *config.Config, srv *release.Server) ([]byte, error) {
	spec := srv.Opt.Env
	if spec.Template == "" {
		return nil, nil
	}
	template, err := os.ReadFile(filepath.Join(cfg.Source, filepath.FromSlash(spec.Template)))
	if err != nil {
		return nil, fmt.Errorf("%w: não encontrei o molde %s na origem", config.ErrConfig, spec.Template)
	}
	server, ok, err := srv.ReadShared(ctx, spec.File)
	if err != nil {
		return nil, fmt.Errorf("não consegui ler shared/%s: %w", spec.File, err)
	}
	if !ok {
		return nil, fmt.Errorf("falta shared/%s no servidor; rode deployer setup %s", spec.File, o.target)
	}
	list := func(label string, names []string) {
		if len(names) > 0 && !o.json {
			fmt.Fprintf(a.out, "%s: %s\n", label, esc(strings.Join(names, " ")))
		}
	}
	missing, extra, dup := envfile.Check(template, server)
	if !o.sendEnv {
		if len(missing)+len(extra)+len(dup) == 0 {
			return nil, nil
		}
		list("faltam no servidor", missing)
		list("sobram no servidor", extra)
		list("repetidas no servidor", dup)
		return nil, fmt.Errorf("o shared/%s não bate com o %s (faltam %d, sobram %d, repetidas %d); acerte no servidor ou rode com --send-env",
			spec.File, spec.Template, len(missing), len(extra), len(dup))
	}
	local, err := os.ReadFile(cfg.Resolve(spec.Local))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("não consegui ler o %s local", spec.Local)
	}
	next, p := envfile.Merge(template, server, local, spec.Keep)
	if p.Empty() && len(dup) == 0 {
		if !o.json {
			fmt.Fprintf(a.out, "shared/%s: sem mudança\n", spec.File)
		}
		return nil, nil
	}
	list("acrescentadas", p.Added)
	list("trocadas", p.Changed)
	list("removidas", p.Removed)
	list("repetidas (ficam uma vez)", dup)
	if o.cmd == "plan" {
		return nil, nil
	}
	fmt.Fprintf(a.out, "Gravar o shared/%s montado? [s/N] ", spec.File) // --yes não vale aqui
	if !yes(a.line()) {
		return nil, fmt.Errorf("nada foi gravado no shared/%s; o deploy parou", spec.File)
	}
	return next, nil
}

// deploy monta a release a partir do espelho já enviado, ativa, confere e, se a fumaça falhar, volta.
func (a *app) deploy(ctx context.Context, o opts, rep *report, srv *release.Server, tg *config.Target, rev string, run runner) error {
	sctx := context.WithoutCancel(ctx) // limpeza e troca de link não param no meio por Ctrl-C
	rn := srv.Run
	now := a.env.Now()
	id := release.ID(now)
	if rev == "" {
		rev = "-"
	}
	if rep.Release == nil {
		rep.Release = &jsonRelease{}
	}
	rep.Release.ID = id
	fail := func(err error) error {
		if ferr := srv.Fail(sctx, id); ferr != nil {
			a.warn(rep, o.json, "não consegui marcar a release como falha: "+ferr.Error())
		}
		return fmt.Errorf("release %s falhou; current inalterado: %w", id, err)
	}
	if err := srv.Prepare(ctx); err != nil {
		return err
	}
	// antes do Create: fail() nunca pode renomear uma release que já existia
	if exists, err := srv.Exists(ctx, id); err != nil {
		return err
	} else if exists {
		return fmt.Errorf("a release %s já existe", id)
	}
	if err := srv.Create(ctx, id); err != nil {
		return fail(err)
	}
	if err := run(hooks.Remote(rn, srv.Dir(id)), "remote", "after", tg.Hooks.Remote.After, tg.Run.Remote.After); err != nil {
		return fail(err)
	}
	if err := srv.Activate(sctx, id); err != nil {
		// a conexão pode cair depois da troca: só é falha limpa se current não é a release nova
		if cur, cerr := srv.Current(sctx); cerr != nil || cur == id {
			return fmt.Errorf("a ativação da release %s deu erro e ela pode estar no ar (confira com deployer status %s): %w", id, o.target, err)
		}
		return fail(err)
	}
	// a linha do log é o que torna a release alvo de volta: vem logo depois da ativação
	if err := srv.LogDeploy(sctx, id, rev, now); err != nil {
		return fmt.Errorf("release %s ativada, mas o deploys.log não foi gravado: %w", id, err)
	}
	if !o.json {
		fmt.Fprintf(a.out, "Release %s ativa\n", id)
	}
	serverErr := run(hooks.Remote(rn, path.Join(tg.Path, "current")), "remote", "activated", tg.Hooks.Remote.Activated, tg.Run.Remote.Activated)
	if err := srv.Prune(sctx); err != nil {
		a.warn(rep, o.json, "poda das releases falhou: "+err.Error())
	}
	opt := srv.Opt
	if serverErr != nil && opt.Tries > 6 {
		opt.Tries = 6
	}
	out := a.err
	if o.json {
		out = io.Discard
	}
	smokeErr := release.Smoke(ctx, opt, id, out)
	switch {
	case serverErr != nil && smokeErr == nil:
		return fmt.Errorf("a release %s está no ar, mas o servidor relatou erro depois da ativação (confira com deployer status %s): %w", id, o.target, serverErr)
	case serverErr != nil:
		return fmt.Errorf("a release %s não respondeu na fumaça e não houve volta automática (confira com deployer status %s): %w; %v", id, o.target, serverErr, smokeErr)
	case smokeErr == nil:
		return nil
	case ctx.Err() != nil:
		return fmt.Errorf("cancelado durante a fumaça; a release %s está ativa: %w", id, ctx.Err())
	}
	a.warn(rep, o.json, smokeErr.Error()+"; voltando para a release anterior")
	prev, err := a.revert(sctx, o, srv, tg, false, run)
	if err != nil && prev == "" {
		return fmt.Errorf("%v; a volta automática também falhou e a release %s segue ativa: %w", smokeErr, id, err)
	}
	if err != nil {
		return fmt.Errorf("%v; %w", smokeErr, err)
	}
	return fmt.Errorf("%v; voltei para a release %s", smokeErr, prev)
}

// revert volta para a release anterior: prepara o alvo, desfaz (se pedido) e só então troca os links.
func (a *app) revert(ctx context.Context, o opts, srv *release.Server, tg *config.Target, undo bool, run runner) (string, error) {
	cur, prev, err := srv.Previous(ctx)
	if err != nil {
		return "", err
	}
	if err := run(hooks.Remote(srv.Run, srv.Dir(prev)), "remote", "rollback", tg.Hooks.Remote.Rollback, tg.Run.Remote.Rollback); err != nil {
		return "", fmt.Errorf("preparo da release %s falhou; nada foi trocado: %w", prev, err)
	}
	if undo {
		if err := run(hooks.Remote(srv.Run, srv.Dir(cur)), "remote", "undo", tg.Hooks.Remote.Undo, tg.Run.Remote.Undo); err != nil {
			return "", fmt.Errorf("hooks.remote.undo falhou na release %s; nada foi trocado: %w", cur, err)
		}
	}
	if err := srv.Revert(ctx, cur, prev, a.env.Now()); err != nil {
		if undo {
			err = fmt.Errorf("o undo já rodou e a release atual (%s) pode seguir ativa; ajuste à mão: %w", cur, err)
		}
		return "", err
	}
	if err := run(hooks.Remote(srv.Run, path.Join(tg.Path, "current")), "remote", "activated", tg.Hooks.Remote.Activated, tg.Run.Remote.Activated); err != nil {
		return prev, fmt.Errorf("volta feita para %s, mas um comando depois dela falhou: %w", prev, err)
	}
	return prev, nil
}

// cmdRelease trata rollback, status e setup.
func (a *app) cmdRelease(ctx context.Context, cmd string, args []string) int {
	o := opts{cmd: cmd}
	f := a.newFlagSet(cmd)
	bindFlags(cmd, f, &o)
	pos, code, ok := a.parseCmd(f, args, 1)
	if !ok {
		return code
	}
	o.target = pos[0]
	rep := newReport(cmd, o.target)
	a.skillHint(rep, o.json)
	return a.finish(rep, o.global, a.execRelease(ctx, o, rep))
}

func (a *app) execRelease(ctx context.Context, o opts, rep *report) error {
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
	if tg.Releases == nil {
		return fmt.Errorf("%w: alvo %q não tem releases", config.ErrConfig, o.target)
	}
	t, err := a.env.Connect(ctx, tg, false)
	if err != nil {
		return err
	}
	defer t.Close()
	rn, ok := t.(transport.Runner)
	if !ok {
		return fmt.Errorf("%w: releases exige um alvo que execute comandos (sftp)", config.ErrConfig)
	}
	srv := &release.Server{Run: rn, Base: tg.Path, Opt: *tg.Releases, Out: a.err}

	var out io.Writer = a.err
	if o.json {
		out = io.Discard
	}
	run := func(ex hooks.Exec, where, phase string, shown, cmds []string) error {
		lw := &lineWriter{a: a}
		var w io.Writer = lw
		if o.json {
			w = out
		}
		_, err := hooks.RunPhase(ctx, ex, where, phase, shown, cmds, w, false)
		lw.flush()
		return err
	}

	switch o.cmd {
	case "status":
		text, err := srv.Status(ctx)
		if err != nil {
			return err
		}
		fmt.Fprint(a.out, escLines(a.scrub(text)))
		return nil
	case "setup":
		return a.setup(ctx, cfg, tg, t, srv)
	}

	sync := *tg
	sync.Path = transport.Join(tg.Path, release.SourceDir)
	loc, err := state.Locate(ctx, &sync, t)
	if err != nil {
		return err
	}
	unlock, _, err := state.Acquire(ctx, loc, o.forceUnlock)
	if err != nil {
		return err
	}
	defer unlock()
	cur, prev, err := srv.Previous(ctx)
	if err != nil {
		return err
	}
	if !o.json {
		fmt.Fprintf(a.out, "Voltar de %s para %s", cur, prev)
		if o.undo {
			fmt.Fprint(a.out, ", rodando antes na atual:")
			for _, c := range tg.Hooks.Remote.Undo {
				fmt.Fprintf(a.out, "\n  > %s", esc(c))
			}
		}
		fmt.Fprintln(a.out)
	}
	if !o.yes {
		if o.json || !a.env.IsTTY() {
			return errors.New("rollback precisa de --yes quando não há terminal ou com --json")
		}
		fmt.Fprint(a.out, "Voltar? [s/N] ")
		if !yes(a.line()) {
			return errors.New("cancelado")
		}
	}
	got, err := a.revert(context.WithoutCancel(ctx), o, srv, tg, o.undo, run)
	if got != "" {
		rep.Release = &jsonRelease{ID: got}
		if !o.json {
			fmt.Fprintf(a.out, "Release %s ativa\n", got)
		}
	}
	return err
}

// escLines é esc por linha: o status tem várias.
func escLines(s string) string {
	lines := strings.Split(s, "\n")
	for i := range lines {
		lines[i] = esc(lines[i])
	}
	return strings.Join(lines, "\n")
}

// setup cria as pastas e, se faltar, o .env compartilhado a partir do molde local.
func (a *app) setup(ctx context.Context, cfg *config.Config, tg *config.Target, t transport.Transport, srv *release.Server) error {
	if err := t.Mkdir(ctx, tg.Path); err != nil {
		return err
	}
	if err := srv.Prepare(ctx); err != nil {
		return err
	}
	fmt.Fprintln(a.out, "pastas prontas")
	spec := srv.Opt.Env
	if spec.Template == "" {
		return nil
	}
	_, ok, err := srv.ReadShared(ctx, spec.File)
	if err != nil {
		return err
	}
	if ok {
		fmt.Fprintf(a.out, "shared/%s já existe; nada mudou nele\n", spec.File)
		return nil
	}
	template, err := os.ReadFile(filepath.Join(cfg.Source, filepath.FromSlash(spec.Template)))
	if err != nil {
		return fmt.Errorf("%w: não encontrei o molde %s", config.ErrConfig, spec.Template)
	}
	data, ok, err := envfile.Generate(template, spec.Generate)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w: o molde não tem todas as chaves de releases.env.generate", config.ErrConfig)
	}
	if err := t.Write(ctx, transport.Join(tg.Path, "shared", spec.File), strings.NewReader(string(data)), 0o600); err != nil {
		return err
	}
	fmt.Fprintf(a.out, "shared/%s criado; preencha os segredos\n", spec.File)
	return nil
}

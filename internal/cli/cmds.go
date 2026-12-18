package cli

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Br3n0k/deployer/internal/buildinfo"
	"github.com/Br3n0k/deployer/internal/config"
	"github.com/Br3n0k/deployer/internal/match"
	"github.com/Br3n0k/deployer/internal/perm"
)

//go:embed example.json
var exampleJSON []byte

func (a *app) cmdInit(args []string) int {
	var g global
	var force bool
	f := a.newFlagSet("init")
	g.bind(f)
	f.BoolVar(&force, "force", false, "sobrescreve um arquivo existente")
	if _, code, ok := a.parseCmd(f, args, 0); !ok {
		return code
	}
	flags := os.O_WRONLY | os.O_CREATE | os.O_EXCL
	if force {
		flags = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	}
	fh, err := os.OpenFile(g.config, flags, 0o644)
	if errors.Is(err, fs.ErrExist) {
		err = fmt.Errorf("%s já existe; use --force para sobrescrever", g.config)
	}
	if err == nil {
		_, err = fh.Write(exampleJSON)
		if cerr := fh.Close(); err == nil {
			err = cerr
		}
	}
	if err != nil {
		return a.finish(&report{Command: "init"}, g, err)
	}
	fmt.Fprintf(a.out, "%s criado\n", g.config)
	return 0
}

func (a *app) cmdValidate(_ context.Context, args []string) int {
	var g global
	f := a.newFlagSet("validate")
	g.bind(f)
	if _, code, ok := a.parseCmd(f, args, 0); !ok {
		return code
	}
	rep := newReport("validate", "")
	cfg, err := config.Load(g.config)
	if err == nil && !g.json {
		names := make([]string, 0, len(cfg.Targets))
		for n := range cfg.Targets {
			names = append(names, n)
		}
		sort.Strings(names)
		fmt.Fprintf(a.out, "%s é válido (%d alvo(s): %s)\n", g.config, len(names), strings.Join(names, ", "))
	}
	return a.finish(rep, g, err)
}

func (a *app) cmdVersion(ctx context.Context, args []string) int {
	var g global
	var check bool
	f := a.newFlagSet("version")
	g.bind(f)
	f.BoolVar(&check, "check", false, "consulta a última release")
	if _, code, ok := a.parseCmd(f, args, 0); !ok {
		return code
	}
	if !check || a.env.Update == nil {
		fmt.Fprintln(a.out, buildinfo.String())
		return 0
	}
	// A falha da consulta não muda o código de saída: vira aviso.
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	info, err := a.env.Update.Check(cctx, buildinfo.Version)
	rep := newReport("version", "")
	rep.Version, rep.Update = buildinfo.Version, info
	if err != nil {
		a.warn(rep, g.json, "consulta da última versão falhou: "+err.Error())
	}
	if g.json {
		a.writeJSON(rep)
		return 0
	}
	fmt.Fprintln(a.out, buildinfo.String())
	switch {
	case info != nil:
		fmt.Fprintln(a.out, notice(info))
	case err == nil:
		fmt.Fprintln(a.out, "atualizado")
	}
	return 0
}

func (a *app) cmdExplain(args []string) int {
	var g global
	var tname string
	f := a.newFlagSet("explain")
	g.bind(f)
	f.StringVar(&tname, "target", "", "alvo cujas regras somam às da raiz")
	pos, code, ok := a.parseCmd(f, args, 1)
	if !ok {
		return code
	}
	err := a.explain(g, tname, pos[0])
	if err != nil {
		return a.finish(newReport("explain", tname), g, err)
	}
	return 0
}

func (a *app) explain(g global, tname, arg string) error {
	cfg, err := config.Load(g.config)
	if err != nil {
		return err
	}
	var tg *config.Target
	var tperm *config.Permissions
	if tname != "" {
		if tg, err = cfg.Target(tname); err != nil {
			return err
		}
		tperm = tg.Permissions
	}
	m, err := match.New(cfg.Excludes(tg))
	if err != nil {
		return fmt.Errorf("%w: %v", config.ErrConfig, err)
	}
	r, err := perm.New(cfg.Permissions, tperm)
	if err != nil {
		return fmt.Errorf("%w: %v", config.ErrConfig, err)
	}
	rel, isDir, err := relToSource(cfg.Source, arg)
	if err != nil {
		return err
	}
	fmt.Fprintln(a.out, rel)
	if rule := m.Rule(rel, isDir); m.Excluded(rel, isDir) {
		fmt.Fprintf(a.out, "  excluído por %q\n", rule)
	} else {
		fmt.Fprintln(a.out, "  incluído")
	}
	steps := r.Explain(rel, isDir)
	fmt.Fprintln(a.out, "  permissão:")
	for _, s := range steps {
		fmt.Fprintf(a.out, "    %-16s %-22s %-8s -> %04o\n", s.Source, s.Pattern, s.Value, s.Result)
	}
	fmt.Fprintf(a.out, "  modo final: %04o\n", steps[len(steps)-1].Result)
	return nil
}

// relToSource converte o argumento (relativo à origem, ou absoluto dentro dela) em caminho "/" e diz se é pasta.
func relToSource(src, arg string) (string, bool, error) {
	isDir := strings.HasSuffix(arg, "/") || strings.HasSuffix(arg, `\`)
	p := arg
	if filepath.IsAbs(p) {
		var err error
		if p, err = filepath.Rel(src, p); err != nil {
			return "", false, err
		}
	}
	rel := filepath.ToSlash(filepath.Clean(p))
	if rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
		return "", false, fmt.Errorf("%q fica fora da origem %s", arg, src)
	}
	if fi, err := os.Stat(filepath.Join(src, filepath.FromSlash(rel))); err == nil && fi.IsDir() {
		isDir = true
	}
	return rel, isDir, nil
}

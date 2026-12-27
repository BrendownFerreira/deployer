package cli

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/BrendownFerreira/deployer/internal/buildinfo"
	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/match"
	"github.com/BrendownFerreira/deployer/internal/paths"
	"github.com/BrendownFerreira/deployer/internal/perm"
	"github.com/BrendownFerreira/deployer/internal/pull"
	"github.com/BrendownFerreira/deployer/internal/transport"
	"github.com/BrendownFerreira/deployer/internal/trust"
	"github.com/BrendownFerreira/deployer/internal/update"
)

//go:embed example.json
var exampleJSON []byte

func (a *app) cmdInit(args []string) int {
	var o opts
	f := a.newFlagSet("init")
	bindFlags("init", f, &o)
	if _, code, ok := a.parseCmd(f, args, 0); !ok {
		return code
	}
	g := o.global
	flags := os.O_WRONLY | os.O_CREATE | os.O_EXCL
	if o.force {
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
	rep := newReport("init", "")
	a.skillHint(rep, g.json)
	if err != nil {
		return a.finish(rep, g, err)
	}
	fmt.Fprintf(a.out, "%s criado\n", g.config)
	return 0
}

func (a *app) cmdValidate(ctx context.Context, args []string) int {
	var o opts
	f := a.newFlagSet("validate")
	bindFlags("validate", f, &o)
	if _, code, ok := a.parseCmd(f, args, 0); !ok {
		return code
	}
	g := o.global
	rep := newReport("validate", "")
	a.skillHint(rep, g.json)
	cfg, err := config.Load(g.config)
	var names []string
	if err == nil {
		for n := range cfg.Targets {
			names = append(names, n)
		}
		sort.Strings(names)
		if o.tname != "" {
			_, err = cfg.Target(o.tname)
		}
		bad := cfg.TargetErrors() // regras de alvo com ${VAR} ausente não compilam; só o --target cobra
		// o schema não pega glob inválido, defaults relativos nem regra negada: o plan pegaria
		for _, n := range names {
			if err != nil {
				break
			}
			// o exclude das origens não tem variável: vale também para o alvo que ficou em bad
			srcs := cfg.Targets[n].Pull
			for _, s := range slices.Sorted(maps.Keys(srcs)) {
				if err = pull.CheckTo(cfg, g.config, cfg.Targets[n], srcs[s]); err != nil {
					break
				}
				if _, e := match.NewBare(srcs[s].Exclude); e != nil {
					err = fmt.Errorf("%w: alvo %q: origem %q: %v", config.ErrConfig, n, s, e)
					break
				}
			}
			if err == nil {
				err = cfg.Targets[n].OverlapErr()
			}
			if err != nil || bad[n] != nil {
				continue
			}
			if _, _, err = compileRules(cfg, cfg.Targets[n], g.config, false); err != nil {
				err = inTarget(n, err)
				break
			}
		}
	}
	if err == nil && !g.json {
		fmt.Fprintf(a.out, "%s é válido (%d alvo(s): %s)\n", esc(g.config), len(names), esc(strings.Join(names, ", ")))
	}
	var info *update.Info
	if errors.Is(err, config.ErrUnknownKey) && a.env.Update != nil {
		info = waitUpdate(a.env.Update.Start(ctx, buildinfo.Version))
	}
	return a.finishUpdate(rep, g, err, info)
}

// inTarget põe o nome do alvo em err, que patternErr às vezes já traz.
func inTarget(name string, err error) error {
	if strings.Contains(err.Error(), fmt.Sprintf("alvo %q", name)) {
		return err
	}
	return fmt.Errorf("alvo %q: %w", name, err)
}

// pushExcludes é o exclude escrito (raiz e alvo) mais o arquivo de config, o env_file e os
// arquivos de segredo de todos os alvos, quando moram dentro da origem.
func pushExcludes(cfg *config.Config, tg *config.Target, cfgPath string) []string {
	pats := cfg.Excludes(tg)
	add := func(rel string) { pats = append(pats, match.Literal(filepath.ToSlash(rel))) }
	own := []string{cfg.EnvFile}
	if abs, err := filepath.Abs(cfgPath); err == nil {
		own = append(own, abs)
	}
	home, _ := os.UserHomeDir()
	for _, t := range cfg.Targets {
		own = append(own, t.PasswordFile, t.PassphraseFile)
		if t.Key != "" { // Key traz também o key_file; relativa, parte da pasta do comando, como no login
			if k, err := filepath.Abs(paths.ExpandHome(t.Key, home)); err == nil {
				own = append(own, k)
			}
		}
	}
	for _, p := range own {
		if rel, err := filepath.Rel(cfg.Source, p); p != "" && err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			add(rel)
		}
	}
	// o env_file pode ter senha: vale também o nome real, se o config o escreve com outras maiúsculas ou por um link
	if !paths.Remote(cfg.Dir, cfg.Source) {
		for _, p := range own {
			if p == "" || paths.Remote(cfg.Dir, p) {
				continue
			}
			if rel, ok := paths.Under(cfg.Source, p); ok && rel != "." && rel != "" {
				add(rel)
			}
		}
	}
	return pats
}

// compileRules monta o exclude e as permissões da raiz mais as do alvo (tg pode ser nil).
// O arquivo de config (cfgPath) fica de fora quando mora dentro da origem, como o deployer.json.
// trusted: o config já passou pelo gate; sem isso, nada em outra máquina é consultado.
func compileRules(cfg *config.Config, tg *config.Target, cfgPath string, trusted bool) (*match.Matcher, *perm.Resolver, error) {
	pats := pushExcludes(cfg, tg, cfgPath)
	m, err := match.New(pats)
	if err != nil {
		return nil, nil, patternErr(cfg, tg, pats, err)
	}
	if tg != nil && len(tg.Files) > 0 {
		for _, dest := range slices.Sorted(maps.Keys(tg.Files)) {
			if p := filepath.Join(cfg.Source, filepath.FromSlash(dest)); trusted || !paths.Remote(cfg.Dir, p) {
				if st, err := os.Lstat(p); err == nil && !m.Excluded(dest, st.IsDir()) {
					return nil, nil, fmt.Errorf("%w: %q está em source e em files; exclua-o ou tire de files", config.ErrConfig, dest)
				}
			}
			pats = append(pats, match.Literal(dest)) // o destino de files fica fora da listagem e da varredura
		}
		if m, err = match.New(pats); err != nil {
			return nil, nil, patternErr(cfg, tg, pats, err)
		}
	}
	var tperm *config.Permissions
	if tg != nil {
		tperm = tg.Permissions
	}
	r, err := perm.New(cfg.Permissions, tperm)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %v", config.ErrConfig, err)
	}
	return m, r, nil
}

// patternErr devolve o erro do match; se o padrão ruim veio de um exclude do alvo com ${}, cita só o campo.
func patternErr(cfg *config.Config, tg *config.Target, pats []string, err error) error {
	if tg != nil {
		for i, p := range pats {
			j := i - len(cfg.Exclude)
			if j >= 0 && j < len(tg.ExcludeVar) && tg.ExcludeVar[j] {
				if _, e := match.New([]string{p}); e != nil {
					return fmt.Errorf("%w: alvo %q: exclude[%d] inválido", config.ErrConfig, tg.Name, j)
				}
			}
		}
	}
	return fmt.Errorf("%w: %v", config.ErrConfig, err)
}

func (a *app) cmdVersion(ctx context.Context, args []string) int {
	var o opts
	f := a.newFlagSet("version")
	bindFlags("version", f, &o)
	if _, code, ok := a.parseCmd(f, args, 0); !ok {
		return code
	}
	g := o.global
	rep := newReport("version", "")
	a.skillHint(rep, g.json)
	if !o.check || a.env.Update == nil {
		fmt.Fprintln(a.out, buildinfo.String())
		return 0
	}
	// A falha da consulta não muda o código de saída: vira aviso.
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	info, err := a.env.Update.Check(cctx, buildinfo.Version)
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

// cmdTrust grava a confiança no config atual: rodar o comando é a decisão, sem pergunta.
func (a *app) cmdTrust(args []string) int {
	var o opts
	f := a.newFlagSet("trust")
	bindFlags("trust", f, &o)
	if _, code, ok := a.parseCmd(f, args, 0); !ok {
		return code
	}
	g := o.global
	rep := newReport("trust", "")
	cfg, err := config.Load(g.config)
	if err != nil {
		return a.finish(rep, g, err)
	}
	data, sum, dir, err := assessConfig(g.config, cfg)
	if err != nil {
		return a.finish(rep, g, err)
	}
	hash := trust.ConfigHash(cfg, data)
	cfgAbs, _ := filepath.Abs(g.config)
	if sum.Sensitive {
		if !g.json {
			printTrust(a.out, g.config, sum)
		}
		if err := trust.Record(dir, g.config, hash); err != nil {
			return a.finish(rep, g, fmt.Errorf("%w: não consegui gravar a confiança: %v", config.ErrConfig, err))
		}
	}
	switch {
	case g.json:
		enc := json.NewEncoder(a.out)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		_ = enc.Encode(map[string]any{"format": 1, "command": "trust", "config": cfgAbs, "sha256": hash, "sensitive": sum.Sensitive})
	case sum.Sensitive:
		fmt.Fprintf(a.out, "confiado: %s\n", esc(g.config))
	default:
		fmt.Fprintln(a.out, "nada a confiar: o config não tem hooks, files, pull, ${VAR}, env_file nem source fora da pasta")
	}
	return 0
}

func (a *app) cmdExplain(args []string) int {
	var o opts
	f := a.newFlagSet("explain")
	bindFlags("explain", f, &o)
	pos, code, ok := a.parseCmd(f, args, 1)
	if !ok {
		return code
	}
	g, tname := o.global, o.tname
	rep := newReport("explain", tname)
	a.skillHint(rep, g.json)
	err := a.explain(g, tname, pos[0])
	if err != nil {
		return a.finish(rep, g, err)
	}
	return 0
}

func (a *app) explain(g global, tname, arg string) error {
	cfg, err := config.Load(g.config)
	if err != nil {
		return err
	}
	var tg *config.Target
	if tname != "" {
		if tg, err = cfg.Target(tname); err != nil {
			return err
		}
	}
	m, r, err := compileRules(cfg, tg, g.config, false)
	if err != nil {
		return err
	}
	rel, isDir, err := relToSource(cfg.Dir, cfg.Source, cfg.SourceVar, arg)
	if err != nil {
		return err
	}
	fmt.Fprintln(a.out, esc(rel))
	steps := r.Explain(rel, isDir)
	fromFiles := false
	if tg != nil && !isDir {
		_, fromFiles = tg.Files[rel]
	}
	switch rule := m.Rule(rel, isDir); {
	case fromFiles: // está no exclude só para nunca ser apagado
		fmt.Fprintln(a.out, "  enviado por files")
		steps = r.ExplainFiles(rel)
	case m.Excluded(rel, isDir):
		fmt.Fprintf(a.out, "  excluído por %q\n", rule)
	case !isDir && transport.IsTemp(rel): // o scan o pula
		fmt.Fprintln(a.out, "  excluído (temporário do deployer)")
	default:
		fmt.Fprintln(a.out, "  incluído")
	}
	fmt.Fprintln(a.out, "  permissão:")
	for _, s := range steps {
		fmt.Fprintf(a.out, "    %-16s %-22s %-8s -> %04o\n", s.Source, esc(s.Pattern), s.Value, s.Result)
	}
	fmt.Fprintf(a.out, "  modo final: %04o\n", steps[len(steps)-1].Result)
	return nil
}

// relToSource converte o argumento (relativo à origem, ou absoluto dentro dela) em caminho "/" e diz se é pasta.
func relToSource(dir, src string, srcVar bool, arg string) (string, bool, error) {
	isDir := strings.HasSuffix(arg, "/") || strings.HasSuffix(arg, `\`)
	p := arg
	if filepath.IsAbs(p) {
		var err error
		if p, err = filepath.Rel(src, p); err != nil {
			if srcVar { // o erro traz o caminho expandido
				return "", false, fmt.Errorf("%w: %q fica fora da origem", config.ErrConfig, arg)
			}
			return "", false, err
		}
	}
	rel := filepath.ToSlash(filepath.Clean(p))
	if rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
		if srcVar { // o valor de ${VAR} pode ser segredo
			return "", false, fmt.Errorf("%q fica fora da origem", arg)
		}
		return "", false, fmt.Errorf("%q fica fora da origem %s", arg, src)
	}
	if full := filepath.Join(src, filepath.FromSlash(rel)); !paths.Remote(dir, full) { // o explain não passa pelo gate
		if fi, err := os.Stat(full); err == nil && fi.IsDir() {
			isDir = true
		}
	}
	return rel, isDir, nil
}

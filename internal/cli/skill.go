package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/mod/semver"

	"github.com/BrendownFerreira/deployer/internal/buildinfo"
	"github.com/BrendownFerreira/deployer/internal/paths"
	"github.com/BrendownFerreira/deployer/skill"
)

// skillFolder é uma raiz de skills da tabela, abaixo de base (a home ou o projeto).
type skillFolder struct {
	base, root string
	project    bool
}

func (f skillFolder) file() string { return filepath.Join(f.root, "deployer", "SKILL.md") }

// remote diz se chegar à skill do projeto levaria a outra máquina; decide sem tocar no caminho.
// A pasta do usuário num compartilhamento é escolha dele.
func (f skillFolder) remote() bool { return f.project && paths.Remote(f.base, f.file()) }

// outside devolve a pasta real quando um link leva dir, do projeto base, para fora dele. Toca em
// dir: só depois do teste de outra máquina.
func outside(base, dir string) (real string, ok bool) {
	if _, in := paths.Under(base, dir); in {
		return "", false
	}
	return paths.Real(dir), true
}

// linked diz se o SKILL.md é um link: quem o atualiza é a origem dele.
func (f skillFolder) linked() bool {
	fi, err := os.Lstat(f.file())
	return err == nil && fi.Mode()&os.ModeSymlink != 0
}

// skillFolders são todas as pastas da tabela, as do usuário (sem home, nenhuma) e as do projeto atual.
func skillFolders(home string) (out []skillFolder) {
	cwd, err := os.Getwd()
	for _, dir := range skill.Dirs() {
		if home != "" {
			out = append(out, skillFolder{base: home, root: filepath.Join(home, filepath.FromSlash(dir))})
		}
	}
	for _, dir := range skill.Dirs() {
		if err == nil {
			out = append(out, skillFolder{base: cwd, root: filepath.Join(cwd, filepath.FromSlash(dir)), project: true})
		}
	}
	return out
}

// skillHint avisa quando há skill de uma versão mais antiga que o binário em alguma pasta da tabela (design §7.9).
// Não avisa em build sem semver (dev) nem com versão ilegível; nunca muda o código de saída.
func (a *app) skillHint(rep *report, jsonMode bool) {
	if a.env.Home == "" {
		return
	}
	found, oldest := false, ""
	for _, f := range skillFolders(a.env.Home) {
		// A pasta do projeto vem do repositório e aqui ainda não houve confiança: um link dela
		// para outra máquina não é seguido.
		if f.remote() {
			continue
		}
		found = found || skill.Installed(f.root)
		// só conta o que `skill update` regrava, para o aviso nunca pedir um update que não resolve
		if f.linked() {
			continue
		}
		if _, out := outside(f.base, filepath.Dir(f.file())); f.project && out {
			continue
		}
		if v, ok := skill.InstalledVersion(f.root); ok && semver.IsValid("v"+v) && (oldest == "" || semver.Compare("v"+v, "v"+oldest) < 0) {
			oldest = v
		}
	}
	// Quem usa --json costuma ser agente: sem a skill na máquina nem no projeto, plan e validate a recomendam.
	if !found && jsonMode && a.env.Getenv("CI") == "" && (rep.Command == "plan" || rep.Command == "validate") {
		a.warn(rep, jsonMode, "agentes: a skill do deployer ensina o uso seguro; instale com: deployer skill install (--agent ou --dir <raiz> para outra ferramenta) ou leia com: deployer skill show")
		return
	}
	cur := "v" + buildinfo.Version
	if oldest != "" && semver.IsValid(cur) && semver.Compare("v"+oldest, cur) < 0 {
		a.warn(rep, jsonMode, fmt.Sprintf("skill do deployer desatualizada (v%s); rode: deployer skill update", oldest))
	}
}

func (a *app) cmdSkill(ctx context.Context, args []string) int {
	if len(args) > 0 && slices.Contains([]string{"-h", "-help", "--help"}, args[0]) {
		return a.cmdHelp([]string{"skill"})
	}
	if len(args) == 0 || !slices.Contains([]string{"install", "update", "show"}, args[0]) {
		const use = "falta o subcomando; uso: deployer skill install [opções] | deployer skill update | deployer skill show"
		fmt.Fprintln(a.err, "erro: "+use)
		a.usageJSON(append([]string{"skill"}, args...), use)
		return 2
	}
	name := "skill " + args[0]
	var o opts
	f := a.newFlagSet(name)
	bindFlags(name, f, &o)
	if _, code, ok := a.parseCmd(f, args[1:], 0); !ok {
		return code
	}
	var err error
	switch args[0] {
	case "show":
		_, _ = a.out.Write(skill.Render(buildinfo.Version))
	case "update":
		err = a.skillUpdate()
	default:
		err = a.skillInstall(ctx, o)
	}
	code, msg := errText(err)
	if msg != "" {
		fmt.Fprintln(a.err, "erro: "+esc(msg))
	}
	return code
}

// skillUpdate regrava a skill onde ela já está; não instala em pasta nova nem toca nas referências.
func (a *app) skillUpdate() (failed error) {
	cur := "v" + buildinfo.Version
	var done []string // caminhos reais das cópias já tratadas
	var links []skillFolder
	found := false
	fail := func(msg string) {
		fmt.Fprintln(a.err, "erro: "+esc(msg))
		failed = errFailed
	}
	warn := func(f skillFolder, msg string) { fmt.Fprintf(a.err, "aviso: %s %s\n", esc(f.file()), esc(msg)) }
	for _, f := range skillFolders(a.env.Home) {
		if f.remote() {
			warn(f, "é um link para outra máquina; não atualizada")
			continue
		}
		if _, err := os.Lstat(f.file()); err != nil {
			if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
				fail(err.Error())
			}
			continue
		}
		found = true
		if f.linked() { // só depois das cópias de verdade se sabe se o alvo é uma delas
			links = append(links, f)
			continue
		}
		real := paths.Real(f.file()) // uma pasta que é link para outra é tratada uma vez só
		if slices.Contains(done, real) {
			continue
		}
		done = append(done, real)
		if dir, out := outside(f.base, filepath.Dir(f.file())); f.project && out {
			warn(f, "leva para fora do projeto, para "+dir+"; não atualizada")
			continue
		}
		if v, ok := skill.InstalledVersion(f.root); ok && semver.IsValid(cur) && semver.IsValid("v"+v) && semver.Compare("v"+v, cur) > 0 {
			fmt.Fprintf(a.err, "%s é da v%s, mais nova que este deployer; não atualizada\n", esc(f.file()), esc(v))
			continue
		}
		if p, err := skill.Install(f.root, buildinfo.Version); err != nil {
			fail(err.Error())
		} else {
			fmt.Fprintln(a.out, esc(p))
		}
	}
	for _, f := range links {
		if !slices.Contains(done, paths.Real(f.file())) {
			warn(f, "é um link simbólico; atualize a cópia de lá na origem, "+paths.Real(f.file()))
		}
	}
	if !found && failed == nil {
		fmt.Fprintln(a.err, "nenhuma skill do deployer instalada; use: deployer skill install")
	}
	return failed
}

var errNoSkillHome = usageError{msg: "skill install: informe --dir <raiz> ou --project (sem pasta de skills padrão)"}

func (a *app) skillInstall(ctx context.Context, o opts) error {
	usage := func(msg string) error { return usageError{msg: "skill install: " + msg} }
	switch {
	case o.dir != "" && (o.project || o.userWide || o.agentSet):
		return usage("--dir não combina com --project, --global nem --agent")
	case o.project && o.userWide:
		return usage("--global e --project não combinam")
	}
	var chosen []skill.Agent
	if o.agentSet {
		var names []string
		for _, ag := range skill.Agents {
			names = append(names, ag.Name)
		}
		want := strings.Split(o.agent, ",")
		for i := range want {
			want[i] = strings.TrimSpace(want[i])
			if !slices.Contains(names, want[i]) {
				return usage(fmt.Sprintf("agente desconhecido %q; use %s", want[i], strings.Join(names, ", ")))
			}
		}
		for _, ag := range skill.Agents {
			if slices.Contains(want, ag.Name) {
				chosen = append(chosen, ag)
			}
		}
	}
	tty := a.env.IsTTY()
	// Sem terminal e sem escolha de agente, como sempre foi: a pasta do Claude Code, sem referência.
	if o.dir != "" || (!tty && !o.agentSet && !o.yes) {
		root := o.dir
		switch {
		case root != "":
		case o.project:
			root = skill.ProjectDir()
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			if err := a.checkProjectRoot(cwd, root, true); err != nil {
				return err
			}
		case a.env.Home == "": // só Main resolve a pasta do usuário; MainEnv nunca cai na home por conta própria
			return errNoSkillHome
		default:
			root = filepath.Join(a.env.Home, ".claude", "skills")
		}
		p, err := skill.Install(root, buildinfo.Version)
		if err != nil {
			return err
		}
		fmt.Fprintln(a.out, esc(p))
		return nil
	}

	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	ask := tty && !o.yes
	project := o.project
	if ask && !o.project && !o.userWide {
		fmt.Fprintf(a.err, "Instalar a skill para:\n  1) todos os seus projetos (usuário)\n  2) só este projeto (%s)\n", esc(cwd))
		err := a.question(ctx, "Escolha [1]: ", func(s string) error {
			if s != "" && s != "1" && s != "2" {
				return fmt.Errorf("escolha inválida %q; digite 1 ou 2", s)
			}
			project = s == "2"
			return nil
		})
		if err != nil {
			return err
		}
	}
	base := a.env.Home
	if project {
		base = cwd
	} else if base == "" {
		return errNoSkillHome
	}
	reference := project && !o.noReference
	if chosen == nil {
		if chosen, err = a.chooseAgents(ctx, ask, project, reference, base); err != nil {
			return err
		}
	}

	// uma cópia por pasta, também quando uma é link para a outra
	var roots []string
	rootOf := map[string]string{} // Agent.Dir -> raiz onde ele lê
	seen := map[string]string{}
	for _, ag := range chosen {
		root := filepath.Join(base, filepath.FromSlash(ag.Dir))
		if project {
			if err := a.checkProjectRoot(base, root, !ask); err != nil { // com pergunta, a tela mostra o caminho
				return err
			}
		}
		rootOf[ag.Dir] = root
		if real := paths.Real(root); seen[real] == "" {
			seen[real] = root
			roots = append(roots, root)
		} else {
			rootOf[ag.Dir] = seen[real]
		}
	}
	var refFiles []string
	refDir := map[string]string{}
	if reference {
		for _, ag := range chosen {
			for _, name := range existingRefs(base, ag) {
				if refDir[name] == "" {
					refDir[name] = ag.Dir
					refFiles = append(refFiles, name)
				}
			}
		}
	}

	if ask {
		fmt.Fprintln(a.err, "\nVai gravar:")
		for _, root := range roots {
			p := filepath.Join(root, "deployer", "SKILL.md")
			if rel, err := filepath.Rel(base, p); project && err == nil {
				dir, out := outside(base, filepath.Dir(p))
				p = filepath.ToSlash(rel)
				if out {
					p += " (por link, grava em " + filepath.Join(dir, "SKILL.md") + ")"
				}
			}
			fmt.Fprintln(a.err, "  "+esc(p))
		}
		if len(refFiles) > 0 {
			fmt.Fprintf(a.err, "Vai pôr ou atualizar a referência em:\n  %s\n", strings.Join(refFiles, "\n  "))
		}
		confirmed := true
		err := a.question(ctx, "Confirmar? [S/n] ", func(s string) error {
			switch l := strings.ToLower(s); {
			case l == "" || yes(l):
			case slices.Contains([]string{"n", "não", "nao", "no"}, l):
				confirmed = false
			default:
				return fmt.Errorf("resposta inválida %q; digite s ou n", s)
			}
			return nil
		})
		if err != nil {
			return err
		}
		if !confirmed {
			return errors.New("cancelado")
		}
	}

	var failed error
	written := map[string]bool{}
	for _, root := range roots {
		p, err := skill.Install(root, buildinfo.Version)
		if err != nil {
			fmt.Fprintln(a.err, "erro: "+esc(err.Error()))
			failed = errFailed
			continue
		}
		written[root] = true
		fmt.Fprintln(a.out, esc(p))
	}
	var done []os.FileInfo // dois nomes para o mesmo arquivo, link ou hardlink, levam um bloco só
	for _, name := range refFiles {
		if !written[rootOf[refDir[name]]] {
			continue
		}
		if p := filepath.Join(base, filepath.FromSlash(name)); !paths.Remote(base, p) {
			if fi, err := os.Stat(p); err == nil {
				if slices.ContainsFunc(done, func(d os.FileInfo) bool { return os.SameFile(d, fi) }) {
					continue
				}
				done = append(done, fi)
			}
		}
		switch err := skill.Reference(base, name, refDir[name]); {
		case errors.Is(err, skill.ErrKept):
			fmt.Fprintln(a.err, "aviso: "+esc(err.Error()))
		case err != nil:
			fmt.Fprintln(a.err, "erro: "+esc(err.Error()))
			failed = errFailed
		}
	}
	return failed
}

// checkProjectRoot recusa a pasta de skills do projeto que leva a outra máquina; a que sai do
// projeto por link vale, porque a pessoa pediu, e warn diz onde vai gravar.
func (a *app) checkProjectRoot(base, root string, warn bool) error {
	dir := filepath.Join(root, "deployer")
	if paths.Remote(base, filepath.Join(dir, "SKILL.md")) {
		return fmt.Errorf("%s é um link para outra máquina; recusado", root)
	}
	if real, out := outside(base, dir); warn && out {
		fmt.Fprintf(a.err, "aviso: %s sai do projeto por link; grava em %s\n", esc(dir), esc(filepath.Join(real, "SKILL.md")))
	}
	return nil
}

// existingRefs são os arquivos de instrução de ag que existem no projeto. Um link para outra
// máquina entra na lista sem ser tocado: Reference o recusa com o motivo.
func existingRefs(root string, ag skill.Agent) (out []string) {
	for _, name := range ag.Refs {
		p := filepath.Join(root, filepath.FromSlash(name))
		if !paths.Remote(root, p) {
			if _, err := os.Lstat(p); err != nil {
				continue
			}
		}
		out = append(out, name)
	}
	return out
}

// chooseAgents devolve os agentes marcados (os que deixaram sinal) ou, com ask, os escolhidos na lista.
func (a *app) chooseAgents(ctx context.Context, ask, project, reference bool, base string) (chosen []skill.Agent, err error) {
	var marked []skill.Agent
	for _, ag := range skill.Agents {
		if (project && ag.InProject(base)) || (!project && ag.Detected(base)) {
			marked = append(marked, ag)
		}
	}
	if !ask {
		if len(marked) == 0 {
			return nil, usageError{msg: "skill install: nenhum agente detectado; use --agent <nomes>"}
		}
		return marked, nil
	}
	fmt.Fprintln(a.err, "\nAgentes:")
	for i, ag := range skill.Agents {
		mark := " "
		if slices.ContainsFunc(marked, func(m skill.Agent) bool { return m.Name == ag.Name }) {
			mark = "x"
		}
		dir := ag.Dir
		if !project {
			dir = "~/" + dir
		}
		line := fmt.Sprintf("  %d) [%s] %-18s%-18s", i+1, mark, ag.Title, dir)
		if reference {
			if names := existingRefs(base, ag); len(names) > 0 {
				line += "referência em " + strings.Join(names, ", ")
			}
		}
		fmt.Fprintln(a.err, strings.TrimRight(line, " "))
	}
	err = a.question(ctx, `Números separados por vírgula, "todos", ou Enter para os marcados: `, func(s string) error {
		switch {
		case s == "" && len(marked) == 0:
			return errors.New(`nenhum agente marcado; digite os números ou "todos"`)
		case s == "":
			chosen = marked
			return nil
		case strings.EqualFold(s, "todos"):
			chosen = skill.Agents
			return nil
		}
		invalid := fmt.Errorf(`entrada inválida %q; use números de 1 a %d separados por vírgula, "todos" ou Enter`, s, len(skill.Agents))
		picked := map[int]bool{}
		for _, part := range strings.Split(s, ",") {
			if part = strings.TrimSpace(part); part == "" {
				continue
			}
			n, err := strconv.Atoi(part)
			if err != nil || n < 1 || n > len(skill.Agents) {
				return invalid
			}
			picked[n-1] = true
		}
		if len(picked) == 0 {
			return invalid
		}
		for i, ag := range skill.Agents {
			if picked[i] {
				chosen = append(chosen, ag)
			}
		}
		return nil
	})
	return chosen, err
}

// question pergunta em stderr até answer aceitar a resposta. Ctrl-C cancela; fim da entrada é erro.
func (a *app) question(ctx context.Context, prompt string, answer func(string) error) error {
	for {
		fmt.Fprint(a.err, prompt)
		s := a.lineTo(ctx, a.err)
		if ctx.Err() != nil {
			return errors.New("cancelado")
		}
		if s == "" { // Enter traz ao menos a quebra de linha
			return errors.New("cancelado: fim da entrada")
		}
		err := answer(strings.TrimSpace(s))
		if err == nil {
			return nil
		}
		fmt.Fprintln(a.err, esc(err.Error()))
	}
}

package cli

import (
	"fmt"
	"path/filepath"
	"slices"

	"golang.org/x/mod/semver"

	"github.com/BrendownFerreira/deployer/internal/buildinfo"
	"github.com/BrendownFerreira/deployer/internal/paths"
	"github.com/BrendownFerreira/deployer/skill"
)

// skillHint avisa quando a skill instalada em Env.SkillDir é de uma versão mais antiga que o binário (design §7.9).
// Não avisa em build sem semver (dev) nem com versão ilegível; nunca muda o código de saída.
func (a *app) skillHint(rep *report, jsonMode bool) {
	// Quem usa --json costuma ser agente: sem a skill na máquina nem no projeto, plan e validate a recomendam.
	if jsonMode && a.env.SkillDir != "" && a.env.Getenv("CI") == "" && (rep.Command == "plan" || rep.Command == "validate") &&
		!skill.Installed(a.env.SkillDir) && !projectSkill() {
		a.warn(rep, jsonMode, "agentes: a skill do deployer ensina o uso seguro; instale com: deployer skill install (--dir <raiz> para outra ferramenta) ou leia com: deployer skill show")
		return
	}
	cur := "v" + buildinfo.Version
	if a.env.SkillDir == "" || !semver.IsValid(cur) {
		return
	}
	v, ok := skill.InstalledVersion(a.env.SkillDir)
	if !ok || !semver.IsValid("v"+v) || semver.Compare("v"+v, cur) >= 0 {
		return
	}
	a.warn(rep, jsonMode, fmt.Sprintf("skill do deployer desatualizada (v%s); rode: deployer skill install", v))
}

// projectSkill diz se o projeto traz a skill. O .claude vem do repositório e aqui ainda não houve confiança:
// um link dele para outra máquina não é seguido.
func projectSkill() bool {
	root := skill.ProjectDir()
	return !paths.Remote(filepath.Dir(filepath.Dir(root)), filepath.Join(root, "deployer", "SKILL.md")) && skill.Installed(root)
}

func (a *app) cmdSkill(args []string) int {
	if len(args) > 0 && slices.Contains([]string{"-h", "-help", "--help"}, args[0]) {
		return a.cmdHelp([]string{"skill"})
	}
	if len(args) == 0 || (args[0] != "install" && args[0] != "show") {
		const use = "falta o subcomando; uso: deployer skill install [--dir <raiz> | --project] | deployer skill show"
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
	if args[0] == "show" {
		_, _ = a.out.Write(skill.Render(buildinfo.Version))
		return 0
	}
	root := o.dir
	switch {
	case o.dir != "" && o.project:
		fmt.Fprintln(a.err, "erro: skill install: --dir e --project não combinam")
		return 2
	case o.project:
		root = skill.ProjectDir()
	case root == "":
		root = a.env.SkillDir
		if root == "" { // só Main resolve a pasta do usuário; MainEnv nunca cai na home por conta própria
			fmt.Fprintln(a.err, "erro: skill install: informe --dir <raiz> ou --project (sem pasta de skills padrão)")
			return 2
		}
	}
	p, err := skill.Install(root, buildinfo.Version)
	if err != nil {
		fmt.Fprintln(a.err, "erro: "+esc(err.Error()))
		return 1
	}
	fmt.Fprintln(a.out, esc(p))
	return 0
}

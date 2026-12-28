package cli

import (
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode/utf8"
)

// command é um comando no help; as opções vêm de flagBinders, a mesma definição que o comando usa.
type command struct {
	name, args, sum string
	examples        []string
	note            string // depois do uso
	use             string // argumentos com projects; o help mostra estes, e args fica para o formato simples
}

func (c command) usage() string {
	if c.args == "" {
		return "deployer " + c.name
	}
	return "deployer " + c.name + " " + c.args
}

const projectsNote = "Sem nome, vão todos os projetos do deployer.json, na ordem do arquivo.\nSem projects no config, o argumento é o alvo: deployer %s <alvo>"

// commandGroups está na ordem em que o help geral mostra.
var commandGroups = []struct {
	title string
	cmds  []command
}{
	{"Deploy", []command{
		{"plan", "<alvo>", "mostra o que seria enviado e apagado, sem alterar nada", []string{"deployer plan", "deployer plan site --target prod"}, projectsNote,
			"[projeto...] [--target <alvo>]"},
		{"push", "<alvo>", "envia as mudanças para o alvo, depois de mostrar o plano", []string{"deployer push", "deployer push site", "deployer push --target prod", "deployer push site --yes --json"}, projectsNote,
			"[projeto...] [--target <alvo>]"},
		{"pull", "<alvo> [origem[/caminho]...]", "traz do servidor o que o projeto declara em pull", []string{"deployer pull site", "deployer pull site backups --dry-run", "deployer pull site logs --target prod"},
			"Com mais de um alvo no projeto, --target é obrigatório.\nSem projects no config, o argumento é o alvo: deployer %s <alvo> [origem[/caminho]...]",
			"<projeto> [origem[/caminho]...] [--target <alvo>]"},
	}},
	{"Configuração", []command{
		{"init", "", "cria um deployer.json de exemplo", []string{"deployer init"}, "", ""},
		{"validate", "", "confere o deployer.json", []string{"deployer validate", "deployer validate --target prod"}, "", ""},
		{"trust", "", "confia no deployer.json atual, o que plan, push e pull podem exigir", []string{"deployer trust"}, "", ""},
		{"explain", "<caminho>", "mostra se um caminho é excluído e a permissão que ele recebe", []string{"deployer explain public/index.php", "deployer explain .env --project site"},
			"Com mais de um projeto, --project é obrigatório.\nSem projects no config: deployer %s <caminho> [--target <alvo>]",
			"<caminho> [--project <projeto>] [--target <alvo>]"},
	}},
	{"Outros", []command{
		{"skill install", "", "instala a skill que ensina agentes a usar o deployer", []string{"deployer skill install", "deployer skill install --project --agent claude,codex"},
			"No terminal, deployer %s pergunta para quem instalar e para quais agentes.", ""},
		{"skill update", "", "regrava a skill onde ela já está instalada", []string{"deployer skill update"}, "", ""},
		{"skill show", "", "imprime a skill", nil, "", ""},
		{"version", "", "mostra a versão; com --check, procura uma mais nova", []string{"deployer version --check"}, "", ""},
	}},
}

func findCommand(name string) (command, bool) {
	for _, g := range commandGroups {
		if i := slices.IndexFunc(g.cmds, func(c command) bool { return c.name == name }); i >= 0 {
			return g.cmds[i], true
		}
	}
	return command{}, false
}

// printRows alinha a segunda coluna pela primeira mais larga.
func printRows(w io.Writer, rows [][2]string) {
	width := 0
	for _, r := range rows {
		width = max(width, utf8.RuneCountInString(r[0]))
	}
	for _, r := range rows {
		fmt.Fprintf(w, "  %-*s  %s\n", width, r[0], r[1])
	}
}

func printHelp(w io.Writer) {
	fmt.Fprint(w, "deployer: publica uma pasta em um servidor (SFTP, FTP) ou em outra pasta, só com o que mudou\n\nUso:\n  deployer <comando> [opções]\n")
	for _, g := range commandGroups {
		fmt.Fprintf(w, "\n%s:\n", g.title)
		for _, c := range g.cmds {
			args, _, _ := strings.Cut(c.args, "[") // os opcionais ficam no help do comando
			if c.use != "" {
				args, _, _ = strings.Cut(c.use, " ")
			}
			fmt.Fprintf(w, "  %-20s  %s\n", strings.TrimSpace(c.name+" "+args), c.sum)
		}
	}
	fmt.Fprint(w, "\nOpções gerais:\n")
	fs := flag.NewFlagSet("", flag.ContinueOnError)
	new(global).bind(fs)
	printRows(w, append(flagRows(fs, func(string) bool { return true }),
		[2]string{"-h, --help", "mostra a ajuda, também a de cada comando"},
		[2]string{"-v, --version", "sem comando, mostra a versão"}))
	fmt.Fprint(w, `
Códigos de saída:
  0  sucesso
  1  erro
  2  erro de configuração ou de uso
  3  alvo em uso por outra execução

Opções de um comando: deployer <comando> --help
Documentação: https://github.com/BrendownFerreira/deployer
`)
}

func printCommandHelp(w io.Writer, c command) {
	use := c.usage()
	if c.use != "" {
		use = "deployer " + c.name + " " + c.use
	}
	fmt.Fprintf(w, "deployer %s: %s\n\nUso:\n  %s [opções]\n", c.name, c.sum, use)
	if c.note != "" {
		fmt.Fprintf(w, "\n"+c.note+"\n", c.name)
	}
	fs := flag.NewFlagSet(c.name, flag.ContinueOnError)
	bindFlags(c.name, fs, &opts{})
	base := flag.NewFlagSet("", flag.ContinueOnError)
	new(global).bind(base)
	isGlobal := func(n string) bool { return base.Lookup(n) != nil }
	if rows := flagRows(fs, func(n string) bool { return !isGlobal(n) }); len(rows) > 0 {
		fmt.Fprint(w, "\nOpções:\n")
		printRows(w, rows)
	}
	fmt.Fprint(w, "\nOpções gerais:\n")
	printRows(w, append(flagRows(fs, isGlobal), [2]string{"-h, --help", "mostra esta ajuda"}))
	if len(c.examples) > 0 {
		fmt.Fprintf(w, "\nExemplos:\n  %s\n", strings.Join(c.examples, "\n  "))
	}
}

// flagRows junta a opção curta com a longa do mesmo texto (-c, --config) e põe o nome do valor entre <>.
func flagRows(fs *flag.FlagSet, keep func(name string) bool) [][2]string {
	short := map[string]string{}
	fs.VisitAll(func(f *flag.Flag) {
		if len(f.Name) == 1 {
			short[f.Usage] = "-" + f.Name + ", "
		}
	})
	var rows [][2]string
	fs.VisitAll(func(f *flag.Flag) {
		if len(f.Name) == 1 || !keep(f.Name) {
			return
		}
		value, text := flag.UnquoteUsage(f)
		left := short[f.Usage]
		if left == "" {
			left = "    "
		}
		left += "--" + f.Name
		if value != "" {
			left += " <" + value + ">"
		}
		if f.DefValue != "" && f.DefValue != "false" {
			text += " (padrão: " + f.DefValue + ")"
		}
		rows = append(rows, [2]string{left, text})
	})
	return rows
}

// cmdHelp atende `help`, `help <comando>` e `help skill`, que tem três subcomandos.
func (a *app) cmdHelp(args []string) int {
	name := strings.Join(args, " ")
	switch c, ok := findCommand(name); {
	case name == "":
		printHelp(a.out)
	case ok:
		printCommandHelp(a.out, c)
	case name == "skill":
		for i, sub := range []string{"skill install", "skill update", "skill show"} {
			if i > 0 {
				fmt.Fprintln(a.out)
			}
			c, _ := findCommand(sub)
			printCommandHelp(a.out, c)
		}
	default:
		return a.unknownCommand(append(args, ""), "comando desconhecido: "+name)
	}
	return 0
}

// unknownCommand é o erro de uso de antes de haver comando; args vai para usageJSON.
func (a *app) unknownCommand(args []string, msg string) int {
	fmt.Fprintf(a.err, "erro: %s\nveja os comandos: deployer help\n", esc(msg))
	a.usageJSON(args, msg)
	return 2
}

// flagMsg traduz os erros do pacote flag que o usuário mais vê.
func flagMsg(err error) string {
	return strings.NewReplacer(
		"flag provided but not defined: ", "opção desconhecida: ",
		"flag needs an argument: ", "falta o valor da opção: ",
	).Replace(err.Error())
}

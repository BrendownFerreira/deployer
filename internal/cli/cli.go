// Package cli liga os pacotes do deployer aos comandos init, validate, plan, push, pull, explain e version (design §7.1).
package cli

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/BrendownFerreira/deployer/internal/config"
	"github.com/BrendownFerreira/deployer/internal/connect"
	"github.com/BrendownFerreira/deployer/internal/transport"
	"github.com/BrendownFerreira/deployer/internal/update"
)

// Env reúne o que os testes precisam trocar; campos nil recebem o valor real.
type Env struct {
	IsTTY  func() bool
	Width  func() int // colunas do terminal em stderr; 0 = não é um terminal, sem linha de progresso
	Getenv func(string) string
	Now    func() time.Time
	Update *update.Checker // nil = sem aviso de versão (nenhum acesso à rede)
	// Home é a pasta do usuário, onde `skill install` e `skill update` gravam e o aviso de skill
	// olha. Vazia = sem aviso (nenhuma leitura da pasta do usuário).
	Home string
	// Connect abre o destino; nil = connect.Open. Os testes trocam por um transporte falso.
	Connect func(ctx context.Context, tg *config.Target, acceptNewHost bool) (transport.Transport, error)
}

func (e Env) withDefaults() Env {
	if e.IsTTY == nil {
		e.IsTTY = stdinIsTTY
	}
	if e.Getenv == nil {
		e.Getenv = os.Getenv
	}
	if e.Connect == nil {
		e.Connect = connect.Open
	}
	if e.Now == nil {
		e.Now = time.Now
	}
	return e
}

// stdinIsTTY usa o console de verdade: NUL e /dev/null também são dispositivos de caractere.
func stdinIsTTY() bool { return term.IsTerminal(int(os.Stdin.Fd())) }

func Main(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	home, _ := os.UserHomeDir() // sem home, o erro vira "" e o aviso de skill fica desligado
	return MainEnv(args, stdin, stdout, stderr, Env{Update: update.Default(), Home: home})
}

type app struct {
	in       io.Reader
	rd       *bufio.Reader // leitor único sobre in (ver line)
	out, err io.Writer
	env      Env
	status   *status  // linha de progresso; nil fora do terminal
	secrets  []string // valores que nunca podem aparecer na saída
}

func MainEnv(args []string, stdin io.Reader, stdout, stderr io.Writer, env Env) int {
	if env.Width == nil {
		env.Width = func() int { return termWidth(stderr) }
	}
	a := &app{in: stdin, out: stdout, err: stderr, env: env.withDefaults()}
	if len(args) == 0 {
		printHelp(stderr)
		return 2
	}
	sigs := []os.Signal{os.Interrupt, syscall.SIGTERM}
	if !signal.Ignored(syscall.SIGHUP) { // com nohup o push deve sobreviver ao terminal
		sigs = append(sigs, syscall.SIGHUP)
		// fechar o terminal manda dois (o do shell e o do kernel): só o Ctrl-C repetido encerra na hora
		hup := make(chan os.Signal, 1)
		signal.Notify(hup, syscall.SIGHUP)
		defer signal.Stop(hup)
	}
	ctx, stop := signal.NotifyContext(context.Background(), sigs...)
	defer stop()
	go func() { <-ctx.Done(); stop() }() // 1º Ctrl-C cancela com calma; o 2º volta ao comportamento padrão do Go
	rest := args[1:]
	switch args[0] {
	case "init":
		return a.cmdInit(rest)
	case "validate":
		return a.cmdValidate(ctx, rest)
	case "plan":
		return a.cmdRun(ctx, "plan", rest)
	case "push":
		return a.cmdRun(ctx, "push", rest)
	case "pull":
		return a.cmdRun(ctx, "pull", rest)
	case "trust":
		return a.cmdTrust(rest)
	case "explain":
		return a.cmdExplain(rest)
	case "version", "--version", "-version", "-v": // -v só é --verbose depois de um comando
		return a.cmdVersion(ctx, rest)
	case "skill":
		return a.cmdSkill(ctx, rest)
	case "help", "-h", "--help":
		return a.cmdHelp(rest)
	}
	if strings.HasPrefix(args[0], "-") {
		return a.unknownCommand(append([]string{""}, args...), "opção desconhecida: "+args[0]+" (as opções vêm depois do comando)")
	}
	return a.unknownCommand(args, "comando desconhecido: "+args[0])
}

// global são as flags aceitas por todos os subcomandos.
type global struct {
	config        string
	json, verbose bool
}

func (g *global) bind(fs *flag.FlagSet) {
	for _, n := range []string{"c", "config"} {
		fs.StringVar(&g.config, n, "deployer.json", "`arquivo` de configuração")
	}
	fs.BoolVar(&g.json, "json", false, "saída em JSON")
	for _, n := range []string{"v", "verbose"} {
		fs.BoolVar(&g.verbose, n, false, "saída detalhada")
	}
}

func (o *opts) bindYes(fs *flag.FlagSet, usage string) {
	for _, n := range []string{"y", "yes"} {
		fs.BoolVar(&o.yes, n, false, usage)
	}
}

func (o *opts) bindTarget(fs *flag.FlagSet) {
	fs.StringVar(&o.tname, "target", "", "com projects, só os projetos que usam este `alvo`, e só nele")
}

// flagBinders é a única definição das flags de cada comando: os comandos e Commands usam a mesma.
var flagBinders = map[string]func(fs *flag.FlagSet, o *opts){
	"init": func(fs *flag.FlagSet, o *opts) {
		o.bind(fs)
		fs.BoolVar(&o.force, "force", false, "sobrescreve um arquivo existente")
	},
	"validate": func(fs *flag.FlagSet, o *opts) {
		o.bind(fs)
		fs.StringVar(&o.tname, "target", "", "`alvo` cujas variáveis de ambiente do push precisam existir")
	},
	"plan": func(fs *flag.FlagSet, o *opts) {
		o.bind(fs)
		o.bindTarget(fs)
	},
	"push": func(fs *flag.FlagSet, o *opts) {
		o.bind(fs)
		o.bindYes(fs, "não pergunta antes de aplicar")
		o.bindTarget(fs)
		fs.BoolVar(&o.mirror, "mirror", false, "apaga também o que não é do deployer")
		fs.BoolVar(&o.acceptNewHost, "accept-new-host", false, "grava a chave de um host SFTP desconhecido")
		fs.BoolVar(&o.dryRun, "dry-run", false, "só mostra o plano")
		fs.BoolVar(&o.forceUnlock, "force-unlock", false, "assume um lock existente")
		fs.BoolVar(&o.noHooks, "no-hooks", false, "não executa os hooks")
		fs.BoolVar(&o.allowEmpty, "allow-empty", false, "aceita uma origem sem arquivos, que apaga tudo no destino")
		fs.BoolVar(&o.forceDelete, "force-delete", false, "apaga os antigos mesmo se algum envio falhar")
	},
	"pull": func(fs *flag.FlagSet, o *opts) {
		o.bind(fs)
		fs.StringVar(&o.tname, "target", "", "com projects, de qual `alvo` do projeto trazer")
		o.bindYes(fs, "não pergunta antes de baixar")
		fs.BoolVar(&o.dryRun, "dry-run", false, "só mostra o plano")
		fs.BoolVar(&o.all, "all", false, "ignora latest e traz todos os arquivos")
		fs.BoolVar(&o.force, "force", false, "sobrescreve conflitos e arquivos diferentes daqui; exige a origem escrita")
		fs.BoolVar(&o.acceptNewHost, "accept-new-host", false, "grava a chave de um host SFTP desconhecido")
	},
	"trust": func(fs *flag.FlagSet, o *opts) { o.bind(fs) },
	"explain": func(fs *flag.FlagSet, o *opts) {
		o.bind(fs)
		fs.StringVar(&o.tname, "target", "", "`alvo` cujas regras somam às da raiz")
		fs.StringVar(&o.proj, "project", "", "com projects, o `projeto` cujas regras valem")
	},
	"version": func(fs *flag.FlagSet, o *opts) {
		o.bind(fs)
		fs.BoolVar(&o.check, "check", false, "consulta a última release")
	},
	"skill install": func(fs *flag.FlagSet, o *opts) {
		fs.StringVar(&o.dir, "dir", "", "`raiz` de skills onde gravar; sem ela, a do usuário")
		fs.BoolVar(&o.project, "project", false, "grava na pasta de skills do projeto atual")
		fs.BoolVar(&o.userWide, "global", false, "grava nas pastas do usuário, para todos os projetos")
		fs.Func("agent", "`nomes`: claude,codex,gemini,cursor,copilot,opencode,devin,antigravity", func(s string) error {
			o.agent, o.agentSet = s, true // vazio também é uma escolha, e errada
			return nil
		})
		o.bindYes(fs, "aceita os agentes detectados e não pergunta")
		fs.BoolVar(&o.noReference, "no-reference", false, "não mexe em CLAUDE.md, AGENTS.md e outros")
	},
	"skill update": func(*flag.FlagSet, *opts) {},
	"skill show":   func(*flag.FlagSet, *opts) {},
}

func bindFlags(cmd string, fs *flag.FlagSet, o *opts) { flagBinders[cmd](fs, o) }

// Commands lista cada comando e suas flags ("-c", "--json"), lidos das mesmas definições que os comandos usam.
// O teste da skill confere com isto o que o SKILL.md cita.
func Commands() map[string][]string {
	out := make(map[string][]string, len(flagBinders))
	for name, bind := range flagBinders {
		fs := flag.NewFlagSet(name, flag.ContinueOnError)
		bind(fs, &opts{})
		flags := []string{}
		fs.VisitAll(func(f *flag.Flag) {
			if len(f.Name) == 1 {
				flags = append(flags, "-"+f.Name)
			} else {
				flags = append(flags, "--"+f.Name)
			}
		})
		out[name] = flags
	}
	return out
}

func (a *app) newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard) // parseCmd escreve o erro e o help
	return fs
}

// parse aceita flags antes e depois dos argumentos posicionais (`plan prod --json`).
// shortcut: um "--" no meio não encerra as flags; trocar por parser próprio se algum arquivo começar com "-".
func parse(fs *flag.FlagSet, args []string) (pos []string, err error) {
	for {
		if err = fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return pos, nil
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

const anyArgs = math.MinInt

// parseCmd devolve (posicionais, código, continuar). Flag inválida é uso incorreto (2); -h não é erro.
// wantPos negativo quer dizer "ao menos -wantPos"; anyArgs não confere.
func (a *app) parseCmd(fs *flag.FlagSet, args []string, wantPos int) ([]string, int, bool) {
	pos, err := parse(fs, args)
	switch {
	case errors.Is(err, flag.ErrHelp):
		return nil, a.cmdHelp(strings.Fields(fs.Name())), false
	case err != nil:
		msg := flagMsg(err)
		fmt.Fprintf(a.err, "erro: %s\nveja: deployer %s --help\n", esc(msg), fs.Name())
		a.usageJSON(append([]string{fs.Name()}, args...), msg)
		return nil, 2, false
	case wantPos == anyArgs:
	case wantPos >= 0 && len(pos) != wantPos, len(pos) < -wantPos:
		want := fmt.Sprint(wantPos)
		if wantPos < 0 {
			want = fmt.Sprintf("ao menos %d", -wantPos)
		}
		msg := fmt.Sprintf("%s espera %s argumento(s), recebeu %d", fs.Name(), want, len(pos))
		if c, ok := findCommand(fs.Name()); ok {
			msg += "; uso: " + c.usage()
		}
		fmt.Fprintln(a.err, "erro: "+msg)
		a.usageJSON(append([]string{fs.Name()}, args...), msg)
		return nil, 2, false
	}
	return pos, 0, true
}

// usageJSON mantém a promessa de --json (um objeto em stdout) também para erro de uso.
// args[0] é o comando; a presença de --json é lida do texto porque o parse pode ter falhado antes dela.
func (a *app) usageJSON(args []string, msg string) {
	if !slices.ContainsFunc(args[1:], func(s string) bool {
		return s == "--json" || s == "-json" || strings.HasPrefix(s, "--json=") || strings.HasPrefix(s, "-json=")
	}) {
		return
	}
	rep := newReport(args[0], "")
	rep.Error = a.scrub(msg)
	a.writeJSON(rep)
}

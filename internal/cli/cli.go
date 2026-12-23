// Package cli liga os pacotes do deployer aos comandos init, validate, plan, push, pull, explain e version (design §7.1).
package cli

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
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
	"github.com/BrendownFerreira/deployer/skill"
)

// Env reúne o que os testes precisam trocar; campos nil recebem o valor real.
type Env struct {
	IsTTY  func() bool
	Getenv func(string) string
	Now    func() time.Time
	Update *update.Checker // nil = sem aviso de versão (nenhum acesso à rede)
	// SkillDir é a raiz de skills conferida pelo aviso de skill desatualizada e usada por
	// `skill install` sem --dir. Vazio = sem aviso (nenhuma leitura da pasta do usuário).
	SkillDir string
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
	dir, _ := skill.DefaultDir() // sem home, o erro vira "" e o aviso de skill fica desligado
	return MainEnv(args, stdin, stdout, stderr, Env{Update: update.Default(), SkillDir: dir})
}

type app struct {
	in       io.Reader
	rd       *bufio.Reader // leitor único sobre in (ver line)
	out, err io.Writer
	env      Env
	secrets  []string // valores que nunca podem aparecer na saída
}

const usage = `uso: deployer <comando> [opções]

comandos:
  init                 cria um deployer.json de exemplo (--force sobrescreve)
  validate             valida o deployer.json
  plan <alvo>          mostra o que seria enviado e apagado, sem alterar nada
  push <alvo>          aplica o plano (--yes --mirror --accept-new-host --dry-run --force-unlock --no-hooks --allow-empty --force-delete)
  pull <alvo> [origem[/caminho]...]  traz do servidor o que o alvo declara em pull (--dry-run --yes --all --force --accept-new-host)
  trust                confia no deployer.json (hooks, files, pull, ${VAR}); plan, push e pull pedem isso
  explain <caminho>    mostra exclusão e permissão final de um caminho (--target nome)
  version              mostra a versão (--check consulta a última release)
  skill install        instala a skill para agentes (--dir <raiz> ou --project)
  skill show           imprime a skill

opções globais: -c/--config <arquivo> (padrão deployer.json), --json, -v/--verbose
códigos de saída: 0 ok, 1 erro, 2 configuração ou uso, 3 alvo em uso
`

func MainEnv(args []string, stdin io.Reader, stdout, stderr io.Writer, env Env) int {
	a := &app{in: stdin, out: stdout, err: stderr, env: env.withDefaults()}
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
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
	case "version":
		return a.cmdVersion(ctx, rest)
	case "skill":
		return a.cmdSkill(rest)
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return 0
	}
	fmt.Fprintf(stderr, "comando desconhecido %q\n%s", args[0], usage)
	a.usageJSON(args, "comando desconhecido: "+args[0])
	return 2
}

// global são as flags aceitas por todos os subcomandos.
type global struct {
	config        string
	json, verbose bool
}

func (g *global) bind(fs *flag.FlagSet) {
	for _, n := range []string{"c", "config"} {
		fs.StringVar(&g.config, n, "deployer.json", "arquivo de configuração")
	}
	fs.BoolVar(&g.json, "json", false, "saída em JSON")
	for _, n := range []string{"v", "verbose"} {
		fs.BoolVar(&g.verbose, n, false, "saída detalhada")
	}
}

// flagBinders é a única definição das flags de cada comando: os comandos e Commands usam a mesma.
var flagBinders = map[string]func(fs *flag.FlagSet, o *opts){
	"init": func(fs *flag.FlagSet, o *opts) {
		o.bind(fs)
		fs.BoolVar(&o.force, "force", false, "sobrescreve um arquivo existente")
	},
	"validate": func(fs *flag.FlagSet, o *opts) {
		o.bind(fs)
		fs.StringVar(&o.tname, "target", "", "alvo cujas variáveis de ambiente do push precisam existir")
	},
	"plan": func(fs *flag.FlagSet, o *opts) { o.bind(fs) },
	"push": func(fs *flag.FlagSet, o *opts) {
		o.bind(fs)
		fs.BoolVar(&o.yes, "yes", false, "não pergunta antes de aplicar")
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
		fs.BoolVar(&o.yes, "yes", false, "não pergunta antes de baixar")
		fs.BoolVar(&o.dryRun, "dry-run", false, "só mostra o plano")
		fs.BoolVar(&o.all, "all", false, "ignora latest e traz todos os arquivos")
		fs.BoolVar(&o.force, "force", false, "sobrescreve os conflitos do plano e os arquivos a comparar que forem diferentes; exige a origem escrita")
		fs.BoolVar(&o.acceptNewHost, "accept-new-host", false, "grava a chave de um host SFTP desconhecido")
	},
	"trust": func(fs *flag.FlagSet, o *opts) { o.bind(fs) },
	"explain": func(fs *flag.FlagSet, o *opts) {
		o.bind(fs)
		fs.StringVar(&o.tname, "target", "", "alvo cujas regras somam às da raiz")
	},
	"version": func(fs *flag.FlagSet, o *opts) {
		o.bind(fs)
		fs.BoolVar(&o.check, "check", false, "consulta a última release")
	},
	"skill install": func(fs *flag.FlagSet, o *opts) {
		fs.StringVar(&o.dir, "dir", "", "raiz de skills onde gravar (padrão: a do usuário)")
		fs.BoolVar(&o.project, "project", false, "grava na pasta de skills do projeto atual")
	},
	"skill show": func(*flag.FlagSet, *opts) {},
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
	fs.SetOutput(a.err)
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

// parseCmd devolve (posicionais, código, continuar). Flag inválida é uso incorreto (2); -h não é erro.
// wantPos negativo quer dizer "ao menos -wantPos".
func (a *app) parseCmd(fs *flag.FlagSet, args []string, wantPos int) ([]string, int, bool) {
	pos, err := parse(fs, args)
	switch {
	case errors.Is(err, flag.ErrHelp):
		return nil, 0, false
	case err != nil:
		a.usageJSON(append([]string{fs.Name()}, args...), err.Error())
		return nil, 2, false
	case wantPos >= 0 && len(pos) != wantPos, len(pos) < -wantPos:
		want := fmt.Sprint(wantPos)
		if wantPos < 0 {
			want = fmt.Sprintf("ao menos %d", -wantPos)
		}
		msg := fmt.Sprintf("%s espera %s argumento(s), recebeu %d", fs.Name(), want, len(pos))
		if fs.Name() == "pull" {
			msg += "; uso: deployer pull <alvo> [origem...]"
		}
		fmt.Fprintln(a.err, msg)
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

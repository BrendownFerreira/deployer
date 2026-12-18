// Package cli liga os pacotes do deployer aos comandos init, validate, plan, push, explain e version (design §7.1).
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"time"

	"github.com/Br3n0k/deployer/internal/update"
)

// Env reúne o que os testes precisam trocar; campos nil recebem o valor real.
type Env struct {
	IsTTY  func() bool
	Getenv func(string) string
	Now    func() time.Time
	Update *update.Checker // nil = sem aviso de versão (nenhum acesso à rede)
}

func (e Env) withDefaults() Env {
	if e.IsTTY == nil {
		e.IsTTY = stdinIsTTY
	}
	if e.Getenv == nil {
		e.Getenv = os.Getenv
	}
	if e.Now == nil {
		e.Now = time.Now
	}
	return e
}

func stdinIsTTY() bool {
	fi, err := os.Stdin.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

func Main(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	return MainEnv(args, stdin, stdout, stderr, Env{Update: update.Default()})
}

type app struct {
	in       io.Reader
	out, err io.Writer
	env      Env
	secrets  []string // valores que nunca podem aparecer na saída
}

const usage = `uso: deployer <comando> [opções]

comandos:
  init                 cria um deployer.json de exemplo (--force sobrescreve)
  validate             valida o deployer.json
  plan <alvo>          mostra o que seria enviado e apagado, sem alterar nada
  push <alvo>          aplica o plano (--yes --mirror --accept-new-host --dry-run --force-unlock)
  explain <caminho>    mostra exclusão e permissão final de um caminho (--target nome)
  version              mostra a versão (--check consulta a última release)

opções globais: -c/--config <arquivo> (padrão deployer.json), --json, -v/--verbose
códigos de saída: 0 ok, 1 erro, 2 configuração ou uso, 3 alvo em uso
`

func MainEnv(args []string, stdin io.Reader, stdout, stderr io.Writer, env Env) int {
	a := &app{in: stdin, out: stdout, err: stderr, env: env.withDefaults()}
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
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
	case "explain":
		return a.cmdExplain(rest)
	case "version":
		return a.cmdVersion(ctx, rest)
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
func (a *app) parseCmd(fs *flag.FlagSet, args []string, wantPos int) ([]string, int, bool) {
	pos, err := parse(fs, args)
	switch {
	case errors.Is(err, flag.ErrHelp):
		return nil, 0, false
	case err != nil:
		a.usageJSON(append([]string{fs.Name()}, args...), err.Error())
		return nil, 2, false
	case len(pos) != wantPos:
		msg := fmt.Sprintf("%s espera %d argumento(s), recebeu %d", fs.Name(), wantPos, len(pos))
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

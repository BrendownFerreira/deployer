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
	"time"
)

// Env reúne o que os testes precisam trocar; campos nil recebem o valor real.
type Env struct {
	IsTTY  func() bool
	Getenv func(string) string
	Now    func() time.Time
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
	return MainEnv(args, stdin, stdout, stderr, Env{})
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
  version              mostra a versão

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
		return a.cmdVersion(rest)
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return 0
	}
	fmt.Fprintf(stderr, "comando desconhecido %q\n%s", args[0], usage)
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
		return nil, 2, false
	case len(pos) != wantPos:
		fmt.Fprintf(a.err, "%s espera %d argumento(s), recebeu %d\n", fs.Name(), wantPos, len(pos))
		return nil, 2, false
	}
	return pos, 0, true
}

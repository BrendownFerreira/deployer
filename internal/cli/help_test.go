package cli

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/BrendownFerreira/deployer/internal/buildinfo"
)

func TestVersionFlags(t *testing.T) {
	for _, arg := range []string{"version", "--version", "-version", "-v"} {
		if code, out, errs := run(t, false, arg); code != 0 || out != buildinfo.String()+"\n" || errs != "" {
			t.Errorf("%s: código %d %q %q", arg, code, out, errs)
		}
	}
}

// O help geral cita todo comando, e o de cada comando cita todas as suas opções; os dois cabem no terminal.
func TestHelpCoversEveryCommandAndFlag(t *testing.T) {
	_, general, _ := run(t, false, "help")
	for name, flags := range Commands() {
		if !strings.Contains(general, "\n  "+name+" ") {
			t.Errorf("o help geral não cita %q", name)
		}
		args := strings.Fields(name)
		code, out, errs := run(t, false, append(args, "--help")...)
		if code != 0 || errs != "" || !strings.HasPrefix(out, "deployer "+name) {
			t.Fatalf("%s --help: código %d %q %q", name, code, out, errs)
		}
		if _, same, _ := run(t, false, append([]string{"help"}, args...)...); same != out {
			t.Errorf("help %s é diferente de %s --help", name, name)
		}
		for _, f := range flags {
			if !strings.Contains(out, " "+f+" ") && !strings.Contains(out, " "+f+",") {
				t.Errorf("%s --help não cita %s:\n%s", name, f, out)
			}
		}
		checkWidth(t, out)
	}
	for _, a := range []string{"--help", "-h"} {
		if code, out, _ := run(t, false, a); code != 0 || out != general {
			t.Errorf("%s: código %d", a, code)
		}
	}
	checkWidth(t, general)
}

func checkWidth(t *testing.T, s string) {
	t.Helper()
	for l := range strings.Lines(s) {
		if n := utf8.RuneCountInString(l); n > 101 {
			t.Errorf("linha com %d colunas: %s", n, l)
		}
	}
}

func TestSkillHelp(t *testing.T) {
	for _, args := range [][]string{{"skill", "--help"}, {"skill", "-h"}, {"help", "skill"}} {
		if code, out, errs := run(t, false, args...); code != 0 || errs != "" || !strings.Contains(out, "skill install") || !strings.Contains(out, "skill show") {
			t.Errorf("%v: código %d %q %q", args, code, out, errs)
		}
	}
}

// Erro de uso é curto e diz onde está a ajuda, sem despejar o help inteiro.
func TestUsageErrorsAreShort(t *testing.T) {
	for want, args := range map[string][]string{
		"erro: comando desconhecido: validat\nveja os comandos: deployer help\n":                                {"validat"},
		"erro: comando desconhecido: a\\x1b[2K\nveja os comandos: deployer help\n":                              {"a\x1b[2K"},
		"erro: opção desconhecida: --json (as opções vêm depois do comando)\nveja os comandos: deployer help\n": {"--json", "plan", "x"},
		"erro: opção desconhecida: -nada\nveja: deployer validate --help\n":                                     {"validate", "--nada"},
		"erro: falta o valor da opção: -config\nveja: deployer validate --help\n":                               {"validate", "--config"},
		"erro: plan espera 1 argumento(s), recebeu 0; uso: deployer plan <alvo>\n":                              {"plan"},
	} {
		if code, out, errs := run(t, false, args...); code != 2 || errs != want || strings.Contains(strings.Join(args, " "), "json") != (out != "") {
			t.Errorf("%v: código %d %q\n%q\nqueria\n%q", args, code, out, errs, want)
		}
	}
	if code, _, errs := run(t, false, "help", "nada"); code != 2 || errs != "erro: comando desconhecido: nada\nveja os comandos: deployer help\n" {
		t.Errorf("help nada: código %d %q", code, errs)
	}
}

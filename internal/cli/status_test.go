package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// screen aplica \r como um terminal e devolve o que fica na tela.
func screen(s string) string {
	var lines []string
	cur, col := []rune{}, 0
	for _, r := range s {
		switch r {
		case '\r':
			col = 0
		case '\n':
			lines, cur, col = append(lines, strings.TrimRight(string(cur), " ")), nil, 0
		default:
			if col < len(cur) {
				cur[col] = r
			} else {
				cur = append(cur, r)
			}
			col++
		}
	}
	return strings.Join(append(lines, strings.TrimRight(string(cur), " ")), "\n")
}

func runWidth(width int, stdin string, args ...string) (int, string) {
	var both bytes.Buffer // stdout e stderr no mesmo terminal
	env := Env{IsTTY: func() bool { return true }, Getenv: os.Getenv, Now: time.Now, Width: func() int { return width }}
	code := MainEnv(args, strings.NewReader(stdin), &both, &both, env)
	return code, both.String()
}

func TestStatusLineOnlyOnTerminal(t *testing.T) {
	f := setup(t, nil)
	write(t, filepath.Join(f.src, "sub", strings.Repeat("n", 90)+".txt"), "x")
	write(t, filepath.Join(filepath.FromSlash(f.dst), "velho.txt"), "x")
	code, raw := runWidth(50, "", "push", "local", "-y", "-c", f.cfg)
	if code != 0 {
		t.Fatalf("código %d: %s", code, raw)
	}
	for _, want := range []string{"\rLendo os arquivos do projeto", "\rConectando em local", "\rLendo o destino", "\rCriando pastas", "\rEnviando "} {
		if !strings.Contains(raw, want) {
			t.Errorf("faltou %q em %q", want, raw)
		}
	}
	for _, l := range strings.FieldsFunc(raw, func(r rune) bool { return r == '\r' || r == '\n' }) {
		if strings.HasPrefix(l, "Enviando ") && len([]rune(l)) > 49 {
			t.Errorf("linha de progresso passa da largura do terminal: %q", l)
		}
	}
	got := screen(raw)
	for _, bad := range []string{"Lendo", "Conectando", "Criando", "Enviando"} {
		if strings.Contains(got, bad) {
			t.Errorf("o progresso ficou na tela:\n%s", got)
		}
	}
	if !strings.Contains(got, "\nConcluído: 2 enviados") {
		t.Errorf("tela:\n%s", got)
	}
}

func TestNoStatusOutsideTerminalOrWithJSON(t *testing.T) {
	f := setup(t, nil)
	for name, c := range map[string]struct {
		width int
		args  []string
	}{"sem terminal": {0, nil}, "--json": {80, []string{"--json"}}} {
		if code, raw := runWidth(c.width, "", append([]string{"push", "local", "--yes", "-c", f.cfg}, c.args...)...); code != 0 || strings.Contains(raw, "\r") {
			t.Errorf("%s: código %d, %q", name, code, raw)
		}
	}
}

// O aviso, a pergunta e o erro começam em linha limpa, também quando o destino falha no meio.
func TestStatusClearedBeforeQuestionAndError(t *testing.T) {
	f := setup(t, nil)
	_, raw := runWidth(80, "n\n", "push", "local", "-c", f.cfg)
	if got := screen(raw); !strings.Contains(got, "\nAplicar? [s/N] ") || strings.Contains(got, "Lendo") {
		t.Errorf("tela:\n%s", got)
	}
	if err := os.WriteFile(filepath.FromSlash(f.dst), []byte("x"), 0o644); err != nil { // path é um arquivo
		t.Fatal(err)
	}
	code, raw := runWidth(80, "", "push", "local", "-y", "-c", f.cfg)
	if got := screen(raw); code == 0 || strings.Contains(got, "Lendo") || strings.Contains(got, "Enviando") {
		t.Errorf("código %d, tela:\n%s", code, got)
	}
}

func TestSendingText(t *testing.T) {
	s := sending{files: 4, bytes: 1000}
	for _, c := range []struct {
		n    int64
		done bool
		want string
	}{
		{0, false, "Enviando 0% (0 de 4 arquivos, 0 B de 1000 B)"},
		{255, false, "Enviando 25% (0 de 4 arquivos, 255 B de 1000 B)"},
		{745, true, "Enviando 99% (1 de 4 arquivos, 1000 B de 1000 B)"},  // 100% só quando acaba
		{-500, false, "Enviando 50% (1 de 4 arquivos, 500 B de 1000 B)"}, // reenvio: volta
		{500, true, "Enviando 99% (2 de 4 arquivos, 1000 B de 1000 B)"},
		{0, true, "Enviando 99% (3 de 4 arquivos, 1000 B de 1000 B)"},
		{0, true, "Enviando 100% (4 de 4 arquivos, 1000 B de 1000 B)"},
	} {
		s.add(c.n, c.done)
		if got := s.String(); got != c.want {
			t.Errorf("%q, queria %q", got, c.want)
		}
	}
	z := sending{files: 2} // só arquivos vazios: não divide por zero
	z.add(0, true)
	if got := z.String(); got != "Enviando 50% (1 de 2 arquivos, 0 B de 0 B)" {
		t.Error(got)
	}
}

func TestShortYes(t *testing.T) {
	f := setup(t, nil)
	if code, _, errs := run(t, false, "push", "local", "-y", "-c", f.cfg); code != 0 {
		t.Fatalf("push -y: %d %s", code, errs)
	}
	for _, cmd := range []string{"push", "pull"} {
		if _, out, _ := run(t, false, "help", cmd); !strings.Contains(out, "-y, --yes") {
			t.Errorf("help %s sem -y:\n%s", cmd, out)
		}
	}
}

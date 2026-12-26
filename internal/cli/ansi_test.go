package cli

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"

	"github.com/BrendownFerreira/deployer/internal/hooks"
)

// Cor e tabulação de um build saem limpas; o que sobra de controle continua visível, sem agir no terminal.
func TestHookOutputWithoutColorCodes(t *testing.T) {
	const raw = "\x1b[33maviso\x1b[39m\n\n\x1b[1;32m✓ built\x1b[0m in 1s\r\na\tb\n10%\r50%\r100%\n" +
		"\x1b]8;;http://x\x1b\\link\x1b]8;;\x1b\\ \x1b]0;titulo\x07fim\nse\x1b[31mgredo\n\x1b[2K\x1b[1Aoi\x1b7\x07\u202e\n"
	const want = "aviso\n\n✓ built in 1s\na\tb\n10%\n50%\n100%\nlink fim\n***\noi" + `\x1b7\x07\u202e` + "\n"
	ex := func(_ context.Context, _ string, out, _ io.Writer) (int, error) {
		for i := range len(raw) { // um byte por vez: o código de cor pode chegar partido
			_, _ = out.Write([]byte{raw[i]})
		}
		return 0, nil
	}
	var errb bytes.Buffer
	a := &app{out: io.Discard, err: &errb, secrets: []string{"segredo"}}
	if _, err := a.runHooks(t.Context(), hooks.Exec(ex), false, "local", "before", []string{"c"}, []string{"c"}); err != nil {
		t.Fatal(err)
	}
	if got := errb.String(); got != "> [local] c\n"+want {
		t.Errorf("saída:\n%q\nqueria:\n%q", got, "> [local] c\n"+want)
	}
	res, err := a.runHooks(t.Context(), hooks.Exec(ex), true, "local", "before", []string{"c"}, []string{"c"})
	if err != nil || strings.Contains(res[0].Output, "\x1b[") || !strings.HasPrefix(res[0].Output, "aviso\n") || strings.Contains(res[0].Output, "segredo") {
		t.Errorf("--json: %q, %v", res[0].Output, err)
	}
}

// Sem Enter (Ctrl-C, fim da entrada) o erro não pode sair grudado na pergunta.
func TestPromptWithoutEnterEndsLine(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	pr, pw := io.Pipe()
	defer pw.Close()
	for name, c := range map[string]struct {
		ctx context.Context
		in  io.Reader
		out string
	}{"ctrl-c": {ctx, pr, "\n"}, "fim": {t.Context(), strings.NewReader(""), "\n"}, "enter": {t.Context(), strings.NewReader("n\n"), ""}} {
		var out bytes.Buffer
		a := &app{in: c.in, out: &out}
		a.line(c.ctx)
		if out.String() != c.out {
			t.Errorf("%s: %q", name, out.String())
		}
	}
}

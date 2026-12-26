package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Pasta de build que falta: sem pedir confiança, e com uma mensagem que diz o que fazer.
func TestMissingSourceSaysSo(t *testing.T) {
	p := filepath.Join(t.TempDir(), "deployer.json")
	if err := os.WriteFile(p, []byte(`{"source":"dist","targets":{"a":{"type":"sftp","host":"127.0.0.1","port":1,"user":"u","path":"/p"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errs := run(t, false, "plan", "a", "-c", p)
	if code != 1 || !strings.Contains(errs, "a pasta de source não existe (se ela vem de um build, rode-o antes): ") || strings.Contains(errs, "confi") {
		t.Fatalf("código %d: %s", code, errs)
	}
}

// Erros comuns do config saem em português e dizem o que está errado.
func TestConfigErrorsArePortuguese(t *testing.T) {
	for name, c := range map[string]struct{ target, extra, want string }{
		"hook remoto em ftp":      {`"type":"ftp","host":"h","user":"u","path":"/p","hooks":{"remote":{"after":["x"]}}`, ``, `at '/targets/a/hooks/remote': só vale em alvo sftp`},
		"defaults não octal":      {`"type":"local","path":"../d"`, `"permissions":{"defaults":{"file":"g+w"}},`, `defaults só aceita modo octal, como "0644": modo octal inválido "g+w"`},
		"negação em permissions":  {`"type":"local","path":"../d"`, `"permissions":{"rules":{"!x":"0644"}},`, `regra "!x": permissions não aceita "!"`},
		"padrão vazio em exclude": {`"type":"local","path":"../d"`, `"exclude":["/"],`, `padrão inválido #0 "/": vazio`},
		"padrão ruim em exclude":  {`"type":"local","path":"../d"`, `"exclude":["["],`, `padrão inválido #0 "["`},
	} {
		p := filepath.Join(t.TempDir(), "deployer.json")
		if err := os.WriteFile(p, []byte(`{`+c.extra+`"targets":{"a":{`+c.target+`}}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		code, _, errs := run(t, false, "validate", "-c", p)
		if code != 2 || !strings.Contains(errs, c.want) {
			t.Errorf("%s: código %d, quer %q em: %s", name, code, c.want, errs)
		}
	}
}

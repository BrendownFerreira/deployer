package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Os arquivos de segredo de qualquer alvo moram às vezes no projeto: nenhum sobe, nem com "!" no exclude.
func TestSecretFilesNeverSent(t *testing.T) {
	f := setup(t, func(cfg, tg map[string]any) {
		cfg["exclude"] = []string{"!*.txt"}
		cfg["targets"].(map[string]any)["vps"] = obj{"type": "sftp", "host": "h", "user": "u", "path": "/p",
			"key_file": "id.txt", "passphrase_file": "frase.txt", "password_file": "conf/senha.txt"}
	})
	for _, n := range []string{"id.txt", "frase.txt", "conf/senha.txt", "conf/b.txt"} {
		write(t, filepath.Join(f.src, filepath.FromSlash(n)), "x")
	}
	trustCfg(t, f.cfg)
	if code, out, errs := run(t, false, "push", "local", "--yes", "-c", f.cfg); code != 0 {
		t.Fatalf("código %d: %s %s", code, out, errs)
	}
	if _, err := os.Stat(filepath.Join(f.dst, "conf", "b.txt")); err != nil {
		t.Error(err)
	}
	for _, n := range []string{"id.txt", "frase.txt", "conf/senha.txt"} {
		if _, err := os.Stat(filepath.Join(f.dst, filepath.FromSlash(n))); err == nil {
			t.Errorf("%s foi enviado", n)
		}
	}
}

// O hook que grava o arquivo da senha roda antes do login: o que ele gravou também sai mascarado.
func TestSecretWrittenByHookIsMasked(t *testing.T) {
	f := setup(t, func(cfg, tg map[string]any) {
		tg["password_file"] = "senha.txt"
		tg["hooks"] = obj{"local": obj{"before": []string{"sort lida.txt > senha.txt"}, "after": []string{"sort senha.txt"}}}
	})
	write(t, filepath.Join(f.src, "lida.txt"), "vazou-s3nha\n")
	trustCfg(t, f.cfg)
	code, out, errs := run(t, false, "push", "local", "--yes", "-c", f.cfg)
	if code != 0 || !strings.Contains(out+errs, "***") || strings.Contains(out+errs, "vazou-s3nha") {
		t.Fatalf("código %d: %s\n%s", code, out, errs)
	}
}

// A senha escrita no config, ou no arquivo dela, sai mascarada.
func TestSecretIsMasked(t *testing.T) {
	for name, field := range map[string]string{"texto": "password", "arquivo": "password_file"} {
		t.Run(name, func(t *testing.T) {
			f := setup(t, func(cfg, tg map[string]any) {
				tg["type"], tg["host"], tg["user"], tg["path"], tg["port"] = "sftp", "127.0.0.1", "u", "/p", 1
				tg[field] = "vazou-s3nha"
				if field == "password_file" {
					tg[field] = "senha.txt"
				}
				tg["hooks"] = obj{"local": obj{"before": []string{"sort lida.txt"}}}
			})
			write(t, filepath.Join(f.src, "senha.txt"), "vazou-s3nha\n")
			write(t, filepath.Join(f.src, "lida.txt"), "vazou-s3nha\n")
			trustCfg(t, f.cfg)
			_, out, errs := run(t, false, "push", "local", "--yes", "--json", "-c", f.cfg)
			if !strings.Contains(out+errs, "***") || strings.Contains(out+errs, "vazou-s3nha") {
				t.Fatalf("%s\n%s", out, errs)
			}
		})
	}
}

// A confiança mostra qual arquivo vai como senha, e nunca o valor escrito no config.
func TestTrustShowsSecretFiles(t *testing.T) {
	f := setup(t, func(cfg, tg map[string]any) {
		tg["type"], tg["host"], tg["user"], tg["path"] = "sftp", "h", "u", "/p"
		tg["password_file"], tg["passphrase"] = "~/.ssh/segredo", "vazou-frase"
	})
	code, out, errs := run(t, false, "trust", "-c", f.cfg)
	if code != 0 || !strings.Contains(out, "password_file: ~/.ssh/segredo") || strings.Contains(out+errs, "vazou-frase") {
		t.Fatalf("código %d: %s %s", code, out, errs)
	}
}

// A chave dentro do projeto não sobe, escrita com "~" ou no campo antigo, que parte da pasta do comando.
func TestKeyInsideSourceNeverSent(t *testing.T) {
	for name, c := range map[string][2]string{"key_file com ~": {"key_file", "~/id.txt"}, "key com ~": {"key", "~/id.txt"}, "key relativa": {"key", "id.txt"}} {
		t.Run(name, func(t *testing.T) {
			f := setup(t, func(cfg, tg map[string]any) {
				cfg["targets"].(map[string]any)["vps"] = obj{"type": "sftp", "host": "h", "user": "u", "path": "/p", c[0]: c[1]}
			})
			write(t, filepath.Join(f.src, "id.txt"), "x")
			write(t, filepath.Join(f.src, "b.txt"), "b")
			trustCfg(t, f.cfg)
			t.Setenv("HOME", f.src)
			t.Setenv("USERPROFILE", f.src)
			t.Chdir(f.src)
			if code, out, errs := run(t, false, "push", "local", "--yes", "-c", f.cfg); code != 0 {
				t.Fatalf("código %d: %s %s", code, out, errs)
			}
			if _, err := os.Stat(filepath.Join(f.dst, "b.txt")); err != nil {
				t.Error(err)
			}
			if _, err := os.Stat(filepath.Join(f.dst, "id.txt")); err == nil {
				t.Error("a chave foi enviada")
			}
		})
	}
}

// O filtro é por linha: cada linha de uma frase com várias também é mascarada.
func TestMultilineSecretIsMasked(t *testing.T) {
	f := setup(t, func(cfg, tg map[string]any) {
		tg["passphrase"] = "vazou-linha1\nvazou-linha2"
		tg["hooks"] = obj{"local": obj{"before": []string{"sort lida.txt"}}}
	})
	write(t, filepath.Join(f.src, "lida.txt"), "vazou-linha1\nvazou-linha2\n")
	trustCfg(t, f.cfg)
	code, out, errs := run(t, false, "push", "local", "--yes", "-c", f.cfg)
	if code != 0 || !strings.Contains(out+errs, "***") || strings.Contains(out+errs, "vazou-linha") {
		t.Fatalf("código %d: %s\n%s", code, out, errs)
	}
}

// Sem projects, a variável que falta no caminho de um segredo de outro alvo também recusa o push. key e files já
// eram assim em versões publicadas: key só avisa e files segue como era.
func TestMissingVariableInOtherTargetSecret(t *testing.T) {
	for name, c := range map[string]struct {
		field, val string
		code       int
		warn       bool
	}{
		"key_file":        {"key_file", "${DEPLOYER_TESTE_AUSENTE}/id", 2, false},
		"password_file":   {"password_file", "${DEPLOYER_TESTE_AUSENTE}/id", 2, false},
		"passphrase_file": {"passphrase_file", "${DEPLOYER_TESTE_AUSENTE}/id", 2, false},
		"key":             {"key", "${DEPLOYER_TESTE_AUSENTE}/id", 0, true},
		"key fora":        {"key", "~/.ssh/${DEPLOYER_TESTE_AUSENTE}", 0, false},
		"files":           {"files", "${DEPLOYER_TESTE_AUSENTE}/id", 0, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t, func(cfg, tg map[string]any) {
				var v any = c.val
				if c.field == "files" {
					v = obj{".env": c.val}
				}
				cfg["targets"].(map[string]any)["vps"] = obj{"type": "sftp", "host": "h", "user": "u", "path": "/p", c.field: v}
			})
			write(t, filepath.Join(f.src, "chaves", "id"), "x")
			t.Chdir(f.src)
			code, out, errs := run(t, false, "push", "local", "--yes", "--json", "-c", f.cfg)
			if code != c.code {
				t.Fatalf("saída %d, queria %d: %s", code, c.code, errs)
			}
			_, sent := os.Stat(filepath.Join(f.dst, "a.txt"))
			if (sent == nil) != (c.code == 0) {
				t.Errorf("envio: %v", sent)
			}
			if c.code == 2 && !strings.Contains(errs, `alvo "vps": `+c.field+`: "${DEPLOYER_TESTE_AUSENTE}/id"`) {
				t.Errorf("erro: %s", errs)
			}
			warned := false
			for _, w := range jsonOf(t, out)["warnings"].([]any) {
				warned = warned || strings.Contains(w.(string), `alvo "vps"`) && strings.Contains(w.(string), "DEPLOYER_TESTE_AUSENTE") && strings.Contains(w.(string), "pode subir")
			}
			if warned != c.warn {
				t.Errorf("aviso: %v %s", warned, out)
			}
		})
	}
}

// Com projects, a variável que só o env_file do projeto dá vale: o alvo da raiz só conta se nenhum projeto o usa.
func TestProjectEnvFileSatisfiesTargetSecret(t *testing.T) {
	for name, c := range map[string]struct {
		unused bool
		code   int
	}{"só os usados": {false, 0}, "alvo sem projeto": {true, 2}} {
		t.Run(name, func(t *testing.T) {
			x := multiFx(t, func(p map[string]obj, targets map[string]any) {
				targets["s"].(map[string]any)["key_file"] = "../a/${DEPLOYER_TESTE_K}/id"
				for n := range p {
					p[n]["env_file"] = ".env.p"
				}
				if c.unused {
					targets["solto"] = obj{"type": "sftp", "host": "h", "user": "u", "path": "/p", "key_file": "../a/${DEPLOYER_TESTE_AUSENTE}/id"}
				}
			})
			for _, n := range []string{"a", "b", "c"} {
				write(t, filepath.Join(x.root, n, ".env.p"), "DEPLOYER_TESTE_K=chaves\n")
			}
			trustCfg(t, x.cfg)
			for _, cmd := range [][]string{{"plan"}, {"push", "--yes"}} {
				code, _, errs := runHk(t, x.env, append(cmd, "-c", x.cfg)...)
				if code != c.code || c.code == 2 && !strings.Contains(errs, `alvo "solto"`) {
					t.Errorf("%v: %d %s", cmd, code, errs)
				}
			}
		})
	}
}

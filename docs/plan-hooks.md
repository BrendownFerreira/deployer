# Hooks, `files` e `${VAR}` — Plano de implementação

> Para quem executa: as tarefas vão na ordem, e os passos usam `- [ ]`.

**Goal:** `deployer push` roda comandos locais e remotos antes e depois do envio, envia arquivos por ambiente de fora de `source` e expande `${VAR}` no `deployer.json`.

**Architecture:** a expansão e a validação novas ficam em `internal/config`. A execução de comandos fica num pacote novo, `internal/hooks`, sobre uma interface opcional do transporte (`transport.Runner`, implementada só pelo SFTP). `files` reaproveita o motor atual: cada destino vira uma entrada local a mais na varredura, com a origem apontada para outro arquivo, e o plano e o envio seguem como hoje. Só três pontos mudam: o `owned` do plano, o manifesto e a origem do upload. A orquestração fica em `internal/cli/run.go`.

**Tech Stack:** Go 1.27, `golang.org/x/crypto/ssh` (sessão `exec`), `github.com/pkg/sftp` (servidor de teste), `santhosh-tekuri/jsonschema` (schema).

**Spec:** [docs/design-hooks.md](design-hooks.md) (aprovado em 2026-12-18). Complementa [docs/design.md](design.md).

**Conferido em:** 6042850 docs: desenho de hooks, files e ${VAR}

## Global Constraints

- Sem dependência nova no `go.mod`.
- Commits sem linha `Co-Authored-By` nem menção a ferramenta de IA como autora (regra do dono).
- `go vet ./...` e `go test ./...` passam no Windows, que é onde se executa; o CI cobre Linux e macOS.
- Fim de linha: o checkout tem 0 arquivos `w/crlf` (`git ls-files --eol | grep -c w/crlf` → `0`). Arquivo novo vai com LF.
- Mensagens ao usuário em português, como as de hoje. Código de saída: hook que falha = 1; config inválida, variável não definida, origem de `files` ausente = 2 (`config.ErrConfig`).
- `--json` continua `"format": 1`; os campos novos são adições. Listas nunca `null` (use `nz`).
- **Nunca na saída** (stdout, stderr, `--json`, `deploys.log`, mensagem de erro): o conteúdo de um arquivo de `files`, o caminho local de origem de `files`, e o valor de um `${VAR}` usado em hook.
- Comandos aparecem crus (com `${VAR}` sem expandir) no `plan`, na pergunta, no `--json` e nas linhas `> [local]` / `> [remoto]`.
- Ordem do `push`: config+expansão → `hooks.local.before` → scan → conectar/lock/listar → plano → pergunta → `hooks.remote.before` → envio → manifesto → `hooks.remote.after` → `hooks.local.after` → linha do log.

### Por onde mais este dado aparece

| Dado | Onde nasce | Saídas possíveis | Regra |
|---|---|---|---|
| origem local de `files` | `Target.Files` (valor) | erro de `os.Open`/`Stat` (`*fs.PathError` traz o caminho), `explain`, `--json` | nunca sai: erros reescritos como `arquivo de files para "<destino>": <motivo>` (teste `TestFilesSourceNeverPrinted`) |
| conteúdo de `files` | arquivo local | nenhuma hoje (o deployer não imprime conteúdo) | teste com marcador procura em stdout, stderr e JSON (`TestFilesSourceNeverPrinted`) |
| valor de `${VAR}` em hook | `Target.HookSecrets` | linhas `> [...]`, saída do comando, `result.hooks`, erro do hook | o display é o comando cru; a saída passa por `a.scrub` com `HookSecrets` (teste `TestHookSecretScrubbed`) |

## Review Focus

1. **Plano vazio com hooks** — `push` sem mudanças, mas com `hooks.remote.after`, precisa perguntar e rodar os hooks, não sair em "Nada a fazer." (`TestHooksRunOnEmptyPlan`).
2. **`.env` já no servidor e fora do manifesto** — é sobrescrito e aparece em `untracked_overwritten` (`TestFilesOverwritesUntrackedWithWarning`).
3. **Entrada removida de `files`, com `--mirror`** — o arquivo no destino fica (`TestFilesNeverDeletedEvenWithMirror`).
4. **Caminho do alvo com espaço e aspas simples** no `cd` remoto (`TestRemoteCdQuotesPath`).
5. **`$HOME` e `$${X}` em comando** — chegam intactos ao shell, e `${X}` é expandido (`TestExpandForms`).

---

### Task 1: Schema e tipos de `hooks` e `files`

**Files:**
- Modify: `schema/deployer.schema.json`
- Modify: `internal/config/config.go`
- Test: `internal/config/config_test.go`

**Interfaces:**
- Produces:
  - `type HookList struct { Before []string \`json:"before"\`; After []string \`json:"after"\` }`
  - `type Hooks struct { Local HookList \`json:"local"\`; Remote HookList \`json:"remote"\` }`
  - Em `Target`: `Hooks Hooks \`json:"hooks"\``, `Files map[string]string \`json:"files"\``.
  - `func (h Hooks) Empty() bool`

- [ ] **Step 1: Write the failing tests**

```go
func TestHooksAndFilesParsed(t *testing.T) {
	c := loadJSON(t, `{"targets":{"p":{"type":"sftp","host":"h","user":"u","path":"/x",
	  "files":{".env":"secrets/p.env"},
	  "hooks":{"local":{"before":["npm run build"]},"remote":{"after":["rc-service a restart"]}}}}}`)
	tg := c.Targets["p"]
	if tg.Files[".env"] != "secrets/p.env" || tg.Hooks.Local.Before[0] != "npm run build" || tg.Hooks.Remote.After[0] != "rc-service a restart" {
		t.Fatalf("%+v", tg)
	}
}

func TestRemoteHooksOnlyOnSFTP(t *testing.T) {
	for _, typ := range []string{"ftp", "local"} {
		_, err := loadErr(t, `{"targets":{"p":{"type":"`+typ+`","host":"h","user":"u","path":"x","hooks":{"remote":{"after":["x"]}}}}}`)
		if !errors.Is(err, ErrConfig) {
			t.Fatalf("%s: err = %v", typ, err)
		}
	}
	// local hooks valem em qualquer tipo
	loadJSON(t, `{"targets":{"p":{"type":"ftp","host":"h","user":"u","path":"x","hooks":{"local":{"before":["x"]}}}}}`)
}

func TestFilesDestinationRules(t *testing.T) {
	for _, dst := range []string{"/etc/x", "../x", "a/../b", "a/", "", `C:\x`, `a\b`, "a//b"} {
		_, err := loadErr(t, `{"targets":{"p":{"type":"local","path":"d","files":{`+strconv.Quote(dst)+`:"s"}}}}`)
		if !errors.Is(err, ErrConfig) {
			t.Fatalf("%q aceito", dst)
		}
	}
}

func TestEmptyHookCommandRejected(t *testing.T) {
	_, err := loadErr(t, `{"targets":{"p":{"type":"local","path":"d","hooks":{"local":{"before":[""]}}}}}`)
	if !errors.Is(err, ErrConfig) {
		t.Fatal(err)
	}
}
```

`loadJSON(t, s) *Config` e `loadErr(t, s) (*Config, error)` gravam `s` em `t.TempDir()/deployer.json` e chamam `Load`; crie-os no arquivo de teste se ainda não existirem (hoje os testes usam `testdata/`).

- [ ] **Step 2: Run to verify it fails**

Run: `go test ./internal/config -run 'TestHooksAndFilesParsed|TestRemoteHooksOnlyOnSFTP|TestFilesDestinationRules|TestEmptyHookCommandRejected' -v`
Expected: FAIL (`additional properties 'files', 'hooks' not allowed` e campos inexistentes).

- [ ] **Step 3: Implement**

- Schema, em `$defs`: `hookList` = objeto `additionalProperties:false` com `before` e `after` como `array` de `string` com `minLength: 1`; `hooks` = objeto `additionalProperties:false` com `local` e `remote` do tipo `hookList`; em `target.properties`: `"hooks": {"$ref":"#/$defs/hooks"}` e `"files": {"type":"object","propertyNames":{"minLength":1},"additionalProperties":{"type":"string","minLength":1}}`.
- Schema: troque o `if/then` atual de `target` por `allOf` com dois itens. O primeiro é o `if/then` atual, sem mudança. O segundo: `{"if":{"properties":{"type":{"const":"sftp"}},"required":["type"]},"else":{"properties":{"hooks":{"properties":{"remote":false}}}}}`.
- `Load`: depois do `applyDefaults`, para cada chave de `Files`, chame `validDest(k)`, que recusa string vazia, `/` ou `\` em qualquer posição de início, `\` em qualquer posição, segundo caractere `:`, segmento vazio (`//`), segmento `..`, e `/` no fim. Erro: `fmt.Errorf("%w: alvo %q: destino de files %q: use um caminho relativo ao path, com /", ErrConfig, name, k)`.

- [ ] **Step 4: Run to verify it passes**

Run: `go test ./internal/config -v`
Expected: PASS, incluindo `TestExamplesValidate` (os exemplos não mudam).

- [ ] **Step 5: Commit**

```bash
git add schema/deployer.schema.json internal/config/config.go internal/config/config_test.go
git commit -m "feat(config): hooks e files no schema"
```

### Task 2: Expansão de `${VAR}`

**Files:**
- Create: `internal/config/expand.go`
- Create: `internal/config/expand_test.go`
- Modify: `internal/config/config.go` (`Load`, `Target`, struct `Target`)

**Interfaces:**
- Consumes: `Target.Hooks`, `Target.Files` (Task 1).
- Produces:
  - `func expand(s string, lookup func(string) (string, bool)) (out string, used []string, err error)`. `used` traz os **valores** expandidos, para o filtro de segredos. Erros: `errUndefined{name}` e sintaxe.
  - Em `Target`: `Run Hooks \`json:"-"\`` (comandos expandidos; `Hooks` fica cru, para exibição), `HookSecrets []string \`json:"-"\``, campo não exportado `err error` (variável não definida neste alvo).
  - `func (c *Config) Target(name string) (*Target, error)` passa a devolver `t.err` quando ele não é nil.
  - `func (c *Config) TargetErrors() map[string]error`: alvos com variável não definida, para o `validate`.

- [ ] **Step 1: Write the failing tests**

```go
func TestExpandForms(t *testing.T) {
	env := map[string]string{"X": "v", "E": ""}
	look := func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	for in, want := range map[string]string{
		"a${X}b":        "avb",
		"$X":            "$X",
		"echo $HOME":    "echo $HOME",
		"$${X}":         "${X}",
		"$$":            "$",
		"${E}":          "",
		"a$":            "a$",
	} {
		got, _, err := expand(in, look)
		if err != nil || got != want {
			t.Errorf("%q -> %q, %v; quer %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"${", "${1X}", "${X-Y}", "${}"} {
		if _, _, err := expand(bad, look); err == nil {
			t.Errorf("%q aceito", bad)
		}
	}
	if _, _, err := expand("${NOPE}", look); err == nil || !strings.Contains(err.Error(), "NOPE") {
		t.Errorf("não definida: %v", err)
	}
	if _, used, _ := expand("p${X}${X}", look); !slices.Equal(used, []string{"v", "v"}) {
		t.Errorf("used = %v", used)
	}
}

func TestExpandOnlySelectedTarget(t *testing.T) {
	t.Setenv("DEP_HOST", "h1")
	c := loadJSON(t, `{"targets":{
	  "a":{"type":"sftp","host":"${DEP_HOST}","user":"u","path":"/x"},
	  "b":{"type":"sftp","host":"${DEP_MISSING}","user":"u","path":"/x"}}}`)
	if a, err := c.Target("a"); err != nil || a.Host != "h1" {
		t.Fatalf("a: %v %v", a, err)
	}
	if _, err := c.Target("b"); !errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), "DEP_MISSING") {
		t.Fatalf("b: %v", err)
	}
	if errs := c.TargetErrors(); len(errs) != 1 || errs["b"] == nil {
		t.Fatalf("TargetErrors = %v", errs)
	}
}

func TestExpandFieldsAndLiterals(t *testing.T) {
	t.Setenv("DEP_P", "/srv/app")
	t.Setenv("DEP_PW", "s3cr3t")
	c := loadJSON(t, `{"targets":{"p":{"type":"sftp","host":"h","user":"u","path":"${DEP_P}",
	  "files":{"${DEP_P}":"s/${DEP_P}.env"},
	  "hooks":{"remote":{"before":["mysqldump -p${DEP_PW}"]}}}}}`)
	tg, _ := c.Target("p")
	if tg.Path != "/srv/app" || tg.Files["${DEP_P}"] != "s//srv/app.env" {
		t.Fatalf("path/files: %+v", tg)
	}
	if tg.Hooks.Remote.Before[0] != "mysqldump -p${DEP_PW}" || tg.Run.Remote.Before[0] != "mysqldump -ps3cr3t" {
		t.Fatalf("hooks: %+v / %+v", tg.Hooks, tg.Run)
	}
	if !slices.Contains(tg.HookSecrets, "s3cr3t") || slices.Contains(tg.HookSecrets, "/srv/app") {
		t.Fatalf("HookSecrets = %v", tg.HookSecrets)
	}
}

func TestUndefinedInSourceFailsLoad(t *testing.T) {
	_, err := loadErr(t, `{"source":"${DEP_NO_SRC}","targets":{"p":{"type":"local","path":"d"}}}`)
	if !errors.Is(err, ErrConfig) {
		t.Fatal(err)
	}
}
```

A chave de `files` `"${DEP_P}"` fica literal (decisão do desenho §4.3) e por isso passa na `validDest` da Task 1 como um nome de arquivo estranho, mas válido. O teste fixa esse comportamento.

- [ ] **Step 2: Run to verify it fails**

Run: `go test ./internal/config -run 'TestExpand|TestUndefinedInSource' -v`
Expected: FAIL (`undefined: expand`, `tg.Run undefined`).

- [ ] **Step 3: Implement**

- `expand`: percorre a string; `$$` → `$`; `${` lê até `}` e exige o nome em `^[A-Za-z_][A-Za-z0-9_]*$`; `$` seguido de outra coisa fica literal. Erro de sintaxe: `fmt.Errorf("${...} inválido em %q", s)`. Não definida: `fmt.Errorf("variável de ambiente %s não definida", name)`.
- `Load`: expanda `source` com `os.LookupEnv` antes de resolvê-lo; erro → `ErrConfig`. Para cada alvo, **antes** de `applyDefaults` e da checagem de sobreposição: expanda `Host`, `User`, `Path`, `Key`, `StateDir`, `PassphraseEnv`, `PasswordEnv`, cada item de `Exclude`, os valores de `Files` e, numa cópia, os comandos de `Hooks` (a cópia vai para `Run`; os `used` dos hooks vão para `HookSecrets`). `TLS`, `Port`, `Keep`, `Concurrency`, as chaves de `Files` e `Permissions` não são tocados. O primeiro erro de variável não definida vai para `t.err` (envolvido em `ErrConfig` com o nome do alvo); um erro de sintaxe falha o `Load` inteiro. Alvo com `t.err` pula a checagem de sobreposição.
- Hoje `exclude` da raiz não é expandido (o desenho §4.3 cita só os de alvo e `source`).

- [ ] **Step 4: Run to verify it passes**

Run: `go test ./internal/config -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/config
git commit -m "feat(config): expansão de \${VAR} por alvo"
```

### Task 3: `validate --target` e erros por alvo

**Files:**
- Modify: `internal/cli/cli.go` (`flagBinders["validate"]`)
- Modify: `internal/cli/cmds.go` (`cmdValidate`)
- Test: `internal/cli/cli_test.go`

**Interfaces:**
- Consumes: `Config.TargetErrors()`, `Config.Target` (Task 2).

- [ ] **Step 1: Write the failing test**

```go
func TestValidateTargetVars(t *testing.T) {
	f := setup(t, func(cfg, target map[string]any) {
		target["path"] = "${DEP_VALIDATE_MISSING}"
	})
	if code, _, errs := run(t, false, "validate", "-c", f.cfg); code != 0 {
		t.Fatalf("sem --target, variável ausente não é erro: %d %s", code, errs)
	}
	code, _, errs := run(t, false, "validate", "--target", "local", "-c", f.cfg)
	if code != 2 || !strings.Contains(errs, "DEP_VALIDATE_MISSING") {
		t.Fatalf("com --target: %d %s", code, errs)
	}
	if code, _, _ := run(t, false, "validate", "--target", "nope", "-c", f.cfg); code != 2 {
		t.Fatalf("alvo inexistente: %d", code)
	}
}
```

- [ ] **Step 2: Run to verify it fails**

Run: `go test ./internal/cli -run TestValidateTargetVars -v`
Expected: FAIL (`flag provided but not defined: -target`).

- [ ] **Step 3: Implement**

`flagBinders["validate"]` ganha `fs.StringVar(&o.tname, "target", "", "alvo cujas variáveis de ambiente precisam existir")`. Em `cmdValidate`: com `o.tname != ""`, `cfg.Target(o.tname)` e o erro dele encerram com exit 2. Sem `--target`, o laço de `compileRules` pula os alvos de `cfg.TargetErrors()` (as regras deles podem citar variáveis ausentes).

- [ ] **Step 4: Run to verify it passes**

Run: `go test ./internal/cli ./skill -v -run 'TestValidate|TestCommandsComeFromFlagSets'`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/cli
git commit -m "feat(cli): validate --target confere as variáveis do alvo"
```

### Task 4: Permissão de `files`, marca no manifesto e proteção no plano

**Files:**
- Modify: `internal/perm/perm.go`, `internal/perm/perm_test.go`
- Modify: `internal/manifest/manifest.go`
- Modify: `internal/plan/plan.go`, `internal/plan/plan_test.go`
- Modify: `internal/apply/apply.go` (`manifest()`), `internal/apply/apply_test.go`
- Modify: `internal/scan/scan.go` (exportar o hash)

**Interfaces:**
- Produces:
  - `func (r *Resolver) FilesMode(rel string) uint32`: base `0o600`, aplicando só as regras com `source == "rules"`.
  - Em `manifest.Entry`: `Files bool \`json:"files,omitempty"\``.
  - `func HashFile(path string) (string, error)` em `scan` (o atual `hashFile` renomeado; atualize o chamador).
  - Em `apply.Params`: `Files map[string]string // destino -> origem local absoluta`.

- [ ] **Step 1: Write the failing tests**

```go
// perm_test.go
func TestFilesMode(t *testing.T) {
	r, err := New(&config.Permissions{Preset: "laravel", Defaults: &config.ModePair{File: "0664"},
		Rules: []config.Rule{{Pattern: ".env", Value: config.RuleValue{Both: "g+r"}}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if m := r.FilesMode(".env"); m != 0o640 {
		t.Fatalf(".env = %04o, quer 0640", m)
	}
	if m := r.FilesMode("config.prod.json"); m != 0o600 {
		t.Fatalf("sem regra = %04o, quer 0600", m)
	}
}

// plan_test.go
func TestFilesEntryNeverDeleted(t *testing.T) {
	pe := pf(".env", "h")
	pe.Files = true
	for _, mirror := range []bool{false, true} {
		p := Build(Input{Prev: prev(pe), Remote: rem(rf(".env")), Mirror: mirror})
		eq(t, "delete", p.Delete, nil)
		eq(t, "foreign", p.Foreign, []string{".env"})
	}
}

// apply_test.go
func TestManifestKeepsFilesEntries(t *testing.T) {
	// Prev com .env marcado Files, Local vazio, plano vazio: o manifesto novo mantém a entrada.
	// Use o fixture de Run deste arquivo com Prev = {.env, Files:true} e confira que
	// man.Index()[".env"] existe e tem Files == true.
}

func TestUploadFromFilesSource(t *testing.T) {
	// Params.Files = {".env": <arquivo temporário fora de Src com "SECRET">}; Local tem a entrada
	// .env; plano Upload [.env]. Depois do Run, o destino tem ".env" com "SECRET".
	// Com a origem apagada antes do Run: Failed[0].Err contém `arquivo de files para ".env"` e
	// não contém o caminho temporário.
}
```

Escreva os dois testes de `apply` com o fixture e o transporte local que os testes vizinhos de `apply_test.go` já usam. Os comentários acima dizem o que cada teste afirma.

- [ ] **Step 2: Run to verify it fails**

Run: `go test ./internal/perm ./internal/plan ./internal/apply -run 'TestFilesMode|TestFilesEntryNeverDeleted|TestManifestKeepsFilesEntries|TestUploadFromFilesSource' -v`
Expected: FAIL (`FilesMode`, `Files` indefinidos).

- [ ] **Step 3: Implement**

- `plan.Build`: no laço `for path, r := range in.Remote`, um caminho fora de `local` cujo `prev` tem `Files == true` vai para `p.Foreign` e nunca para `drop`, com ou sem `Mirror`.
- `apply.manifest()`: no laço das entradas do `Prev` que saíram da origem, uma `pe.Files` é mantida sempre (`out = append(out, pe)`).
- `apply.uploadOne`: se `r.Files[p]` existe, abre esse caminho em vez de `filepath.Join(r.Src, ...)`. O erro de abertura vira `fmt.Errorf("arquivo de files para %q: %w", p, pathErr.Err)` (o `*fs.PathError` traz o caminho local, que não pode sair).

- [ ] **Step 4: Run to verify it passes**

Run: `go test ./internal/perm ./internal/plan ./internal/apply ./internal/scan -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/perm internal/manifest internal/plan internal/apply internal/scan
git commit -m "feat: entradas de files no plano, no manifesto e no envio"
```

### Task 5: Pacote `hooks` e o runner local

**Files:**
- Create: `internal/hooks/hooks.go`
- Create: `internal/hooks/hooks_test.go`
- Modify: `internal/transport/transport.go`

**Interfaces:**
- Produces:
  - Em `transport`: `type Runner interface { Run(ctx context.Context, cmd string, stdout, stderr io.Writer) (exit int, err error) }`. `err` é só falha de transporte; código de saída diferente de 0 vem em `exit` com `err == nil`.
  - Em `hooks`:
    - `type Exec func(ctx context.Context, cmd string, stdout, stderr io.Writer) (int, error)`
    - `func Local(dir string) Exec`: `sh -c` (Linux, macOS) ou `cmd /C` (Windows), com `Dir = dir`, ambiente herdado e `exec.CommandContext`.
    - `func Remote(r transport.Runner, root string) Exec`: envia `"cd " + Quote(root) + " && " + cmd`.
    - `func Quote(s string) string`: aspas simples POSIX (`'` vira `'\''`).
    - `type Result struct { Where, Phase, Command string; ExitCode *int; Output string }` (JSON: `where`, `phase`, `command`, `exit_code`, `output`).
    - `type Error struct { Where, Phase, Command string; ExitCode int }`, com `Error()` = `hook <where> <phase> falhou (saída <n>): <command>`.
    - `func RunPhase(ctx context.Context, ex Exec, where, phase string, shown, run []string, out io.Writer, capture bool) ([]Result, error)`. `shown` é a versão crua, usada em `Command` e na linha `> [<where>] <cmd>`; `run` é a expandida. Com `capture == false`, stdout e stderr do comando vão para `out`; com `true`, vão para `Result.Output`, guardando só os últimos 65536 bytes. O primeiro código diferente de 0 para a fase e devolve `*Error`. Ctx cancelado devolve `ExitCode` nil e `ctx.Err()`.

`where` vale `"local"` ou `"remote"`; `phase` vale `"before"` ou `"after"`. A linha mostrada ao usuário usa `[local]` e `[remoto]`.

- [ ] **Step 1: Write the failing tests**

```go
func TestQuote(t *testing.T) {
	if got := Quote("/srv/my app/it's"); got != `'/srv/my app/it'\''s'` {
		t.Fatal(got)
	}
}

func TestRunPhaseStopsOnFirstFailure(t *testing.T) {
	var ran []string
	ex := func(_ context.Context, cmd string, o, _ io.Writer) (int, error) {
		ran = append(ran, cmd)
		fmt.Fprint(o, "out:"+cmd)
		if cmd == "b" {
			return 3, nil
		}
		return 0, nil
	}
	res, err := RunPhase(context.Background(), ex, "remote", "after", []string{"A", "B", "C"}, []string{"a", "b", "c"}, io.Discard, true)
	var he *Error
	if !errors.As(err, &he) || he.Command != "B" || he.ExitCode != 3 {
		t.Fatalf("err = %v", err)
	}
	if !slices.Equal(ran, []string{"a", "b"}) || len(res) != 2 || res[1].Output != "out:b" || *res[1].ExitCode != 3 {
		t.Fatalf("ran %v res %+v", ran, res)
	}
}

func TestRunPhaseCaptureLimit(t *testing.T) {
	ex := func(_ context.Context, _ string, o, _ io.Writer) (int, error) {
		o.Write(bytes.Repeat([]byte("x"), 70000))
		o.Write([]byte("END"))
		return 0, nil
	}
	res, _ := RunPhase(context.Background(), ex, "local", "before", []string{"x"}, []string{"x"}, io.Discard, true)
	if len(res[0].Output) != 65536 || !strings.HasSuffix(res[0].Output, "END") {
		t.Fatalf("len %d", len(res[0].Output))
	}
}

func TestLocalRunsInDir(t *testing.T) {
	dir := t.TempDir()
	cmd := "echo hi>out.txt"
	var buf bytes.Buffer
	res, err := RunPhase(context.Background(), Local(dir), "local", "before", []string{cmd}, []string{cmd}, &buf, false)
	if err != nil || *res[0].ExitCode != 0 {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "out.txt")); !strings.HasPrefix(string(b), "hi") {
		t.Fatalf("out.txt = %q", b)
	}
	if !strings.Contains(buf.String(), "> [local] "+cmd) {
		t.Fatalf("sem a linha do comando: %q", buf.String())
	}
}

func TestLocalExitCode(t *testing.T) {
	_, err := RunPhase(context.Background(), Local(t.TempDir()), "local", "after", []string{"exit 7"}, []string{"exit 7"}, io.Discard, true)
	var he *Error
	if !errors.As(err, &he) || he.ExitCode != 7 {
		t.Fatal(err)
	}
}
```

`echo hi>out.txt` e `exit 7` funcionam tanto em `sh` quanto em `cmd`.

- [ ] **Step 2: Run to verify it fails**

Run: `go test ./internal/hooks -v`
Expected: FAIL (pacote sem código).

- [ ] **Step 3: Implement** as funções da seção Interfaces. Código de saída local: `*exec.ExitError` → `ExitCode()`.

- [ ] **Step 4: Run to verify it passes**

Run: `go test ./internal/hooks ./internal/transport/... -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/hooks internal/transport/transport.go
git commit -m "feat(hooks): execução de comandos locais e contrato remoto"
```

### Task 6: `Run` no SFTP e `exec` no servidor de teste

**Files:**
- Modify: `internal/transport/sftp/sftp.go`
- Modify: `internal/transport/sftp/testserver_test.go`
- Test: `internal/transport/sftp/sftp_test.go`

**Interfaces:**
- Consumes: `transport.Runner` (Task 5).
- Produces: `func (s *client) Run(ctx context.Context, cmd string, stdout, stderr io.Writer) (int, error)`, que satisfaz `transport.Runner`.

- [ ] **Step 1: Write the failing tests**

No servidor de teste, `srvOpts` ganha `onExec func(cmd string, stdout io.Writer) int`. Em `serveConn`, um pedido `"exec"` responde `true`. O comando sai do payload (uint32 de tamanho seguido da string, como `ssh.Unmarshal` lê com `struct{ Cmd string }`). O servidor chama `onExec`, envia `exit-status` (`ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{n}))`) e fecha o canal. Os pedidos `subsystem` continuam como estão.

```go
func TestRunRemote(t *testing.T) {
	var got []string
	tr, _ := passwordTransport(t, srvOpts{onExec: func(cmd string, o io.Writer) int {
		got = append(got, cmd)
		fmt.Fprint(o, "ok")
		if strings.Contains(cmd, "fail") {
			return 5
		}
		return 0
	}})
	r, ok := tr.(transport.Runner)
	if !ok {
		t.Fatal("cliente SFTP não implementa transport.Runner")
	}
	var out bytes.Buffer
	if code, err := r.Run(bg, "echo hi", &out, io.Discard); err != nil || code != 0 || out.String() != "ok" {
		t.Fatalf("%d %v %q", code, err, out.String())
	}
	if code, err := r.Run(bg, "fail", io.Discard, io.Discard); err != nil || code != 5 {
		t.Fatalf("%d %v", code, err)
	}
	if got[0] != "echo hi" {
		t.Fatalf("got %v", got)
	}
}

func TestRemoteCdQuotesPath(t *testing.T) {
	var got string
	tr, _ := passwordTransport(t, srvOpts{onExec: func(cmd string, _ io.Writer) int { got = cmd; return 0 }})
	ex := hooks.Remote(tr.(transport.Runner), "/srv/my app/it's")
	if _, err := ex(bg, "npm ci", io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	if got != `cd '/srv/my app/it'\''s' && npm ci` {
		t.Fatal(got)
	}
}
```

- [ ] **Step 2: Run to verify it fails**

Run: `go test ./internal/transport/sftp -run 'TestRunRemote|TestRemoteCdQuotesPath' -v`
Expected: FAIL (`Run` não existe; `onExec` não existe).

- [ ] **Step 3: Implement**

`Run`: `s.ssh.NewSession()`, `Stdout`/`Stderr` = os writers, `sess.Start(cmd)`, e espera `sess.Wait()` numa goroutine com `select` em `ctx.Done()` (cancelado: `sess.Close()` e devolve `-1, ctx.Err()`). `*ssh.ExitError` → `(e.ExitStatus(), nil)`; `*ssh.ExitMissingError` ou outro erro → `(-1, err)`.

- [ ] **Step 4: Run to verify it passes**

Run: `go test ./internal/transport/sftp -v`
Expected: PASS, inclusive os testes de contrato atuais.

- [ ] **Step 5: Commit**

```bash
git add internal/transport/sftp
git commit -m "feat(sftp): executa comandos pela mesma conexão SSH"
```

### Task 7: `files` no `plan` e no `push`

**Files:**
- Modify: `internal/cli/cmds.go` (`compileRules`)
- Modify: `internal/cli/run.go` (`exec`)
- Modify: `internal/cli/output.go` (`jsonPlan`, `printPlan`)
- Create: `internal/cli/files_test.go`

**Interfaces:**
- Consumes: `Target.Files` (Tasks 1 e 2), `perm.Resolver.FilesMode`, `scan.HashFile`, `manifest.Entry.Files`, `apply.Params.Files` (Task 4).
- Produces: `jsonPlan.Files []jsonFile`, com `type jsonFile struct { Path string \`json:"path"\`; Action string \`json:"action"\` }` e `Action` igual a `"upload"` ou `"same"`.

- [ ] **Step 1: Write the failing tests**

Todos usam `setup` com alvo `local`. O arquivo de origem fica em `t.TempDir()` fora de `src`, com o conteúdo `MARCADOR-SECRETO-123`.

```go
func TestFilesUploadedWith600AndOnlyWhenChanged(t *testing.T)
// push --yes: dst/.env tem o conteúdo; no Linux e no macOS, modo 0600 (pule a checagem de modo no Windows).
// plan --json seguinte: plan.files == [{".env","same"}] e ".env" fora de plan.upload.
// muda a origem: plan.files == [{".env","upload"}].

func TestFilesOverwritesUntrackedWithWarning(t *testing.T)
// dst/.env já existe com "manual" antes do primeiro push: plan --json tem ".env" em
// untracked_overwritten; push --yes sobrescreve; exit 0.

func TestFilesNeverDeletedEvenWithMirror(t *testing.T)
// push com files {.env}; reescreve o config sem files; push --yes --mirror: dst/.env continua lá.

func TestFilesConflictWithSource(t *testing.T)
// src/.env existe e não está em exclude, files {".env": ...}: plan sai com 2.
// Com ".env" em exclude: plan sai com 0.

func TestFilesSourceNeverPrinted(t *testing.T)
// 1) push --yes --json com sucesso: nem stdout nem stderr contêm o caminho da origem nem o marcador.
// 2) origem apagada: plan sai com 2; stderr contém `arquivo de files para ".env"` e não contém o caminho.
```

Escreva os corpos com os helpers `setup`, `run`, `jsonOf` e `planList` de `cli_test.go`.

- [ ] **Step 2: Run to verify it fails**

Run: `go test ./internal/cli -run TestFiles -v`
Expected: FAIL.

- [ ] **Step 3: Implement**

- `compileRules(cfg, tg, cfgPath)`: para cada destino de `tg.Files`, se o matcher atual não o exclui e `filepath.Join(cfg.Source, dest)` existe, devolva `ErrConfig` com `alvo %q: %q está em source e em files; exclua-o ou tire de files`. Depois, some `match.Literal(dest)` aos padrões e monte o matcher final. O `validate` herda a checagem.
- `exec`, depois do `scan`: para cada destino (em ordem de nome), resolva a origem com `cfg.resolve`-equivalente (relativa à pasta do `deployer.json`; exporte `Config.Resolve` se precisar). Faça `os.Stat`: tem de ser arquivo regular, senão `ErrConfig` com `arquivo de files para %q: não encontrado ou não é arquivo` e sem o caminho. Depois `scan.HashFile` e acrescente `manifest.Entry{Path: dest, Kind: manifest.File, Size, Hash, Mode: manifest.ModeString(r.FilesMode(dest)), Files: true}` a `sc.Entries`. Pastas do caminho de destino que não existam em `source` também entram como entradas `Dir` (modo de pasta do `perm`), para que o `Mkdir` do plano as crie.
- `exec`, depois do `List`: para cada destino, `t.Stat(ctx, transport.Join(tg.Path, dest))`; se existe, entra em `remote`.
- `apply.Params.Files` recebe o mapa destino → origem absoluta.
- `toJSONPlan` ganha o mapa de `files` para montar `Files` (destino em `p.Upload` → `"upload"`, senão `"same"`), em ordem de nome.
- `printPlan`: uma seção `Arquivos de files` com `+ <destino>` ou `= <destino>`.

- [ ] **Step 4: Run to verify it passes**

Run: `go test ./internal/cli -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/cli internal/config
git commit -m "feat(cli): files no plan e no push"
```

### Task 8: Hooks no `plan` e no `push`

**Files:**
- Modify: `internal/cli/cli.go` (`Env.Connect`, `flagBinders["push"]`, `opts.noHooks`)
- Modify: `internal/cli/run.go` (`exec`)
- Modify: `internal/cli/output.go` (`jsonPlan.Hooks`, `jsonResult.Hooks`, `printPlan`, escritor que filtra segredos por linha)
- Create: `internal/cli/hooks_test.go`

**Interfaces:**
- Consumes: `Target.Hooks`, `Target.Run`, `Target.HookSecrets` (Task 2); `hooks.*` (Task 5); `transport.Runner` (Task 5).
- Produces:
  - `Env.Connect func(ctx context.Context, tg *config.Target, acceptNewHost bool) (transport.Transport, error)`, com padrão `connect.Open`. É o ponto que os testes trocam.
  - Flag de `push`: `--no-hooks`.
  - JSON: `plan.hooks` = `{"local":{"before":[],"after":[]},"remote":{"before":[],"after":[]}}` (comandos crus, listas nunca null); `result.hooks` = `[]hooks.Result`.
  - Linha do `deploys.log`: campos `hooks` (int) e `hooks_ok` (bool); `ok` = sem falha de envio **e** `hooks_ok`.

- [ ] **Step 1: Write the failing tests**

Os hooks remotos são testados com um transporte falso. Ele embute o `local.New(8)` e acrescenta `Run`, que grava cada comando numa lista e devolve o código configurado por comando. O fake entra por `Env.Connect`. Acrescente a `run` uma variante `runEnv(t, env, args...)`.

```go
func TestHookOrder(t *testing.T)
// local.before escreve "lb" num arquivo de log via `echo lb>>order.txt` (pasta do deployer.json = src);
// remote before/after no fake; local.after `echo la>>order.txt`. Alvo local, schema permite remote? NÃO:
// use type "sftp" no config com Env.Connect devolvendo o fake (host/user fictícios).
// push --yes: order.txt = "lb\nla" e os comandos remotos = ["cd '<path>' && rb", "cd '<path>' && ra"];
// rb roda antes de a.txt existir no destino e ra depois (o fake checa no Run).

func TestHooksRunOnEmptyPlan(t *testing.T)
// segundo push sem mudanças, com remote.after ["restart"]: sem --yes e sem TTY sai com 1
// ("push precisa de --yes..."); com --yes roda "restart" e sai com 0; stdout não tem "Nada a fazer."

func TestEmptyPlanOnlyLocalBefore(t *testing.T)
// só local.before, segundo push sem mudanças: "Nada a fazer.", exit 0, sem pergunta.

func TestRemoteBeforeFailureSendsNothing(t *testing.T)
// remote.before devolve 1: exit 1, a.txt não existe no destino, remote.after não rodou.

func TestRemoteAfterFailure(t *testing.T)
// after ["a1","a2"], a1 devolve 4: exit 1, a.txt no destino, a2 e local.after não rodaram,
// stderr cita "a1" e "(saída 4)"; deploys.log: última linha com "hooks_ok":false e "ok":false.

func TestUploadFailureSkipsAfterHooks(t *testing.T)
// envio com falha (reaproveite o jeito de TestPushExitCode* de provocar falha): remote.after não roda.

func TestNoHooksFlag(t *testing.T)
// --no-hooks: nenhum comando local nem remoto roda; o envio acontece.

func TestPlanListsHooksAndRunsNothing(t *testing.T)
// plan --json: plan.hooks com os comandos crus; nenhum comando rodou (local.before escreveria arquivo).
// plan em texto com local.before: stderr ou stdout contém "o plano não reflete o build".

func TestHookSecretScrubbed(t *testing.T)
// DEP_PW=s3cr3t; remote.before ["dump -p${DEP_PW}"]; o fake ecoa o comando recebido na saída.
// push --yes --json: o fake recebeu "...dump -ps3cr3t"; stdout e stderr não contêm "s3cr3t";
// result.hooks[0].command == "dump -p${DEP_PW}" e output contém "***".
```

Escreva os corpos com os helpers existentes. Os comentários dizem o que cada teste afirma; os valores entre aspas são os exatos.

- [ ] **Step 2: Run to verify it fails**

Run: `go test ./internal/cli -run 'TestHook|TestHooks|TestEmptyPlanOnlyLocalBefore|TestRemote|TestUploadFailureSkipsAfterHooks|TestNoHooksFlag|TestPlanListsHooks' -v`
Expected: FAIL.

- [ ] **Step 3: Implement** a sequência das Global Constraints em `exec`:

1. Depois de `cfg.Target`, `a.secrets` recebe também `tg.HookSecrets`.
2. Em `push`, sem `--no-hooks`, roda `hooks.local.before` com `hooks.Local(cfg.Dir)` antes do `scan`. No modo texto, a saída vai para um escritor que acumula até `\n` e escreve em `a.err` cada linha depois de `a.scrub` e de `esc`. Com `--json`, a saída é capturada, passa por `a.scrub` e vai para `rep.Result.Hooks`.
3. `needRun := !o.noHooks && len(Run.Remote.Before)+len(Run.Remote.After)+len(Run.Local.After) > 0`. Plano vazio sem `needRun` segue o caminho atual. Plano vazio com `needRun` pula o "Nada a fazer." e segue para a pergunta.
4. Depois da pergunta: `removeOrphans`, depois `hooks.remote.before` com `hooks.Remote(t.(transport.Runner), tg.Path)`. Se o alvo não é `transport.Runner`, devolva um erro (o schema já impede isso).
5. Plano não vazio: `apply.Run` e `state.Save`, como hoje. Com falha de envio, grava a linha do log (`hooks` = quantos rodaram, `hooks_ok: true`) e devolve `errFailed` sem rodar os `after`.
6. Rode `hooks.remote.after` e depois `hooks.local.after`. Grave a linha do log também no push sem envio. Devolva o primeiro erro de hook (exit 1, pelo `default` de `finish`).
7. `printPlan` recebe os hooks: uma seção `Comandos` com `> [local] antes: ...`, `> [remoto] antes: ...`, `> [remoto] depois: ...`, `> [local] depois: ...` (comandos crus, por `esc`). No comando `plan` com `local.before`, o aviso é `o plano não reflete o build: hooks.local.before só roda no push`.

- [ ] **Step 4: Run to verify it passes**

Run: `go test ./internal/cli -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/cli
git commit -m "feat(cli): hooks locais e remotos no push"
```

### Task 9: Documentação, skill e CHANGELOG

**Files:**
- Modify: `docs/schema.md` (seções `hooks`, `files`, `${VAR}`)
- Modify: `docs/json-output.md` (`plan.files`, `plan.hooks`, `result.hooks`)
- Modify: `README.md` (exemplo com hooks e `files`; `--no-hooks`; `validate --target`)
- Modify: `skill/SKILL.md`
- Modify: `CHANGELOG.md` (`## [Unreleased]` com `### Added`)
- Modify: `docs/design.md` (§2: os não-objetivos "executar comandos no remoto" e "build" apontam para `design-hooks.md`)

- [ ] **Step 1:** escreva as seções. Cada exemplo JSON novo em `docs/` precisa passar pelo schema; o `TestExamplesValidate` cobre `docs/examples/*.json`, então acrescente `docs/examples/node-hooks.json` com hooks, `files` e `${VAR}` (o exemplo do desenho §4).
- [ ] **Step 2:** a skill ganha a regra do desenho §6: "rode `plan` e leia `plan.hooks` antes do `push`; nunca adicione hooks nem `files` sem o usuário pedir; `--no-hooks` só a pedido".
- [ ] **Step 3: Run**

Run: `go test ./... && go vet ./...`
Expected: PASS (inclui `TestExamplesValidate` e os testes da skill, que conferem as flags citadas no `SKILL.md`).

- [ ] **Step 4: Commit**

```bash
git add docs README.md skill/SKILL.md CHANGELOG.md
git commit -m "docs: hooks, files e \${VAR}"
```

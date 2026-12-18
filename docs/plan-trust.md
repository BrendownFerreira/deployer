# Confiança por config — plano de implementação

Para quem executa: as tarefas vão na ordem, e os passos usam `- [ ]`.

**Objetivo:** um `deployer.json` com hooks, `files`, `${VAR}` ou `source` fora da sua pasta só conecta ou roda algo depois de uma pessoa confiar nele, e de novo a cada mudança.

**Arquitetura:** pacote novo `internal/trust` (avaliar o config cru, hash, `trust.json` na pasta de estado); um portão no começo de `exec` (`plan`/`push`); comando novo `deployer trust`.

**Stack:** Go 1.27, só biblioteca padrão no pacote novo.

**Spec:** [docs/design-trust.md](design-trust.md)

**Conferido em:** 32f01d8 docs: desenho da confiança por config

## Global Constraints

- Sensível = ao menos um comando em `hooks`, uma entrada em `files`, `${` (fora do escape `$$`) em `source` ou num campo de alvo exceto `tls` e as chaves de `files`, `source` resolvido (com symlinks) fora da pasta do `deployer.json`, `password_env` preenchido, ou alvo `local` com `path` resolvido fora da pasta (spec §4.1). O `Load` rejeita chave duplicada.
- Hash: sha256 hexadecimal do arquivo inteiro com `\r\n` → `\n` (spec §4.2).
- `trust.json` em `paths.StateDir()`: objeto `{ "<caminho absoluto limpo do deployer.json>": "<hash>" }`, gravado por temporário e rename, permissão `0600` (spec §4.2).
- Portão em `plan` e `push` (inclusive `--dry-run`), antes de `cfg.Target`, de `hooks.local.before` e da conexão; `--yes` não passa por ele (spec §4.3).
- Sem terminal ou com `--json`: exit 2 com a mensagem `deployer.json não confiável: revise-o e rode deployer trust -c "<caminho>"` (o erro passa por `config.ErrConfig`).
- Pergunta: `Confiar neste deployer.json? [s/N] `; aceita `s`, `sim`, `y`, `yes` (as mesmas do `Aplicar?`).
- O resumo mostra os textos crus do arquivo (sem expandir `${VAR}`), cada um passado por `esc`. A origem de `files` aparece só no resumo (spec §4.4).
- `deployer trust` não pergunta; JSON `{ "format": 1, "command": "trust", "config": "<caminho>", "sha256": "<hash>", "sensitive": true|false }`; config não sensível não grava (spec §4.5).
- Mensagens em português; testes só escrevem em `t.TempDir()`; LF; sem Co-Authored-By.

## Review Focus

1. Um único leitor de stdin: a pergunta de confiança e o `Aplicar?` no mesmo `push` com o stdin `"s\ns\n"`; dois `bufio.Reader` sobre `a.in` perdem a segunda linha. Teste `TestTrustPromptThenApply` (Tarefa 2).
2. Mudança só de fim de linha não pede de novo. Teste `TestTrustCRLFStillTrusted` (Tarefa 2).
3. `$${X}` não é variável. Teste em `TestAssessSensitive` (Tarefa 1).
4. `trust.json` corrompido: tratado como vazio (pede confiança de novo), e `Record` o regrava. Teste `TestStoreCorruptIsEmpty` (Tarefa 1).
5. Config que não carrega (erro de schema) continua saindo com o erro de config de antes, não com "não confiável": o portão vem depois de `config.Load`. Coberto pelos testes de config inválido que já existem (Tarefa 2 roda a suíte).

---

### Task 1: pacote `internal/trust`

**Files:**
- Modify: `internal/config/expand.go` (função exportada `VarNames`)
- Test: `internal/config/expand_test.go`
- Create: `internal/trust/trust.go`
- Test: `internal/trust/trust_test.go`

**Interfaces:**
- Produces:
  - `config.VarNames(s string) ([]string, error)`: nomes das variáveis `${NOME}` de `s`, na ordem, usando o mesmo analisador de `expand` (um `lookup` que anota o nome e devolve `"", true`); `$$` não conta; erro de sintaxe devolvido.
  - `trust.Hash(data []byte) string`
  - `trust.Var{Field, Name string}`; `trust.TargetSummary{Name string; Hooks config.Hooks; Files map[string]string; Vars []Var}`; `trust.Summary{Sensitive bool; SourceOutside string; Vars []Var; Targets []TargetSummary}` (`Vars` da raiz: só `source`; `Targets` em ordem de nome, só os que têm algo a mostrar).
  - `trust.Assess(cfg *config.Config, data []byte) (Summary, error)`: `Hooks` de `cfg.Targets[n].Hooks` (já crus); `Files` e `Vars` lidos de `data` com `json.Unmarshal` em `map[string]any`; campos de alvo percorridos recursivamente com caminho `host`, `hooks.local.before[0]`, `files[".env"]`, `exclude[2]`; pula `tls` e as chaves de `files`. `SourceOutside` = `cfg.Source` quando `filepath.Rel(cfg.Dir, cfg.Source)` falha ou começa com `..`.
  - `trust.Trusted(dir, cfgPath, hash string) bool` e `trust.Record(dir, cfgPath, hash string) error`; arquivo `filepath.Join(dir, "trust.json")`; `cfgPath` passa por `filepath.Abs` e `filepath.Clean`.

- [ ] **Step 1: testes que falham**

`expand_test.go`:

```go
func TestVarNames(t *testing.T) {
	got, err := VarNames("${A}-$${B}-${C_1}")
	if err != nil || !slices.Equal(got, []string{"A", "C_1"}) {
		t.Fatalf("got %v, %v", got, err)
	}
	if _, err := VarNames("${1X}"); err == nil {
		t.Fatal("sintaxe inválida aceita")
	}
}
```

`trust_test.go` (pacote `trust`; monta o config com `os.WriteFile` em `t.TempDir()` e `config.Load`):
- `TestAssessSensitive`: tabela com cinco configs de um alvo `local` (`path` absoluto em `t.TempDir()`): sem nada → `Sensitive == false`; só `hooks.local.before: ["echo x"]`; só `files: {".env": "e"}` (com `e` existindo na pasta); só `"path": "${DEP_T_PATH}"` (com `t.Setenv`); só `"source": ".."` com o config numa subpasta → `true` em cada um dos quatro, e `SourceOutside` preenchido só no último. Mais um caso: `"exclude": ["$${X}"]` → `false`.
- `TestAssessShowsRaw`: alvo com `"host": "${DEP_T_HOST}"` (definida como `segredo-xyz`) e `files: {".env": "../s/prod.env"}`: `Vars` tem `{Field: "host", Name: "DEP_T_HOST"}`, `Files[".env"] == "../s/prod.env"`, e nada no `Summary` formatado com `%+v` contém `segredo-xyz`.
- `TestHashIgnoresCRLF`: `Hash([]byte("a\r\nb")) == Hash([]byte("a\nb"))` e `!= Hash([]byte("a\nc"))`.
- `TestStoreRoundTrip`: `Trusted` falso antes; `Record`; `Trusted` verdadeiro com o mesmo hash e falso com outro; no Unix, `os.Stat` do `trust.json` dá modo `0600` (pule no Windows).
- `TestStoreCorruptIsEmpty`: `trust.json` com `{` → `Trusted` falso; `Record` grava e `Trusted` passa a verdadeiro.

- [ ] **Step 2: rodar e ver falhar**

Run: `go test ./internal/config -run TestVarNames` e `go test ./internal/trust`
Expected: FAIL (`undefined: VarNames`; pacote `trust` inexistente).

- [ ] **Step 3: implementar** `VarNames` e o pacote conforme as interfaces. Gravação: `os.CreateTemp(dir, "trust-*.tmp")`, `Chmod(0o600)`, escrever, fechar, `os.Rename`; `os.MkdirAll(dir, 0o700)` antes.

- [ ] **Step 4: rodar e ver passar**

Run: `go vet ./... && go test ./internal/config ./internal/trust`
Expected: ok nos dois.

- [ ] **Step 5: commit** `feat(trust): avaliação do config, hash e trust.json`

### Task 2: portão em `plan` e `push`

**Files:**
- Modify: `internal/cli/run.go` (`exec`, pergunta `Aplicar?`), `internal/cli/cli.go` (`app` ganha o leitor único), `internal/cli/output.go` (`printTrust`)
- Test: `internal/cli/trust_test.go` (novo), `internal/cli/cli_test.go` (`setup`, `reconf`, helper novo)

**Interfaces:**
- Consumes: Tarefa 1.
- Produces:
  - `func (a *app) line() string`: lê uma linha de um `*bufio.Reader` único criado sob demanda sobre `a.in`; o `Aplicar?` passa a usá-lo.
  - `func printTrust(w io.Writer, cfgPath string, s trust.Summary)`: uma linha `deployer.json: <caminho>`, depois por alvo `alvo <nome>:` com uma linha por comando (`  hooks.local.before: <cmd>`), por `files` (`  files: <destino> ← <origem>`) e por variável (`  ${<NOME>} em <campo>`); por fim `source fora da pasta do config: <caminho>` e as variáveis de `source`. Todo texto passa por `esc`.
  - `func (a *app) gate(o opts, cfg *config.Config) error`: lê o arquivo de `o.config`, `Assess`, `Hash`; não sensível ou confiado → `nil`; terminal e sem `--json` → `printTrust` em `a.out`, pergunta, `s` → `Record` e `nil`, outra resposta → erro com `config.ErrConfig` e `cancelado: deployer.json não confiado`; caso contrário o erro da Global Constraints.
  - Helper de teste `trustCfg(t, path string)`: `config.Load`; se falhar, não faz nada; se `Assess` disser sensível, `Record` na `paths.StateDir()` (o `setup` já aponta as variáveis de pasta para `t.TempDir()`). `setup` e `reconf` chamam `trustCfg` depois de gravar.

- [ ] **Step 1: testes que falham** em `trust_test.go`, usando `setup` seguido de `os.Remove` do `trust.json` (ou um `setupUntrusted` que não chama `trustCfg`) e o fake de `hooksFx` com um contador em `Env.Connect`:
  - `TestUntrustedStopsBeforeAnything`: `hooks.local.before: ["echo x>marker.txt"]` (no `src`); `push local --yes` sem terminal → código 2, stderr contém `não confiável` e `deployer trust -c`, `marker.txt` não existe, `Connect` chamado 0 vezes. Mesmo resultado para `plan local --json`, com o campo `error` do JSON contendo `deployer trust`.
  - `TestTrustPromptThenApply`: terminal, stdin `"s\ns\n"`, `push local` → código 0, stdout contém `Confiar neste deployer.json?` e `Aplicar?`; segundo `push local --yes` com terminal e stdin vazio → código 0 e stdout sem `Confiar`.
  - `TestTrustPromptNo`: terminal, stdin `"n\n"`, `plan local` → código 2; `trust.Trusted` falso.
  - `TestTrustChangeAsksAgain`: confiado, depois `reconf` sem `trustCfg` (ou acréscimo de um `exclude`) → `plan local` sem terminal sai com 2.
  - `TestTrustCRLFStillTrusted`: confiado; regravar o arquivo trocando `\n` por `\r\n` → `plan local` sem terminal sai com 0.
  - `TestNotSensitiveNeedsNoTrust`: `setup(t, nil)`, sem terminal, `plan local` → 0, e não existe `trust.json` na pasta de estado.

- [ ] **Step 2: rodar e ver falhar**

Run: `go test ./internal/cli -run 'Trust|Untrusted|NotSensitive'`
Expected: FAIL nos seis (sem portão, os pushes seguem e o código é 0).

- [ ] **Step 3: implementar** `line`, `printTrust`, `gate`; chamar `a.gate` em `exec` logo depois de `config.Load` e antes de `cfg.Target`. `shortcut:` no `gate` — o arquivo é lido de novo depois do `Load`; quem troca o arquivo entre as duas leituras já pode escrever nele.

- [ ] **Step 4: acertar os testes que já existiam**: `trustCfg` em `setup` e `reconf`; rodar `go test ./internal/cli`; cada teste que falhar com `não confiável` porque grava o config por outro caminho (por exemplo `cli_test.go:158` e `:695`) ganha `trustCfg` depois de gravar, a não ser que teste a confiança. Nenhuma asserção existente muda.

- [ ] **Step 5: rodar tudo**

Run: `go vet ./... && go test ./...`
Expected: ok em todos os pacotes.

- [ ] **Step 6: commit** `feat(cli): plan e push pedem confiança para config sensível`

### Task 3: comando `deployer trust`

**Files:**
- Modify: `internal/cli/cli.go` (`flagBinders["trust"]`, `usage`, dispatch), `internal/cli/cmds.go` (`cmdTrust`)
- Test: `internal/cli/trust_test.go`, `internal/cli/skill_test.go` (`TestCommandsComeFromFlagSets` ganha `"trust": {"-c", "--json"}`)

**Interfaces:**
- Consumes: Tarefas 1 e 2 (`printTrust`).
- Produces: `func (a *app) cmdTrust(args []string) int`. Sem posicionais. Config inválido → exit 2 pelo `finish`. Não sensível → texto `nada a confiar: o config não tem hooks, files, ${VAR} nem source fora da pasta`, exit 0, sem gravar. Sensível → `printTrust`, `Record`, `confiado: <caminho>`. `--json` → só o objeto da Global Constraints.

- [ ] **Step 1: testes que falham**
  - `TestTrustCmdRecords`: config sensível não confiado; `trust -c <cfg>` → 0, stdout contém `confiado:` e o comando do hook; depois `plan local` sem terminal → 0.
  - `TestTrustCmdJSON`: `trust -c <cfg> --json` → objeto com `format` 1, `command` `trust`, `sensitive` true e `sha256` igual a `trust.Hash` do arquivo.
  - `TestTrustCmdNotSensitive`: `setup(t, nil)`; `trust -c <cfg>` → 0, stdout contém `nada a confiar`, sem `trust.json`.
  - `TestCommandsComeFromFlagSets` com a linha nova; `TestEveryCommandIsDispatched` cobre `trust -h`.

- [ ] **Step 2: rodar e ver falhar**

Run: `go test ./internal/cli -run 'TrustCmd|CommandsComeFromFlagSets'`
Expected: FAIL (`comando desconhecido "trust"`; falta o comando `trust`).

- [ ] **Step 3: implementar**; a linha de `usage`: `  trust                confia no deployer.json (hooks, files, ${VAR}); plan e push pedem isso`.

- [ ] **Step 4: rodar tudo**

Run: `go vet ./... && go test ./...`
Expected: ok.

- [ ] **Step 5: commit** `feat(cli): comando trust`

### Task 4: documentação

**Files:**
- Modify: `README.md`, `CHANGELOG.md` (`[Unreleased]`), `docs/json-output.md`, `docs/design.md` (lista de comandos), `skill/SKILL.md`, `docs/design-hooks.md` (§5.5: aponta a exceção do resumo), `internal/cli/skill_test.go` (só `known` e listas, se a skill citar termos novos)
- Test: os testes da skill e `TestExamplesValidate`

- [ ] **Step 1:** README: seção curta "Trust" (quando pede, o que mostra, `deployer trust`, CI roda `deployer trust` antes do `push`, `--yes` não conta, tratar `deployer.json` de terceiros como script). CHANGELOG: entrada em Added e nota em Changed (configs com hooks, `files`, `${VAR}` ou `source` fora da pasta passam a pedir confiança uma vez). `docs/json-output.md`: o objeto do `trust --json` e o erro de config não confiado. SKILL.md (português): nunca rodar `deployer trust` por iniciativa própria; diante do erro, ler o `deployer.json`, mostrar ao usuário hooks, `files` com a origem, variáveis e `source`, e pedir que ele rode o comando ou autorize por escrito.
- [ ] **Step 2:** conferir cada frase contra o código do HEAD (nome da mensagem, formato do JSON, linha de `usage`).
- [ ] **Step 3:** `go vet ./... && go test ./...` → ok.
- [ ] **Step 4: commit** `docs: confiança por config`

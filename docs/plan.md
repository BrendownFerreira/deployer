# deployer v1 — Plano de implementação

Para quem executa: as tarefas vão na ordem (cada uma consome as anteriores), e os passos usam `- [ ]`.

**Objetivo:** construir a CLI `deployer` descrita no design: espelha uma pasta local num destino SFTP, FTP ou local, guarda o estado fora do projeto e é publicada como binário para Windows, Linux e macOS.

**Arquitetura:** pacotes pequenos em `internal/`, ligados por dois contratos centrais:
- `transport.Transport`: o que um destino sabe fazer;
- `plan.Build`: uma função pura que compara origem, manifesto anterior e listagem do destino.

A CLI usa só a stdlib `flag` e orquestra: config → scan → conectar → estado → plano → aplicar → saída.

**Stack:** Go 1.27 (instalado: `go1.27.4 windows/amd64`), sem CGO.
- Dependências: `golang.org/x/crypto/ssh`, `golang.org/x/crypto/ssh/knownhosts`, `golang.org/x/crypto/ssh/agent`, `golang.org/x/term`, `golang.org/x/mod/semver`, `github.com/pkg/sftp`, `github.com/jlaffaye/ftp`, `github.com/santhosh-tekuri/jsonschema/v6`, `github.com/bmatcuk/doublestar/v4`, `github.com/zeebo/xxh3`.
- Apenas nos testes: `github.com/fclairamb/ftpserverlib`, `github.com/spf13/afero`.
- No Windows, o agente SSH usa `github.com/Microsoft/go-winio`, para o named pipe `\\.\pipe\openssh-ssh-agent`.

**Spec:** `docs/design.md`. Toda referência §N é a esse arquivo.
**Conferido em:** repositório sem commits (só `docs/` não rastreado), 2026-12-18.

## Restrições globais

- Módulo: `github.com/BrendownFerreira/deployer`. Binário: `deployer`. `CGO_ENABLED=0`.
- Plataformas de release: `windows/amd64`, `windows/arm64`, `linux/amd64`, `linux/arm64`, `darwin/amd64`, `darwin/arm64`.
- Sem rastro de IA: nenhum `CLAUDE.md`, `AGENTS.md`, `.claude/` ou `.agents/` no repositório, e nenhuma linha `Co-Authored-By` ou rodapé de ferramenta em commits e PRs. A exceção é `skill/SKILL.md` (§7.9), que é produto.
- Caminhos relativos sempre com `/`, no manifesto, no plano e na saída.
- Segredos (senha, passphrase) nunca vão para log, `--json`, manifesto nem mensagem de erro.
- Códigos de saída: `0` sucesso, `1` erro, `2` erro de configuração, `3` lock ocupado.
- Padrões: `keep` = 5, `concurrency` = 8 (sftp/local) e 4 (ftp), porta 22 (sftp) e 21 (ftp), `tls` = `explicit`, permissões padrão `file` 0644 e `dir` 0755.
- Validade do lock: 30 min. Linhas mantidas no `deploys.log`: 200. Cache da checagem de versão: 24 h. Timeout da checagem: 2 s.
- Sempre excluídos: `deployer.json` e `.git/`.
- Testes: `go test ./...`. Uma tarefa: `go test ./internal/<pacote>/ -run <Nome> -v`. Os comandos ainda não foram rodados (não existe código); a forma é a padrão do Go 1.27.

## Foco de revisão

Situações que o design implica mas que nenhum teste "natural" cobriria. Cada uma tem teste na tarefa que é dona do código:

1. **Destino com milhares de arquivos excluídos** (uploads, cache): a listagem não desce neles. O teste está na Tarefa 7 (`TestListPrunesExcludedDirs`).
2. **`push` interrompido no meio** (rede caiu): o próximo `push` continua sem reenviar o que já foi e sem perder o rastreio das deleções. Teste na Tarefa 11 (`TestPartialFailureManifest`).
3. **Dois `push` simultâneos no mesmo alvo** (dois agentes): um falha com código 3 e mostra quem segura o lock. Teste na Tarefa 6 (`TestLockHeld`) e na Tarefa 12 (`TestPushExitCodeLocked`).
4. **Certificado FTPS inválido ou host SSH desconhecido:** falha com mensagem clara e sem nenhum modo que ignore a verificação. Testes na Tarefa 8 (`TestUnknownHostFails`) e na Tarefa 9 (`TestTLSBadCertFails`).
5. **`push` por agente sem TTY e sem `--yes`:** falha na hora, sem travar esperando resposta. Teste na Tarefa 12 (`TestPushNoTTYNoYes`).

---

### Task 1: Esqueleto, versão e CI

**Arquivos:**
- Criar: `go.mod`, `cmd/deployer/main.go`, `internal/buildinfo/buildinfo.go`, `.gitignore`, `.github/workflows/ci.yml`. O `LICENSE` entra na Tarefa 16.
- Teste: `internal/buildinfo/buildinfo_test.go`

**Interfaces:**
- Produz:
  - `buildinfo.Version`, `buildinfo.Commit`, `buildinfo.Date`: `string` com valores padrão `"dev"`, `""`, `""`, preenchidos por `-ldflags -X`.
  - `func buildinfo.String() string`: devolve `"deployer <Version> (<Commit>, <Date>)"`, ou `"deployer dev"` quando `Commit` está vazio.

- [ ] **Passo 1:** `go mod init github.com/BrendownFerreira/deployer`. O `.gitignore` contém `/dist/` e `/deployer` e `/deployer.exe`.
- [ ] **Passo 2: teste que falha**

```go
func TestStringDev(t *testing.T) {
	if got := String(); got != "deployer dev" { t.Fatalf("got %q", got) }
}
func TestStringRelease(t *testing.T) {
	Version, Commit, Date = "1.2.0", "abc1234", "2026-12-18"
	t.Cleanup(func() { Version, Commit, Date = "dev", "", "" })
	if got := String(); got != "deployer 1.2.0 (abc1234, 2026-12-18)" { t.Fatalf("got %q", got) }
}
```

- [ ] **Passo 3:** `go test ./internal/buildinfo/ -v`. Esperado: FAIL (pacote sem a função).
- [ ] **Passo 4:** implementar `String()`. O `main.go` por enquanto só imprime `buildinfo.String()` quando o argumento é `version` e sai com 0. Ele é substituído na Tarefa 12.
- [ ] **Passo 5:** `go test ./... -v`. Esperado: PASS.
- [ ] **Passo 6:** `ci.yml` roda em `push` e `pull_request`, com matriz `ubuntu-latest`, `windows-latest` e `macos-latest`, e os passos `actions/setup-go` (go-version-file: go.mod), `go vet ./...` e `go test ./...`.
- [ ] **Passo 7:** commit `chore: esqueleto do módulo, versão e CI`.

---

### Task 2: Padrões de exclusão (`internal/match`)

**Arquivos:** criar `internal/match/match.go`. Teste: `internal/match/match_test.go`.

**Interfaces:**
- Produz:
  - `func match.New(patterns []string) (*Matcher, error)`: erro em padrão inválido, com o índice e o texto do padrão.
  - `func (m *Matcher) Excluded(rel string, isDir bool) bool`: `rel` relativo com `/`, sem barra inicial.
  - `func (m *Matcher) Rule(rel string, isDir bool) string`: o padrão que decidiu, ou `""`. É usado pelo `explain`.

Semântica (§5.2), implementada sobre `doublestar.Match`:
- Padrão sem `/` no meio casa em qualquer nível (`*.log` casa `a/b/x.log`).
- Padrão com `/` no início ou no meio é ancorado na raiz.
- `/` final casa só pastas.
- `!` reinclui. O último padrão que casa vence.
- Caminho cuja pasta-mãe está excluída fica excluído, e `!` não o reinclui.
- `New` sempre acrescenta `deployer.json` (ancorado) e `.git/` **antes** dos padrões do usuário.

- [ ] **Passo 1: teste de tabela que falha**, `TestExcluded`, com os casos `{padrões, rel, isDir, esperado}`:
  - `{"node_modules/"}`, `"node_modules"`, dir → true
  - `{"node_modules/"}`, `"a/node_modules"`, dir → true
  - `{"node_modules/"}`, `"node_modules"`, file → false
  - `{"storage/logs/*"}`, `"storage/logs"`, dir → **false**
  - `{"storage/logs/*"}`, `"storage/logs/laravel.log"`, file → true
  - `{"*.log", "!keep.log"}`, `"keep.log"`, file → false
  - `{"cache/", "!cache/x"}`, `"cache/x"`, file → **true** (pasta-mãe excluída)
  - `{"/.env"}`, `"sub/.env"`, file → false
  - `{".env"}`, `"sub/.env"`, file → true
  - `{}`, `"deployer.json"`, file → true
  - `{}`, `".git/HEAD"`, file → true
  - `{}`, `"sub/deployer.json"`, file → false

  Também: `TestRule` (`{"*.log"}` em `"a.log"` → `"*.log"`) e `TestNewInvalid` (`{"a/[b"}` → erro contendo `a/[b`).
- [ ] **Passo 2:** `go test ./internal/match/ -v`. Esperado: FAIL.
- [ ] **Passo 3:** implementar. Para a regra da pasta-mãe: `Excluded` confere cada prefixo de pasta de `rel` antes do próprio `rel`.
- [ ] **Passo 4:** `go test ./internal/match/ -v`. Esperado: PASS.
- [ ] **Passo 5:** commit `feat(match): exclusão no estilo gitignore`.

---

### Task 3: Configuração e JSON Schema (`internal/config`, `schema/`)

**Arquivos:**
- Criar: `schema/deployer.schema.json`, `schema/schema.go` (`package schema`, `//go:embed deployer.schema.json`, `var JSON []byte`), `internal/config/config.go`
- Teste: `internal/config/config_test.go`, `internal/config/testdata/*.json`

**Interfaces:**
- Produz:

```go
type Permissions struct {
	Preset   string                     `json:"preset,omitempty"`
	Defaults *ModePair                  `json:"defaults,omitempty"`
	Rules    []Rule                     // decodificado de um objeto JSON preservando a ordem das chaves
}
type ModePair struct{ File, Dir string } // json "file", "dir"
type Rule struct{ Pattern string; Value RuleValue }
type RuleValue struct{ Both, File, Dir string } // string → Both; objeto → File/Dir
type Target struct {
	Name, Type, Host, User, Path, Key, PassphraseEnv, PasswordEnv, TLS, StateDir string
	Port, Keep, Concurrency int
	Exclude     []string
	Permissions *Permissions
}
type Config struct {
	Dir         string // pasta absoluta do deployer.json
	Source      string // absoluto, já resolvido
	Exclude     []string
	Permissions *Permissions
	Targets     map[string]*Target
}
func Load(path string) (*Config, error)            // valida contra schema.JSON e aplica os padrões
func (c *Config) Target(name string) (*Target, error)
func (c *Config) Excludes(t *Target) []string      // raiz + alvo
var ErrConfig = errors.New("config")               // todo erro de Load/Target embrulha este (vira código 2)
```

- O schema segue a §5.1 e a §5.4, com `additionalProperties: false` em todo objeto.
  - `type` ∈ {sftp, ftp, local}; `tls` ∈ {explicit, implicit, none}.
  - Valores de modo: string casando `^(0?[0-7]{3,4}|[ugoa]*[+\-=][rwxst]+(,[ugoa]*[+\-=][rwxst]+)*)$`, ou um objeto `{file?, dir?}`.
  - Obrigatórios: `targets.*.type` e `path`; `host` e `user` quando o `type` não é `local` (`if/then`); `preset` ∈ {laravel}.
- Padrões aplicados em `Load`: os valores das Restrições globais. `Name` recebe a chave do mapa.
- As chaves de `rules` precisam manter a ordem do arquivo: um `UnmarshalJSON` próprio com `json.Decoder.Token()`.

- [ ] **Passo 1: testes que falham**
  - `TestLoadDefaults`: `testdata/min.json` com um alvo sftp sem porta → `Port==22`, `Keep==5`, `Concurrency==8`, `Source` igual à pasta do arquivo.
  - `TestLoadFTPDefaults`: → `Port==21`, `Concurrency==4`, `TLS=="explicit"`.
  - `TestUnknownField`: `{"targets":{"a":{"type":"local","path":"/x","hots":"y"}}}` → `errors.Is(err, ErrConfig)` e a mensagem contém `hots`.
  - `TestRulesOrder`: `rules` `{"b/**":"g+w","a":"+x","c":{"dir":"2775"}}` → `Rules[0].Pattern=="b/**"`, `Rules[1].Pattern=="a"`, `Rules[2].Value.Dir=="2775"`.
  - `TestBadMode`: `"rules":{"x":"0999"}` → erro.
  - `TestTargetMissing`: `c.Target("nope")` → `ErrConfig`, e a mensagem lista os alvos existentes.
- [ ] **Passo 2:** `go test ./internal/config/ -v`. Esperado: FAIL.
- [ ] **Passo 3:** implementar o schema e `Load`. A validação compila `schema.JSON` com `jsonschema/v6` uma vez (`sync.Once`); depois vem `json.Unmarshal` nas structs.
- [ ] **Passo 4:** `go test ./internal/config/ -v`. Esperado: PASS.
- [ ] **Passo 5:** commit `feat(config): deployer.json com JSON Schema embutido`.

---

### Task 4: Permissões (`internal/perm`)

**Arquivos:** criar `internal/perm/perm.go`. Teste: `internal/perm/perm_test.go`.

**Interfaces:**
- Consome: `config.Permissions` e `config.Rule` (Tarefa 3).
- Produz:

```go
type Resolver struct{ /* ... */ }
func New(root, target *config.Permissions) (*Resolver, error) // a raiz e depois o alvo; preset desconhecido → erro
func (r *Resolver) Mode(rel string, isDir bool) uint32        // bits unix 07777
type Step struct{ Source, Pattern, Value string; Result uint32 } // Source: "defaults" | "preset:laravel" | "rules"
func (r *Resolver) Explain(rel string, isDir bool) []Step
```

- Ordem (§5.4): defaults (0644/0755, ou `defaults` da raiz e depois do alvo), as regras do preset e as `rules` da raiz e do alvo, na ordem escrita. Casamento de padrão com a mesma semântica do `match` (Tarefa 2), via `match.New([]string{pattern}).Excluded`.
- Preset `laravel`, nesta ordem: `/storage/` → `g+w`, `storage/**` → `g+w`, `/bootstrap/cache/` → `g+w`, `bootstrap/cache/**` → `g+w`, `/artisan` → `+x`. (Como no gitignore, `a/**` casa só o conteúdo de `a`, não a pasta; por isso a pasta entra com regra própria.)
- Notação relativa: `who` vazio equivale a `a`; `+` liga, `-` desliga, `=` define os bits de `who`; letras `r w x s t`. Octal fixa o valor. `RuleValue.Both` vale para os dois tipos; `File`/`Dir` só para o tipo correspondente.

- [ ] **Passo 1: testes que falham** (`TestMode`, de tabela, com preset `laravel` e sem regras extras):
  - `"storage"` dir → `0o775`
  - `"storage/logs"` dir → `0o775`
  - `"storage/app/x.txt"` file → `0o664`
  - `"artisan"` file → `0o755`
  - `"public/index.php"` file → `0o644`
  - `"public"` dir → `0o755`

  Mais:
  - `TestObjectValue`: regra `"public/uploads/**": {dir:"2775", file:"0664"}` → `"public/uploads/a"` dir = `0o2775`, file = `0o664`.
  - `TestOctalResets`: regras `["x","g+w"]` e depois `["x","0600"]` → `0o600`.
  - `TestTargetAfterRoot`: raiz `"a"→"0600"` e alvo `"a"→"g+r"` → `0o640`.
  - `TestExplain`: o `Explain("artisan", false)` do laravel tem os passos `defaults` (0644) e `preset:laravel` (`artisan`, `+x`, 0755).
  - `TestUnknownPreset` → erro.
- [ ] **Passo 2:** `go test ./internal/perm/ -v`. Esperado: FAIL.
- [ ] **Passo 3:** implementar.
- [ ] **Passo 4:** `go test ./internal/perm/ -v`. Esperado: PASS.
- [ ] **Passo 5:** commit `feat(perm): permissões relativas, octais e preset laravel`.

---

### Task 5: Manifesto e varredura da origem (`internal/manifest`, `internal/scan`, `internal/paths`)

**Arquivos:**
- Criar: `internal/manifest/manifest.go`, `internal/paths/paths.go`, `internal/scan/scan.go`, `internal/scan/hashcache.go`
- Teste: `internal/manifest/manifest_test.go`, `internal/scan/scan_test.go`, `internal/paths/paths_test.go`

**Interfaces:**
- Consome: `match.Matcher` (Tarefa 2) e `perm.Resolver` (Tarefa 4).
- Produz:

```go
// manifest
type Kind string // "file" | "dir"
type Entry struct {
	Path   string    `json:"path"`
	Kind   Kind      `json:"type"`
	Size   int64     `json:"size,omitempty"`
	Hash   string    `json:"hash,omitempty"`
	Mode   string    `json:"mode"`              // "0664"
	RSize  int64     `json:"rsize,omitempty"`
	RMTime time.Time `json:"rmtime,omitzero"`
	MTime  time.Time `json:"-"`                 // mtime local, só para o cache de hash
}
type Manifest struct {
	Format  int       `json:"format"` // 1
	Hash    string    `json:"hash"`   // "xxh3-128"
	Created time.Time `json:"created"`
	Origin  string    `json:"origin"` // hostname
	Entries []Entry   `json:"entries"`
}
func (m *Manifest) Index() map[string]*Entry
func ModeString(uint32) string; func ParseMode(string) (uint32, error)

// paths
func StateDir() (string, error) // windows %LOCALAPPDATA%\deployer\state; darwin ~/Library/Application Support/deployer/state; outros $XDG_STATE_HOME/deployer, com fallback ~/.local/state/deployer
func CacheDir() (string, error) // os.UserCacheDir()/deployer

// scan
type Result struct{ Entries []manifest.Entry; Warnings []string }
func Scan(ctx context.Context, src string, m *match.Matcher, r *perm.Resolver, cacheFile string) (Result, error)
var ErrCaseCollision = errors.New("case collision")
```

- `Scan` usa `filepath.WalkDir` e não desce em pastas excluídas.
  - Symlinks não são seguidos: entram em `Warnings` como `"symlink ignorado: <rel>"`.
  - Calcula o hash de arquivos num pool de `runtime.NumCPU()` (xxh3 Hash128, hex).
  - O cache em `cacheFile` (JSON `path → {size, mtime_ns, hash}`) evita recalcular quando tamanho e mtime são iguais, e é regravado ao fim.
  - `Mode` vem de `r.Mode`. A raiz não entra como entrada. A saída é ordenada por `Path`.
  - Dois caminhos iguais ignorando a caixa → erro embrulhando `ErrCaseCollision`, com os dois nomes.

- [ ] **Passo 1: testes que falham**
  - `TestScanBasic`: árvore temporária com `a.txt`, `storage/logs/x.log`, `.git/HEAD`, `deployer.json` e exclude `storage/logs/*` → as entradas são exatamente `a.txt` (file), `storage` (dir) e `storage/logs` (dir).
  - `TestScanHashCache`: dois `Scan` seguidos com o mesmo `cacheFile` dão o mesmo hash. Trocar o conteúdo mantendo o tamanho e com um mtime novo muda o hash.
  - `TestScanCaseCollision` (pula com `t.Skip` quando o sistema de arquivos da pasta temporária não diferencia caixa): `A.txt` e `a.txt` → `errors.Is(err, ErrCaseCollision)`.
  - `TestScanSymlinkWarning` (pula no Windows sem privilégio de symlink) → `Warnings[0] == "symlink ignorado: link"`.
  - `TestManifestRoundTrip`: grava e lê → igual, e `Format==1`.
- [ ] **Passo 2:** `go test ./internal/manifest/ ./internal/scan/ ./internal/paths/ -v`. Esperado: FAIL.
- [ ] **Passo 3:** implementar.
- [ ] **Passo 4:** repetir o comando. Esperado: PASS.
- [ ] **Passo 5:** commit `feat(scan): varredura da origem com hash em cache`.

---

### Task 6: Contrato de transporte, transporte local e estado (`internal/transport`, `internal/transport/local`, `internal/state`)

**Arquivos:**
- Criar: `internal/transport/transport.go`, `internal/transport/contract/contract.go` (suíte reutilizável), `internal/transport/local/local.go`, `internal/state/state.go`, `internal/state/lock.go`
- Teste: `internal/transport/local/local_test.go`, `internal/state/state_test.go`

**Interfaces:**
- Produz:

```go
// transport
type Info struct {
	Path string // relativo à raiz listada, com "/"
	Dir, Symlink bool
	Size  int64
	MTime time.Time; HasMTime bool
	Mode  uint32;    HasMode bool
}
type Caps struct{ MTime, Chmod bool; Parallel int }
type Transport interface {
	Caps() Caps
	Home(ctx context.Context) (string, error)                    // ErrUnsupported quando não há
	List(ctx context.Context, root string, prune func(rel string, dir bool) bool) ([]Info, error) // root ausente → vazio, sem erro
	Stat(ctx context.Context, p string) (Info, error)            // ausente → fs.ErrNotExist
	Read(ctx context.Context, p string) (io.ReadCloser, error)
	Write(ctx context.Context, p string, r io.Reader, mode uint32) error // atômico: p+".deployer-tmp" e rename; mode 0 = padrão do servidor
	Chmod(ctx context.Context, p string, mode uint32) error      // ErrUnsupported
	Mkdir(ctx context.Context, p string) error                   // como MkdirAll
	Remove(ctx context.Context, p string) error                  // arquivo, symlink ou pasta vazia
	Close() error
}
var ErrUnsupported = errors.New("unsupported")
func Join(elem ...string) string // path.Join; os caminhos de transporte são sempre "/"

// contract
func Run(t *testing.T, newT func(t *testing.T) (transport.Transport, string /*raiz de teste*/))

// local
func New(concurrency int) transport.Transport // os caminhos com "/" são convertidos por filepath.FromSlash; Home → os.UserHomeDir

// state
type Location struct{ T transport.Transport; Dir string; Remote bool; Warning string }
func TargetID(t *config.Target) string // 12 primeiros hex do sha256 de type+"\x00"+host+"\x00"+port+"\x00"+path
func Locate(ctx context.Context, tg *config.Target, remote transport.Transport) (Location, error)
func Latest(ctx context.Context, l Location) (*manifest.Manifest, error) // nil, nil quando não há
func Save(ctx context.Context, l Location, m *manifest.Manifest, keep int) error // grava manifest-<UTC 20060102T150405Z>.json e apaga os excedentes
func AppendLog(ctx context.Context, l Location, line any) error         // JSON por linha, mantém as últimas 200
type LockInfo struct{ Host string; PID int; Time time.Time; Token string }
type ErrLocked struct{ Info LockInfo }                                   // implementa error
func Acquire(ctx context.Context, l Location, force bool) (release func(), stale *LockInfo, err error)
func Peek(ctx context.Context, l Location) (*LockInfo, error) // nil, nil quando não há lock; o `plan` usa para avisar

```

- Regras do `Locate` (§6.1):
  - `StateDir != ""` → `Location{T: remote, Dir: Join(StateDir, id), Remote: true}`.
  - sftp → `Dir: Join(home, ".local/state/deployer", id)`. Se `Home` falhar, cai no próximo caso com `Warning`.
  - Demais → `T: local.New(1)`, `Dir: Join(filepath.ToSlash(paths.StateDir()), id)`, `Warning: "estado guardado só nesta máquina"`.
- Regras do `Acquire`:
  - Lock existente com menos de 30 min e `!force` → `ErrLocked`.
  - Lock com mais de 30 min → devolve `stale` e segue.
  - Para pegar o lock, grava `{host, pid, time, token aleatório}`, relê e confere o token. Se o token for outro, outro processo venceu → `ErrLocked`.
  - O `release` apaga o arquivo `lock`.
  - `// shortcut: lock gravar-e-reler tem janela de corrida curta; trocar por criação exclusiva onde o transporte suportar, se houver colisão real.`

- [ ] **Passo 1: suíte de contrato** em `contract.Run`, subtestes:
  - `WriteReadRoundTrip`
  - `WriteIsAtomicName`: depois do `Write`, nenhum `*.deployer-tmp` aparece no `List`.
  - `WriteOverwrites`
  - `MkdirNested`
  - `RemoveFileAndEmptyDir`
  - `RemoveNonEmptyDirFails`
  - `StatNotExist`: `errors.Is(err, fs.ErrNotExist)`.
  - `ListRecursiveRelPaths`: o resultado tem `a`, `d` (Dir) e `d/b`, todos com `/`.
  - `ListPrunesExcludedDirs`: prune devolve true para `d` → nem `d` nem `d/b` aparecem. **Esse é o teste do Foco de revisão 1.**
  - `ListMissingRootEmpty`
  - `ChmodWhenSupported`: quando `Caps().Chmod`, `Chmod(0o640)` e depois `Stat` → `Mode==0o640`; sem suporte → `ErrUnsupported`. No Windows o local devolve `ErrUnsupported`.
- [ ] **Passo 2:** `local_test.go` chama `contract.Run` com `t.TempDir()`. Testes do `state`:
  - `TestSaveRotates`: 7 `Save` com `keep` 5 → 5 arquivos, e `Latest` devolve o último.
  - `TestAppendLogTrims`: 205 linhas → 200, e a primeira restante é a de número 6.
  - `TestLockHeld`: `Acquire` duas vezes → a segunda dá `ErrLocked`, com `Info.PID == os.Getpid()`. **Foco de revisão 3.**
  - `TestLockStale`: lock com `Time` de 31 min atrás → `stale != nil` e `err == nil`.
  - `TestLocateFTPLocal`: alvo ftp → `Remote == false` e `Warning != ""`.
  - `TestTargetIDStable`: valor fixo para uma entrada fixa (o executor grava o valor na primeira execução e ele vira a constante do teste).
- [ ] **Passo 3:** `go test ./internal/transport/... ./internal/state/ -v`. Esperado: FAIL.
- [ ] **Passo 4:** implementar.
- [ ] **Passo 5:** repetir o comando. Esperado: PASS.
- [ ] **Passo 6:** commit `feat(transport,state): contrato, transporte local e estado com rotação e lock`.

---

### Task 7: Transporte SFTP (`internal/transport/sftp`)

**Arquivos:**
- Criar: `internal/transport/sftp/sftp.go`, `internal/transport/sftp/auth.go`, `internal/transport/sftp/hostkey.go`, `internal/transport/sftp/agent_unix.go`, `internal/transport/sftp/agent_windows.go`
- Teste: `internal/transport/sftp/sftp_test.go`, `internal/transport/sftp/testserver_test.go`

**Interfaces:**
- Consome: `transport.Transport` e `contract.Run` (Tarefa 6), `config.Target` (Tarefa 3).
- Produz:

```go
type Options struct {
	AcceptNewHost  bool
	KnownHostsPath string           // padrão ~/.ssh/known_hosts
	Getenv         func(string) string // padrão os.Getenv; injetável em teste
	HomeDir        string           // padrão os.UserHomeDir(); de onde vêm as chaves padrão
}
func Dial(ctx context.Context, tg *config.Target, o Options) (transport.Transport, error)
type ErrUnknownHost struct{ Host, Fingerprint string } // a mensagem sugere --accept-new-host
```

- Ordem da autenticação (§5.3):
  1. `tg.Key`, com passphrase de `Getenv(tg.PassphraseEnv)`;
  2. `Getenv("DEPLOYER_SSH_KEY")`;
  3. o agente SSH: `SSH_AUTH_SOCK` no Unix, `\\.\pipe\openssh-ssh-agent` via go-winio no Windows;
  4. `~/.ssh/id_ed25519`, `id_ecdsa` e `id_rsa`, os que existirem e não pedirem passphrase;
  5. `Getenv(tg.PasswordEnv)`.

  Tudo vai numa única lista de `ssh.AuthMethod`. Chave com passphrase sem a variável correspondente é pulada com aviso.
- Host key: `knownhosts.New`. Host desconhecido:
  - com `AcceptNewHost`, acrescenta a linha (`knownhosts.Line`) e segue;
  - sem, devolve `ErrUnknownHost` com a impressão SHA256.

  Host conhecido com chave diferente → erro de `knownhosts`, sem fallback.
- `Caps{MTime: true, Chmod: true, Parallel: tg.Concurrency}`. `Home` = `client.RealPath(".")`. `Write` faz create do tmp, `io.Copy`, `Chmod` quando mode≠0 e `PosixRename` (fallback: `Rename` precedido de `Remove`).

- [ ] **Passo 1: servidor de teste** (`testserver_test.go`): um `ssh.ServerConfig` com chave de host gerada (ed25519) e autenticação por chave pública e por senha, aceitando o subsistema `sftp`.
  - Com `sftp.NewRequestServer(ch, sftp.InMemHandler())` em todos os sistemas.
  - Com `sftp.NewServer(ch, sftp.WithServerWorkingDirectory(tmp))` fora do Windows, para o `ChmodWhenSupported`.
- [ ] **Passo 2: testes que falham**
  - `TestContractInMem`: `contract.Run`, pulando `ChmodWhenSupported` porque o InMem não persiste modo. Se o InMem persistir, remover o pulo.
  - `TestContractRealFS`: `!windows`.
  - `TestUnknownHostFails`: `known_hosts` vazio e `AcceptNewHost=false` → `errors.As(err, &ErrUnknownHost{})`. **Foco de revisão 4.**
  - `TestAcceptNewHostWrites`: depois do `Dial`, o arquivo `known_hosts` tem 1 linha.
  - `TestAuthKeyFromConfig`
  - `TestAuthEnvKey`: `Getenv` devolve o caminho em `DEPLOYER_SSH_KEY`.
  - `TestAuthPasswordEnv`
  - `TestSecretNotInError`: a senha errada `"s3cr3t"` não aparece em `err.Error()`.
- [ ] **Passo 3:** `go test ./internal/transport/sftp/ -v`. Esperado: FAIL.
- [ ] **Passo 4:** implementar.
- [ ] **Passo 5:** repetir. Esperado: PASS.
- [ ] **Passo 6:** commit `feat(sftp): transporte SFTP com cadeia de autenticação e known_hosts`.

---

### Task 8: Transporte FTP/FTPS (`internal/transport/ftp`)

**Arquivos:** criar `internal/transport/ftp/ftp.go` e `internal/transport/ftp/pool.go`. Teste: `internal/transport/ftp/ftp_test.go`.

**Interfaces:**
- Consome: as mesmas da Tarefa 7.
- Produz: `func Dial(ctx context.Context, tg *config.Target, getenv func(string) string) (transport.Transport, error)`.

- Um pool de `tg.Concurrency` conexões `jlaffaye/ftp`, criadas sob demanda.
  - `tls`: `explicit` → `ftp.DialWithExplicitTLS`; `implicit` → `ftp.DialWithTLS`; `none` → texto puro, com aviso devolvido por `Warnings() []string` (método extra; a CLI checa por type assertion).
  - TLS com `ServerName = tg.Host` e verificação normal. Não existe opção de ignorar o certificado.
- `Caps.MTime` = o servidor anuncia `MLST` no `FEAT` (`conn.IsGetTimeSupported()`/`IsTimePreciseInList()`). `Caps.Chmod` começa true e vira false no primeiro `SITE CHMOD` recusado (o aviso sai uma vez). `Home` → `ErrUnsupported`.
- `Write`: `Stor` no tmp e `Rename`. Se o rename falhar e o destino existir: `Delete` e `Rename` de novo, registrando `"rename não atômico: <p>"` em `Warnings()`.

- [ ] **Passo 1: servidor de teste** com `ftpserverlib`, driver sobre `afero.NewBasePathFs(afero.NewOsFs(), tmp)`, e uma variante TLS com certificado autoassinado gerado no teste.
- [ ] **Passo 2: testes que falham**
  - `TestContract`: `contract.Run`; a conexão do cliente no teste confia na CA gerada.
  - `TestTLSBadCertFails`: servidor TLS e cliente sem a CA → erro contendo `certificate`. **Foco de revisão 4.**
  - `TestTLSNoneWarns`: `Warnings()` contém `tls none`.
  - `TestRenameFallback`: driver que recusa renomear por cima → o arquivo final tem o conteúdo novo e `Warnings()` tem `rename não atômico`.
- [ ] **Passo 3:** `go test ./internal/transport/ftp/ -v`. Esperado: FAIL.
- [ ] **Passo 4:** implementar.
- [ ] **Passo 5:** repetir. Esperado: PASS.
- [ ] **Passo 6:** commit `feat(ftp): transporte FTP/FTPS com pool e fallbacks`.

---

### Task 9: Conexão por tipo (`internal/connect`)

**Arquivos:** criar `internal/connect/connect.go`. Teste: `internal/connect/connect_test.go`.

**Interfaces:** produz `func Open(ctx context.Context, tg *config.Target, acceptNewHost bool) (transport.Transport, error)`, que despacha para `local.New`, `sftp.Dial` ou `ftp.Dial`. Para `local`, a raiz é o próprio `tg.Path`.

- [ ] **Passo 1:** teste `TestOpenLocal` (um alvo `local` abre e lista uma pasta temporária) e `TestOpenUnknownType` (→ erro).
- [ ] **Passo 2:** `go test ./internal/connect/ -v`. FAIL → implementar → PASS.
- [ ] **Passo 3:** commit `feat(connect): fábrica de transporte por tipo`.

---

### Task 10: Plano (`internal/plan`)

**Arquivos:** criar `internal/plan/plan.go`. Teste: `internal/plan/plan_test.go`.

**Interfaces:**
- Consome: `manifest.Entry` e `manifest.Manifest` (Tarefa 5), `transport.Info` e `transport.Caps` (Tarefa 6).
- Produz:

```go
type Input struct {
	Local  []manifest.Entry
	Prev   *manifest.Manifest           // nil = primeiro deploy
	Remote map[string]transport.Info    // listagem já podada pelo exclude
	Caps   transport.Caps
	Mirror bool
}
type Chmod struct{ Path string; Mode uint32; Dir bool }
type Plan struct {
	FirstDeploy          bool
	Mkdir                []string   // da mais rasa para a mais funda
	Upload               []string
	Chmod                []Chmod
	Delete               []string   // arquivos e symlinks
	RemoveDir            []string   // da mais funda para a mais rasa
	Drift                []string
	Foreign              []string
	UntrackedOverwritten []string
}
func Build(in Input) Plan // função pura, listas ordenadas
func (p Plan) Empty() bool
```

- Arquivos: a tabela da §7.3, linha por linha. O "stat igual ao gravado" compara `Size == RSize` e, quando `Caps.MTime && HasMTime`, também `MTime.Equal(RMTime)`.
- Pastas:
  - Local ausente no Remote → `Mkdir`.
  - Pasta no Prev, ausente no Local e presente no Remote → `RemoveDir`.
- Chmod: só quando `Caps.Chmod`.
  - Entrada local que não vai ser enviada e cujo modo desejado ≠ `Prev.Mode` → `Chmod`.
  - Ou com `Remote.HasMode` e `Remote.Mode ≠ desejado` → `Chmod` + `Drift`.
  - Arquivo enviado não entra em `Chmod`: o modo vai no `Write`.
- Estrangeiro: presente no Remote e ausente de Local e de Prev.
  - Com `Mirror` → `Delete` (arquivo ou symlink) ou `RemoveDir` (pasta).
  - Sem `Mirror` → só `Foreign`.
- `Prev == nil`: `FirstDeploy = true`, nenhum `Delete`/`RemoveDir` além do `Mirror`, e cada arquivo local presente no Remote vai em `UntrackedOverwritten`.

- [ ] **Passo 1: testes que falham**, um por linha da tabela da §7.3, nomeados pela linha:
  - `TestNewFile`
  - `TestChangedHash`
  - `TestUnchanged`
  - `TestDriftStat` (mesmo hash e `Remote.Size ≠ RSize` → `Upload` e `Drift` contêm o caminho)
  - `TestDriftMissing`
  - `TestDeleteOwned`
  - `TestOwnedAlreadyGone` (nenhuma ação, e o caminho fora de todas as listas)
  - `TestForeignKept`
  - `TestForeignMirror`
  - `TestUntrackedOverwritten`

  Mais:
  - `TestFirstDeployNoDeletes`
  - `TestFTPSizeOnly` (`Caps.MTime=false`, mtime diferente e tamanho igual → sem ação)
  - `TestMkdirOrder` (`a`, `a/b` em ordem)
  - `TestRemoveDirOrder` (`a/b` antes de `a`)
  - `TestChmodRuleChange` (Prev `0644`, desejado `0664` → `Chmod{Mode:0o664}` sem `Drift`)
  - `TestChmodDriftRemote` (`Remote.Mode 0600` → `Chmod` + `Drift`)
  - `TestNoChmodWhenUnsupported`
  - `TestRemoteSymlinkNotDeleted` (symlink estrangeiro sem mirror → só `Foreign`)
- [ ] **Passo 2:** `go test ./internal/plan/ -v`. Esperado: FAIL.
- [ ] **Passo 3:** implementar.
- [ ] **Passo 4:** repetir. Esperado: PASS.
- [ ] **Passo 5:** commit `feat(plan): diff entre origem, manifesto e destino`.

---

### Task 11: Aplicação do plano (`internal/apply`)

**Arquivos:** criar `internal/apply/apply.go`. Teste: `internal/apply/apply_test.go`.

**Interfaces:**
- Consome: `plan.Plan` (Tarefa 10), `transport.Transport` (Tarefa 6), `manifest` (Tarefa 5).
- Produz:

```go
type Failure struct{ Path, Op, Err string }
type Result struct{ Uploaded, Deleted, Chmodded []string; Failed []Failure; Warnings []string }
type Params struct {
	T          transport.Transport
	Root       string            // tg.Path
	Src        string            // origem absoluta
	Plan       plan.Plan
	Local      []manifest.Entry
	Prev       *manifest.Manifest
	Remote     map[string]transport.Info
	Concurrency int
	Progress   func(op, path string) // pode ser nil
}
func Run(ctx context.Context, p Params) (Result, *manifest.Manifest)
```

- Ordem: `Mkdir(Root)` → `Mkdir` (sequencial) → `Upload` (`Concurrency` workers, `Write` com o modo de `perm`) → `Chmod` → `Delete` → `RemoveDir` (a falha vira `Warning`, não `Failure`).
- Depois de cada upload bem-sucedido, um `Stat` preenche `RSize`/`RMTime` da entrada.
- O manifesto novo é montado assim:
  - entradas locais enviadas com sucesso: com o stat novo;
  - entradas locais não enviadas: com `RSize`/`RMTime` copiados do Prev, ou do Remote quando não estão no Prev;
  - upload que falhou: a entrada do Prev, se existir; senão fica fora;
  - `Delete` ou `RemoveDir` que falhou: a entrada do Prev é mantida.
- O `Run` nunca devolve erro: tudo vai em `Result`. Quem chama decide o código de saída.

- [ ] **Passo 1: testes que falham** (transporte local e pastas temporárias):
  - `TestApplyEndToEnd`: primeiro deploy de `a.txt` e `d/b.txt` → existem no destino e o manifesto tem 3 entradas (`a.txt`, `d`, `d/b.txt`).
  - `TestApplyDeletes`: remove `a.txt` da origem, faz `plan` e `apply` → some do destino e do manifesto.
  - `TestPartialFailureManifest`: transporte que falha o `Write` de `b.txt` → `Failed` tem `b.txt`; o manifesto não tem `b.txt` (era novo) e tem `a.txt`; um segundo `Run` com o transporte normal envia só `b.txt`. **Foco de revisão 2.**
  - `TestFailedDeleteKeepsEntry`
  - `TestConcurrencyBound`: transporte instrumentado → o máximo de `Write` simultâneos ≤ `Concurrency`.
- [ ] **Passo 2:** `go test ./internal/apply/ -v`. Esperado: FAIL.
- [ ] **Passo 3:** implementar.
- [ ] **Passo 4:** repetir. Esperado: PASS.
- [ ] **Passo 5:** commit `feat(apply): execução do plano com manifesto parcial`.

---

### Task 12: CLI (`internal/cli`, `cmd/deployer`)

**Arquivos:**
- Criar: `internal/cli/cli.go` (despacho e flags globais), `internal/cli/run.go` (`plan`/`push`), `internal/cli/output.go` (texto e JSON), `internal/cli/cmds.go` (`init`, `validate`, `explain`, `version`), `internal/cli/example.json` (embutido, usado pelo `init`)
- Modificar: `cmd/deployer/main.go` (vira `os.Exit(cli.Main(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))`)
- Teste: `internal/cli/cli_test.go`

**Interfaces:**
- Consome: todas as anteriores.
- Produz:

```go
func Main(args []string, stdin io.Reader, stdout, stderr io.Writer) int
type Env struct{ IsTTY func() bool; Getenv func(string) string; Now func() time.Time } // injetável nos testes via MainEnv
func MainEnv(args []string, stdin io.Reader, stdout, stderr io.Writer, env Env) int
```

- Comandos e flags (§7.1). Cada subcomando tem um `flag.FlagSet` com as globais `-c/--config`, `--json` e `-v/--verbose`.
  - `push`: `--yes`, `--mirror`, `--accept-new-host`, `--dry-run`, `--force-unlock`.
  - `explain`: `<caminho> [--target nome]`.
  - `version`: `--check`.
- Fluxo de `plan` e `push`: config → `match` → `perm` → `scan` → `connect.Open` → `state.Locate` → (só no push) `state.Acquire` → `state.Latest` → `T.List(tg.Path, prune por match)` → `plan.Build` → saída.
  - No push, quando o plano não está vazio, vem a confirmação e depois `apply.Run`, `state.Save`, `state.AppendLog` e o release do lock.
  - O `plan` não pega lock. Ele chama `state.Peek`: se existe lock, avisa `"alvo em uso por ..."`, ou `"lock abandonado ...; use push --force-unlock"` quando tem mais de 30 min.
  - O `cacheFile` do scan é `paths.CacheDir()/hash-cache/<16 primeiros hex do sha256 da origem absoluta>.json`.
  - A linha do `deploys.log` é `{"time","origin","target","uploaded","deleted","chmodded","failed","ok"}`, com contagens.
- Confirmação: sem `--yes` → se `!IsTTY()`, erro `"push precisa de --yes quando não há terminal"` com código 1. Com TTY, pergunta `Aplicar? [s/N]`.
- JSON (`--json`, §7.7), um único objeto em stdout:

```json
{"format":1,"command":"push","target":"prod",
 "plan":{"first_deploy":false,"mkdir":[],"upload":[],"chmod":[{"path":"","mode":"0664"}],"delete":[],"remove_dir":[],
         "drift":[],"foreign":[],"untracked_overwritten":[]},
 "result":{"uploaded":[],"deleted":[],"chmodded":[],"failed":[{"path":"","op":"","error":""}]},
 "warnings":[],"update":null}
```

  O `result` é `null` no `plan`. O texto humano vai para stdout, e os avisos para stderr.
- Códigos de saída: `errors.Is(err, config.ErrConfig)` → 2; `state.ErrLocked` → 3, com a mensagem `"alvo em uso por <host> (pid <pid>) desde <time>"`; `Result.Failed` não vazio → 1.
- `init`: grava `example.json` como `./deployer.json`. Recusa sobrescrever sem `--force`.
- `explain`: imprime `excluído por "<padrão>"` ou `incluído` e a cadeia de `perm.Explain`, com o modo final.

- [ ] **Passo 1: testes que falham** (alvo `local` em pasta temporária):
  - `TestPlanJSON`: `plan local --json` → JSON com `"format":1` e `upload` contendo `a.txt`.
  - `TestPushYes`: → código 0, arquivo no destino e um segundo `plan --json` com `upload` vazio.
  - `TestPushNoTTYNoYes`: `IsTTY=false` → código 1 e stderr com `--yes`. **Foco de revisão 5.**
  - `TestPushExitCodeLocked`: lock pré-gravado → código 3. **Foco de revisão 3.**
  - `TestValidateBad`: config com campo desconhecido → código 2.
  - `TestInitNoOverwrite`
  - `TestExplain`: `explain artisan` com preset laravel → a saída contém `0755` e `preset:laravel`.
  - `TestVersion`: a saída é `buildinfo.String()`.
- [ ] **Passo 2:** `go test ./internal/cli/ -v`. Esperado: FAIL.
- [ ] **Passo 3:** implementar.
- [ ] **Passo 4:** `go test ./... -v`. Esperado: PASS.
- [ ] **Passo 5:** commit `feat(cli): comandos init, validate, plan, push, explain e version`.

---

### Task 13: Aviso de versão nova (`internal/update`)

**Arquivos:**
- Criar: `internal/update/update.go`. Teste: `internal/update/update_test.go`.
- Modificar: `internal/cli/run.go` e `internal/cli/cmds.go` (iniciar a checagem e anexar o resultado).

**Interfaces:**
- Produz:

```go
type Info struct{ Current, Latest, URL string } // json "current","latest","url"
type Checker struct {
	Endpoint string; CacheFile string; Client *http.Client; Now func() time.Time; Getenv func(string) string
}
func Default() *Checker // Endpoint https://api.github.com/repos/BrendownFerreira/deployer/releases/latest; CacheFile paths.CacheDir()/update.json
func (c *Checker) Start(ctx context.Context, current string) <-chan *Info // fecha sem valor quando não há novidade, quando pulou ou quando falhou
func (c *Checker) Check(ctx context.Context, current string) (*Info, error) // usado por `version --check`, ignora o cache
```

- Pula quando `current == "dev"`, `Getenv("CI") != ""` ou `Getenv("DEPLOYER_NO_UPDATE_CHECK") == "1"`.
- Cache: `{checked, latest, url}`. Se `checked` tem menos de 24 h, usa o cache sem rede.
- A comparação usa `semver.Compare("v"+current, tag)`. A CLI espera o canal até no máximo 2 s depois de terminar o trabalho, e no `--json` preenche `"update"`. No texto, imprime em stderr: `deployer v<latest> disponível (você usa v<current>): <url>`.

- [ ] **Passo 1: testes que falham** (`httptest.Server`):
  - `TestNewer`: a release `v1.4.0` com current `1.2.0` → `Info{Latest:"1.4.0"}`.
  - `TestNotNewer` → canal fecha vazio.
  - `TestCacheHit`: segunda chamada dentro de 24 h → o servidor recebeu 1 requisição.
  - `TestSkipDev`, `TestSkipCI`, `TestSkipEnv` → 0 requisições.
  - `TestTimeout`: servidor que dorme 5 s → `Start` com o contexto de 2 s fecha vazio em menos de 3 s.
  - `TestServerError` → vazio, sem panic.
- [ ] **Passo 2:** `go test ./internal/update/ -v`. FAIL → implementar → PASS.
- [ ] **Passo 3:** em `cli_test.go`, `TestJSONHasUpdate`, com um `Checker` injetado apontando para `httptest` → `"update":{"current":"1.2.0","latest":"1.4.0",...}`. `go test ./internal/cli/ -v` → PASS.
- [ ] **Passo 4:** commit `feat(update): aviso de versão nova via GitHub Releases`.

---

### Task 14: Skill para agentes (`skill/`)

**Arquivos:**
- Criar: `skill/SKILL.md`, `skill/skill.go` (`package skill`, `//go:embed SKILL.md`)
- Modificar: `internal/cli/cmds.go` (`skill install` e `skill show`), `internal/cli/run.go` (aviso de skill desatualizada)
- Teste: `skill/skill_test.go`, `internal/cli/skill_test.go`

**Interfaces:**
- Produz:

```go
func Render(version string) []byte // SKILL.md com o frontmatter `deployer-version: <version>`
func DefaultDir() (string, error)   // ~/.claude/skills
func ProjectDir() string            // ./.claude/skills (os caminhos de agente ficam só neste pacote)
func Install(rootDir, version string) (path string, err error) // grava <rootDir>/deployer/SKILL.md, toca só esse arquivo
func InstalledVersion(rootDir string) (string, bool)
```

- O conteúdo do `SKILL.md` segue a §7.9: o frontmatter tem `name: deployer`, uma `description` de uma linha sobre quando usar e `deployer-version`, e o corpo traz os 6 itens da §7.9, na ordem.
- `skill install`: `--dir <raiz>` muda a raiz; `--project` usa `./.claude/skills`. A saída é o caminho gravado.
- Em todo comando, se `InstalledVersion(DefaultDir())` for mais antiga que a versão atual (fora de `dev`), sai um aviso: `skill do deployer desatualizada (vX); rode: deployer skill install`.

- [ ] **Passo 1: testes que falham**
  - `TestRenderVersion`: `Render("1.2.0")` contém `deployer-version: 1.2.0`.
  - `TestInstallOnlyTouchesFile`: um arquivo vizinho `other.md` em `<root>/deployer/` continua igual.
  - `TestSkillMentionsRealCommands`: extrai do `SKILL.md` cada `deployer <cmd>` e cada `--flag` (regex `deployer ([a-z]+)` e `--[a-z-]+`) e confere que cada um existe no conjunto de comandos e flags que `cli` expõe via `cli.Commands() map[string][]string` (uma função nova e pequena em `cli.go`).
  - `TestSkillOutdatedHint`: na CLI, com uma skill instalada `0.1.0` e a versão atual `1.0.0` → stderr com `deployer skill install`.
- [ ] **Passo 2:** `go test ./skill/ ./internal/cli/ -v`. FAIL → implementar → PASS.
- [ ] **Passo 3:** commit `feat(skill): skill de uso embutida e comando de instalação`.

---

### Task 15: Release

**Arquivos:** criar `.goreleaser.yaml` e `.github/workflows/release.yml`.

- No GoReleaser:
  - `builds` com `CGO_ENABLED=0`, `goos` [windows, linux, darwin] e `goarch` [amd64, arm64];
  - `ldflags`: `-s -w -X github.com/BrendownFerreira/deployer/internal/buildinfo.Version={{.Version}} -X ...Commit={{.ShortCommit}} -X ...Date={{.Date}}`;
  - `archives` em zip no Windows e tar.gz nos demais;
  - `checksum`;
  - `release.extra_files` com `skill/SKILL.md` e `schema/deployer.schema.json`.
- O `release.yml` dispara em tag `v*` e roda `goreleaser/goreleaser-action` com `GITHUB_TOKEN` e `permissions: contents: write`.

- [ ] **Passo 1:** `go run github.com/goreleaser/goreleaser/v2@latest check`. Esperado: `config is valid`. O goreleaser não está instalado; o `go run` baixa a ferramenta.
- [ ] **Passo 2:** `go run github.com/goreleaser/goreleaser/v2@latest build --snapshot --clean`. Esperado: 6 binários em `dist/`.
- [ ] **Passo 3:** `dist/deployer_windows_amd64_v1/deployer.exe version` → `deployer <versão-snapshot> (...)`.
- [ ] **Passo 4:** commit `ci: release multiplataforma com GoReleaser`.

---

### Task 16: Documentação

**Decisões do dono (2026-12-18, §12 do design):** README e docs só em inglês; licença GPL-3.0; instalação por download da release e por `go install`, sem outros canais.

**Arquivos:** criar `README.md`, `CHANGELOG.md`, `LICENSE`, `docs/schema.md`, `docs/json-output.md`, `docs/examples/laravel.json`, `docs/examples/node.json` e `docs/examples/static.json`.

- README: o que é, instalação (download da release e PATH em cada sistema), início rápido (`init` → editar → `validate` → `plan` → `push`), conceitos (exclude, estado fora do projeto, deleção só do que é próprio, `--mirror`), autenticação, permissões, uso por agentes (`deployer skill install`), aviso de versão e como desligar, e privacidade da checagem.
- `docs/schema.md`: a referência de cada campo (a tabela da §5.1 e a §5.4) e a semântica do exclude (§5.2).
- `docs/json-output.md`: o formato 1 da Tarefa 12, campo a campo, e os códigos de saída.
- Os exemplos validam contra o schema.
- `CHANGELOG.md` no formato Keep a Changelog, com a seção `[Unreleased]`.

- [ ] **Passo 1:** teste `TestExamplesValidate` em `internal/config/config_test.go`, carregando cada `docs/examples/*.json` com `Load`. Esperado no começo: FAIL (os arquivos ainda não existem).
- [ ] **Passo 2:** escrever os exemplos e as docs. `go test ./internal/config/ -run TestExamplesValidate -v` → PASS.
- [ ] **Passo 3: conferir a regra de "nenhum rastro de IA"**
  - `git ls-files | grep -iE "(^|/)(CLAUDE|AGENTS)\.md$|(^|/)\.(claude|agents)/"` → nenhuma linha.
  - `git log --format=%B | grep -iE "co-authored-by|generated with"` → nenhuma linha.

  A menção a `~/.claude/skills` no `skill/` e na seção de uso por agentes do README é produto (§7.9) e é permitida.
- [ ] **Passo 4:** commit `docs: README, referência do schema, saída JSON e exemplos`.

# deployer — Documento de design

Data: 2026-12-18 · Status: rascunho para aprovação

## 1. Intenção

Uma CLI de deploy genérica, distribuída como binário único (Windows, Linux, macOS) e instalada no PATH. Ela espelha a pasta de um projeto local num destino remoto, seguindo um arquivo de configuração por projeto (`deployer.json`).

O porquê: deploys do dia a dia em projetos diferentes (Laravel, Node, sites estáticos...) acabam reescritos à mão a cada vez, por pessoas ou por agentes automatizados. Com um schema versionado no próprio projeto, qualquer um roda o mesmo deploy, do mesmo jeito, sem reinventá-lo.

## 2. Objetivos, não-objetivos, anti-objetivos

**Objetivos**
- Manter o destino o mais idêntico possível à origem, enviando só o que mudou.
- Funcionar com três tipos de destino sem exigir nada instalado do outro lado: SFTP (SSH), FTP/FTPS e pasta local ou de rede.
- Configuração declarativa por projeto (`deployer.json`), validada por JSON Schema publicado, com autocomplete no editor.
- Saída legível por pessoas e por máquinas (`--json`), com um passo de simulação (`plan`) separado do passo que aplica (`push`).
- Binários publicados automaticamente em GitHub Releases.
- README e docs claros, centrados no uso.
- Utilizável por agentes automatizados sem que eles reinventem o deploy: uma skill embutida no binário e instalada por comando (§7.9).
- Trazer do servidor o que o alvo declara (backups, logs, uploads): [design-pull.md](design-pull.md).

**Não-objetivos (v1)**
- Executar comandos no remoto (migrations, restart de serviço, `storage:link`). Fica para uma versão futura, via `hooks` em SSH. *(Feito depois: ver [design-hooks.md](design-hooks.md).)*
- Deploy atômico com `releases/` e troca de symlink, e o rollback. O estado já guarda o histórico que isso vai precisar.
- Build do projeto (npm, composer). O deployer envia o que está na pasta; o build vem antes. *(O build continua fora do deployer, mas um hook local pode disparar o comando: ver [design-hooks.md](design-hooks.md).)*
- Interface gráfica.

**Anti-objetivos (falha mesmo que funcione)**
- Deixar arquivos do deployer dentro da pasta do projeto no destino.
- Apagar no destino algo que o deployer não criou sem que o usuário peça explicitamente.
- Exigir senha ou segredo dentro do `deployer.json`.
- IA como autora ou ferramenta de desenvolvimento do repositório: arquivos de configuração de agente para trabalhar no código (`CLAUDE.md`, `AGENTS.md`, `.claude/`), coautoria em commits, rodapés. A skill da §7.9 é diferente: é uma funcionalidade do produto para quem *usa* o deployer, e fica permitida.

## 3. Restrições

- Linguagem: **Go** (versão estável atual). Binário estático, sem CGO.
- Plataformas de release: `windows/amd64`, `windows/arm64`, `linux/amd64`, `linux/arm64`, `darwin/amd64`, `darwin/arm64`.
- Release via **GoReleaser** disparado por tag `v*` no GitHub Actions, com checksums.
- Dependências mínimas e sem C. Candidatas: `golang.org/x/crypto/ssh`, `github.com/pkg/sftp`, `github.com/jlaffaye/ftp` e um validador de JSON Schema (ex.: `santhosh-tekuri/jsonschema`).
- O repositório é público, sem IA como autora ou ferramenta de desenvolvimento (ver anti-objetivos).

## 4. Abordagens consideradas (como detectar o que mudou)

| | Como funciona | Prós | Contras |
|---|---|---|---|
| **A. Manifesto de estado (escolhida)** | Cada deploy grava um manifesto (caminho, tamanho, hash, stat remoto) fora do projeto. O próximo deploy compara a origem com esse manifesto. | Funciona igual em SFTP, FTP e pasta local; uma leitura só; rápido com milhares de arquivos | Edição manual no destino deixa o manifesto desatualizado. Mitigação: checagem de divergência pela listagem (§7.3) |
| B. Só listagem remota (tamanho + data) | Compara com o `stat` do remoto | Sem estado | A data no FTP é imprecisa e não pode ser preservada; gera reenvios ou deixa mudanças passarem |
| C. Ajudante executado no remoto | Envia um binário que calcula os hashes lá | O mais rápido em árvores enormes | Exige SSH com execução de comandos; exclui FTP e muitas hospedagens |

Descartado: usar o `rsync` por baixo. Ele não existe no Windows nativo nem em FTP, e criaria dois motores com comportamentos diferentes.

## 5. Configuração: `deployer.json`

Fica na raiz do projeto de origem. Exemplo:

```json
{
  "$schema": "https://raw.githubusercontent.com/BrendownFerreira/deployer/main/schema/deployer.schema.json",
  "source": ".",
  "exclude": [
    ".git/",
    "node_modules/",
    ".env",
    "storage/logs/*",
    "storage/framework/cache/*",
    "storage/framework/sessions/*",
    "storage/framework/views/*",
    "public/storage"
  ],
  "targets": {
    "prod": {
      "type": "sftp",
      "host": "203.0.113.10",
      "port": 22,
      "user": "deploy",
      "path": "/var/www/app",
      "key": "~/.ssh/deploy_ed25519",
      "passphrase_env": "DEPLOY_KEY_PASS"
    },
    "hostinger": {
      "type": "ftp",
      "host": "ftp.example.com",
      "user": "u123",
      "password_env": "HOSTINGER_FTP_PASS",
      "tls": "explicit",
      "path": "/public_html"
    },
    "nas": {
      "type": "local",
      "path": "//nas/sites/app"
    }
  }
}
```

### 5.1 Campos

| Campo | Onde | Obrigatório | Significado |
|---|---|---|---|
| `source` | raiz | não (padrão `.`) | Pasta de origem, relativa ao `deployer.json` |
| `exclude` | raiz e alvo | não | Padrões no estilo gitignore. O alvo **soma** aos da raiz |
| `targets.<nome>.type` | alvo | sim | `sftp`, `ftp` ou `local` |
| `host`, `port`, `user` | sftp/ftp | host e user sim | Porta padrão 22 (sftp) / 21 (ftp) / 990 (ftp com `tls: implicit`) |
| `path` | alvo | sim | Pasta do projeto no destino |
| `key` | sftp | não | Caminho da chave privada (`~` expandido) |
| `passphrase_env` | sftp | não | Nome da variável de ambiente com a passphrase da chave |
| `password_env` | sftp/ftp | não | Nome da variável de ambiente com a senha |
| `tls` | ftp | não (padrão `explicit`) | `explicit`, `implicit` ou `none`. `none` exige escrita explícita e gera aviso a cada uso |
| `state_dir` | alvo | não | Força o local do estado (§6) |
| `keep` | alvo | não (padrão 5) | Quantos manifestos guardar (§6.2) |
| `concurrency` | alvo | não | Transferências paralelas. Padrão 8 (sftp/local), 4 (ftp) |
| `permissions` | raiz e alvo | não | Permissões de arquivos e pastas (§5.4). As do alvo vêm depois das da raiz |

O schema é estrito: campo desconhecido é erro, o que pega erro de digitação.

### 5.2 Semântica do `exclude`

- Sintaxe gitignore, relativa a `source`: `dir/` casa pastas, `*` e `**` funcionam e `!padrao` reinclui.
- Um caminho excluído **não é enviado e nunca é apagado nem sobrescrito no destino** (a mesma semântica do `--exclude` do rsync). Por isso `.env`, logs, caches e uploads de usuários ficam intactos no servidor.
- `deployer.json` e `.git/` são sempre excluídos, mesmo que não apareçam na lista.
- Como no gitignore, um arquivo cuja pasta-mãe foi excluída não pode ser reincluído com `!`. Por isso a listagem do destino **não desce** em pastas excluídas, o que evita varrer árvores enormes de uploads via FTP.
- `pasta/*` exclui o conteúdo, mas não a pasta: ela é criada no destino. É assim que `storage/logs/` e `storage/framework/cache/` passam a existir num deploy novo de Laravel.

**Pastas são entradas do manifesto** (`type: "dir"`). Pastas vazias da origem e pastas com todo o conteúdo excluído são criadas e rastreadas. Elas são apagadas pela mesma regra dos arquivos (§7.4), e só depois de vazias.

**Decisão de desenho:** a lista `protect`, citada na conversa, foi absorvida pelo `exclude`. Com a semântica acima e a regra de deleção (§7.4), ela ficou redundante: uma lista só, um conceito só.

### 5.4 Permissões

```json
"permissions": {
  "preset": "laravel",
  "defaults": { "file": "0644", "dir": "0755" },
  "rules": {
    "storage/**":         "g+w",
    "bootstrap/cache/**": "g+w",
    "artisan":            "+x",
    "public/uploads/":    { "dir": "2775", "file": "0664" }
  }
}
```

- **Valores.** Notação relativa, como no `chmod` (`g+w`, `+x`, `o-r`): é aplicada sobre o valor que vem antes. Notação octal (`"0640"`): fixa o valor. Objeto `{ "dir": ..., "file": ... }`: valores diferentes para pastas e arquivos. Uma string vale para os dois tipos. O `x` relativo em pastas não muda nada, porque pasta já tem `x` pelo padrão.
- **Ordem.** A ordem de cálculo é `defaults`, depois o preset, depois as `rules` na ordem em que foram escritas (a raiz antes do alvo). Valor relativo soma, valor octal redefine. O resultado é previsível só lendo o arquivo.
- **Presets embutidos.** Na v1 existe só o `laravel`: `g+w` nas pastas `storage/` e `bootstrap/cache/` e em todo o conteúdo delas, e `+x` em `artisan`. Como no gitignore, `pasta/**` casa só o conteúdo, não a própria pasta. A estrutura aceita outros presets depois. Um preset é só uma lista de `rules` com nome; as `rules` do usuário vêm depois e podem sobrepor qualquer coisa.
- **Garantia contínua.** O manifesto grava o modo de cada entrada. Quando uma regra muda, o `plan` mostra a ação **chmod** (ex.: "chmod 48 arquivos — regra `storage/** g+w`") mesmo sem arquivo alterado. Se alguém mudar uma permissão no servidor, aparece como divergência e é corrigida no `push`.
- **Arquivos excluídos nunca são tocados.** Isso inclui os logs e caches que o próprio servidor cria.
- **`deployer explain <caminho>`** mostra se o caminho é excluído e por qual padrão, e o modo final com a cadeia de regras que o produziu.
- **Fora de escopo:** dono e grupo (`chown`), que exigem root no destino. Isso fica para quando existirem `hooks` via SSH.

### 5.3 Autenticação SFTP (em ordem de tentativa)

1. `key` do schema, quando informado (passphrase via `passphrase_env`).
2. Variável de ambiente `DEPLOYER_SSH_KEY` (caminho de uma chave), quando definida.
3. Agente SSH do sistema: `SSH_AUTH_SOCK` no Unix e o pipe do OpenSSH Agent no Windows.
4. Chaves padrão em `~/.ssh/` (`id_ed25519`, `id_ecdsa`, `id_rsa`).
5. Senha via `password_env`, quando informado.

Nada disso é obrigatório no schema. Com o agente SSH ou as chaves padrão, basta `host`, `user` e `path`.

**Host key:** verificada contra `~/.ssh/known_hosts`. Host desconhecido causa falha com uma mensagem clara. Com `--accept-new-host`, o deployer grava a chave e segue (o mesmo comportamento de `StrictHostKeyChecking=accept-new`). Não existe modo que ignore a verificação.

Segredos nunca aparecem em logs, na saída `--json` nem no estado.

## 6. Estado (fora do projeto)

### 6.1 Onde fica (primeira opção que se aplicar)

1. `state_dir` do alvo, quando definido.
2. **No destino, na pasta de dados do usuário** (descoberta pela home do login SFTP): `~/.local/state/deployer/`. Esse é o padrão para `sftp`.
3. **Na máquina de origem, na pasta de dados do usuário**, nos demais casos (`ftp`, `local`, ou SFTP sem home utilizável):
   - Windows: `%LOCALAPPDATA%\deployer\state\`
   - macOS: `~/Library/Application Support/deployer/state/`
   - Linux: `$XDG_STATE_HOME/deployer/` (padrão `~/.local/state/deployer/`)

   O `plan` avisa que esse estado só existe nesta máquina.

O FTP nunca grava estado no servidor por padrão, porque a raiz do FTP costuma ser o próprio `public_html` e o manifesto ficaria acessível pela web. Usar `state_dir` libera isso explicitamente.

Cada alvo tem uma subpasta com o nome `<hash curto de type+host+port+path>/`, para que vários projetos convivam no mesmo destino.

### 6.2 Conteúdo e rotatividade

```
<state>/<id-do-alvo>/
  manifest-20261218T101500Z.json   # últimos `keep` (padrão 5)
  deploys.log                      # uma linha JSON por deploy; mantém as últimas 200
  lock                             # existe só durante um push
```

- O manifesto traz: versão do formato, algoritmo de hash, data, máquina de origem e, por arquivo, `path` (sempre com `/`), `size`, `hash` e o stat remoto observado após o envio (`rsize`, `rmtime`).
- Ao gravar um manifesto novo, os excedentes de `keep` são apagados. O log é truncado em 200 linhas.

### 6.3 Cache local de hash (só na origem)

Para não recalcular hashes de projetos grandes a cada `plan`, a origem guarda em `<pasta de cache do usuário>/deployer/hash-cache/` o par (`size`, `mtime`) → hash por arquivo. É um cache descartável: apagar a pasta só deixa o próximo `plan` mais lento.

## 7. Funcionamento

### 7.1 Comandos

| Comando | Faz |
|---|---|
| `deployer init` | Cria um `deployer.json` de exemplo com `$schema` |
| `deployer validate` | Valida o `deployer.json` contra o schema |
| `deployer trust` | Grava a confiança no `deployer.json` atual, sem perguntar ([design-trust.md](design-trust.md)) |
| `deployer plan <alvo>` | Calcula e mostra o que seria enviado, apagado e o que divergiu. Não altera nada |
| `deployer push <alvo>` | Calcula, mostra o plano, pede confirmação e aplica |
| `deployer pull <alvo> [origem[/caminho]...]` | Traz do servidor o que o alvo declara em `pull` ([design-pull.md](design-pull.md)) |
| `deployer explain <caminho>` | Mostra exclusão e permissão final de um caminho, com as regras que decidiram (§5.4) |
| `deployer version` (ou `--version`, `-v`) | Versão, commit e data do build. `--check` consulta a última release na hora (§7.8) |
| `deployer skill install` | Instala a skill de uso para agentes (§7.9) |
| `deployer skill show` | Imprime a skill no stdout |
| `deployer help [comando]` (ou `--help`, `-h`) | Mostra a ajuda geral ou a de um comando |

Flags globais: `-c/--config <arquivo>` (padrão: `./deployer.json`), `--json`, `-v/--verbose`.
Flags de `push`: `--yes` (não pergunta, para uso não interativo), `--mirror` (§7.4), `--accept-new-host`, `--dry-run` (atalho de `plan`).

Sem TTY e sem `--yes`, o `push` falha em vez de travar esperando resposta.

### 7.2 Sequência do `push`

```mermaid
sequenceDiagram
  participant U as Usuário/agente
  participant D as deployer
  participant T as Destino
  U->>D: push prod
  D->>D: valida schema, varre origem (paralelo), hashes (com cache)
  D->>T: conecta, adquire lock
  D->>T: lê último manifesto, lista o destino
  D->>D: monta plano (enviar, apagar, divergências)
  D->>U: mostra plano, pede confirmação
  U->>D: confirma
  D->>T: cria pastas, envia arquivos (N em paralelo, arquivo temporário + rename)
  D->>T: apaga arquivos do plano
  D->>T: grava manifesto novo, rotaciona, solta lock
  D->>U: resumo (texto ou --json)
```

### 7.3 Montagem do plano

Para cada caminho (excluídos são ignorados dos dois lados):

| Origem | Manifesto anterior | Destino (listagem) | Ação |
|---|---|---|---|
| existe | ausente | ausente | **enviar** |
| existe | hash diferente | qualquer | **enviar** |
| existe | hash igual | stat igual ao gravado | nada |
| existe | hash igual | stat diferente ou ausente | **enviar** + divergência |
| ausente | presente | presente | **apagar** |
| ausente | presente | ausente | só remove do manifesto |
| ausente | ausente | presente | **estrangeiro** (§7.4) |
| existe | ausente | presente | **enviar** (sobrescreve) + listado como "não rastreado sobrescrito" |

Divergência pelo stat: no SFTP e no local compara tamanho e data. No FTP usa `MLSD`/`MDTM` quando o servidor oferece; sem isso, compara só o tamanho, e o `plan` avisa que a detecção de divergência está reduzida naquele alvo.

Divergência é um arquivo que o deployer enviou e que mudou ou sumiu no destino sem passar por ele. O plano lista as divergências em destaque, e elas são sobrescritas.

Primeiro deploy (sem manifesto): tudo que existe na origem é enviado, sobrescrevendo o que já houver com o mesmo nome (o plano conta esses arquivos à parte), e nada no destino é apagado. O manifesto nasce desse deploy.

Estado só na origem (FTP e local sem `state_dir`): outra máquina não vê o manifesto. Lá, o deploy se comporta como primeiro deploy: reenvia tudo e não apaga nada. Para várias máquinas ou agentes compartilharem um alvo FTP, use `state_dir` apontando para uma pasta do servidor **fora** da raiz pública.

### 7.4 Regra de deleção

- **Por padrão, o deployer só apaga o que ele mesmo enviou antes** (o que está no manifesto anterior e saiu da origem).
- Arquivos **estrangeiros** (no destino, não excluídos, desconhecidos do manifesto) aparecem no plano, mas não são tocados.
- Com `--mirror`, os estrangeiros também são apagados. O destino fica idêntico à origem, menos os excluídos.
- Pastas que ficaram vazias depois das deleções são removidas, exceto quando casam algum `exclude`.

### 7.5 Envio

- Cada arquivo é escrito como `<nome>.deployer-tmp` e renomeado para o nome final. O servidor web nunca serve arquivo pela metade. Se o servidor FTP recusa renomear por cima de um arquivo existente, o deployer apaga o antigo e renomeia logo em seguida. Essa janela curta deixa de ser atômica e é registrada em `-v`.
- Paralelismo por `concurrency`. No FTP, cada worker usa a própria conexão.
- Permissões (§5.4): no SFTP, sempre aplicadas. A origem nunca dita o modo, porque o Windows não tem bit de execução; quem dita é o `permissions`. No FTP, aplicadas via `SITE CHMOD` quando o servidor aceita; se ele recusar, o `plan` avisa uma vez por alvo. No `local`, aplicadas onde o sistema suporta; no Windows, são ignoradas com aviso.
- Symlinks na origem não são seguidos: são ignorados com aviso. Symlinks no destino nunca são apagados fora do `--mirror`. Onde a origem tem uma pasta e o destino um link (no Windows, também junction), nada é gravado através dele, e `plan` e `push` avisam que o que fica abaixo não será enviado.
- Falha parcial: o manifesto gravado reflete só o que deu certo, então um novo `push` continua de onde parou. O código de saída é diferente de zero.

### 7.6 Lock

O arquivo `lock` no estado (§6.1) contém a máquina, o PID e o horário. Um segundo `push` no mesmo alvo falha e mostra quem está com o lock. O arquivo é criado com exclusividade (no FTP, que não tem isso, é gravado e relido depois de 2 s) e regravado no lugar a cada minuto. Sem renovação por 30 minutos é considerado abandonado: o `plan` avisa e o `push` seguinte o assume; `push --force-unlock` assume antes disso.

Quem assume um lock existente espera 2 s e confere se ficou com ele. A renovação confere e grava pelo mesmo arquivo aberto, e quem assume apaga e recria: ela nunca passa por cima do novo dono, por mais lenta que seja a rede. No FTP, sem isso, ela só grava dentro de 2 s da leitura em que o lock ainda era dela; se isso falhar por 10 minutos, grava sem esse limite, para o lock não parecer abandonado. O push que perde o lock para, sai com 1 e não grava manifesto nem log: o lock é relido logo antes de gravar o estado.

### 7.7 Saída

- **Texto:** resumo com contagens (enviar, apagar, divergências, estrangeiros) e as listas (truncadas em `-v` desligado).
- **`--json`:** um objeto com `plan` (listas completas), `result` (enviados, apagados, falhas) e `warnings`. O formato é documentado e versionado (`"format": 1`).
- **Códigos de saída:** `0` sucesso, `1` erro, `2` erro de configuração, `3` lock ocupado.

### 7.8 Aviso de versão nova

- No máximo uma vez a cada 24 h, o deployer consulta a última release em `https://api.github.com/repos/BrendownFerreira/deployer/releases/latest`. O resultado fica em cache em `<pasta de cache do usuário>/deployer/update.json`.
- A consulta roda em paralelo ao comando, com timeout de 2 s. **Nunca atrasa nem derruba o deploy:** se não terminou a tempo ou falhou, ela é ignorada em silêncio e tenta de novo na próxima execução.
- Se existe versão maior (semver), ao final da saída:
  - Texto, em stderr: `deployer v1.4.0 disponível (você usa v1.2.0): https://github.com/BrendownFerreira/deployer/releases/tag/v1.4.0`
  - `--json`: um campo `"update": { "current": "1.2.0", "latest": "1.4.0", "url": "..." }`, para um agente detectar e avisar o usuário.
- Config com chave que esta versão não conhece: `plan`, `push` e `validate` saem com 2, mandam conferir a grafia ou atualizar, com o link das releases, e mostram o aviso acima se a consulta confirmar versão nova. Outra falha não espera pela consulta.
- Desligar: variável `DEPLOYER_NO_UPDATE_CHECK=1`. A consulta também é pulada quando `CI` está definida e em builds sem versão (`dev`).
- Privacidade: a única informação enviada é a própria requisição ao GitHub. Nada do projeto ou do destino sai da máquina. O README documenta isso.
- Fora de escopo na v1: `self-update` (o binário se substituir). O aviso traz o link e a atualização é manual ou pelo gerenciador de pacotes.

### 7.9 Skill para agentes

O texto da skill fica em `skill/SKILL.md` no repositório e é embutido no binário (`go:embed`). A skill instalada sempre corresponde à versão do binário que a instalou.

- `deployer skill install` grava `SKILL.md` em `~/.claude/skills/deployer/` por padrão. `--dir <pasta>` grava em outra pasta-raiz de skills (ex.: `~/.agents/skills`); a subpasta `deployer/` é criada dentro dela. `--project` grava na pasta de skills do projeto atual (`./.claude/skills/deployer/`).
- O arquivo instalado traz, no frontmatter, a versão do deployer que o gerou. Quando o binário é atualizado e encontra uma skill instalada de versão mais antiga no caminho padrão, o aviso da §7.8 também sugere rodar `deployer skill install` de novo.
- Sem a skill na pasta padrão nem no projeto, `plan --json` e `validate --json` a recomendam em `warnings` (fora de CI): quem usa `--json` costuma ser agente.
- Reinstalar sobrescreve só esse arquivo; nada mais na pasta é tocado.
- Quem não usa o comando pode baixar `skill/SKILL.md` direto do repositório ou da release, que também publica o arquivo como asset.

**O que a skill ensina** (curta, voltada à execução):
1. Procurar `deployer.json` na raiz do projeto; se não existir, `deployer init` e preencher, sem nunca colocar senha (usar `*_env`).
2. `deployer validate` antes de qualquer coisa.
3. Sempre `deployer plan <alvo> --json` antes de `deployer push <alvo> --yes --json`. Mostrar ao usuário as deleções, as divergências e os arquivos não rastreados sobrescritos antes do `push`. Nunca usar `--mirror` nem `--accept-new-host` sem pedido explícito do usuário.
4. Os códigos de saída e o que fazer em cada um (ex.: `3` = lock ocupado, não forçar sem perguntar).
5. Usar `deployer explain` para entender uma exclusão ou permissão antes de mudar o schema.
6. Se o `--json` trouxer `update`, avisar o usuário com o link.

A skill também ensina o `pull` ([design-pull.md](design-pull.md) §12).

**Teste:** um teste confere que cada comando e flag citados na skill existem no binário. Assim a skill não fica desatualizada em silêncio.

## 8. Plataforma

- Caminhos sempre normalizados para `/` no manifesto e na comparação.
- Origem que diferencia maiúsculas (Linux, macOS com APFS sensível) indo para um destino que não diferencia (Windows, muitos FTP em Windows): dois caminhos que só diferem na caixa geram erro no `plan`. A checagem roda sempre na origem, porque não dá para saber com certeza o comportamento do destino.
- Fim de linha: os bytes são enviados como estão, sem conversão.

## 9. Repositório

```
cmd/deployer/            main
internal/config/         leitura e validação do deployer.json
internal/match/          semântica de exclude
internal/scan/           varredura e hash da origem
internal/state/          manifesto, rotação, lock, pastas de dados
internal/plan/           diff (tabela 7.3)
internal/apply/          execução do plano
internal/transport/      interface + sftp/, ftp/, local/
schema/deployer.schema.json
skill/SKILL.md           skill de uso para agentes, embutida no binário
docs/                    referência do schema, exemplos (Laravel, Node, estático), formato --json
.goreleaser.yaml
.github/workflows/       ci.yml (lint + testes nos 3 SO), release.yml (tag v*)
README.md, CHANGELOG.md, LICENSE
```

A interface de transporte é pequena: `Stat`, `List` (recursivo, com função de poda para pastas excluídas), `Read`, `Write` (atômico via temporário + rename), `Chmod` (pode responder "não suportado"), `Remove`, `Mkdir`, `Home` (opcional) e `Close`.

## 10. Testes

- Unitários: `match` (tabela de padrões gitignore), `plan` (cada linha da tabela 7.3, primeiro deploy, `--mirror`), rotação de estado, lock.
- Integração: transporte `local` em pasta temporária; `sftp` contra um servidor SFTP em processo (`pkg/sftp` tem servidor); `ftp` contra um container no CI do Linux.
- Fim a fim: `plan` → `push` → edição manual no destino → `plan` mostra a divergência.
- O CI roda nos três sistemas.

## 11. Deixado para quem constrói

- Algoritmo de hash (rápido e não criptográfico serve, ex.: xxh3; vai gravado no manifesto).
- Biblioteca de linha de comando (stdlib ou cobra) e biblioteca de gitignore, mantendo as dependências mínimas.
- Formato exato do texto da saída humana.
- Barra de progresso.

## 12. Decisões do dono (respondidas em 2026-12-18)

- Idioma do README e das docs: **só inglês**. As mensagens do binário e a skill continuam em português.
- Licença: **GPL-3.0**.
- Canais de instalação além do download pelo GitHub Releases: **só `go install`** (`go install github.com/BrendownFerreira/deployer/cmd/deployer@latest`). Sem Scoop, Homebrew ou script de instalação.

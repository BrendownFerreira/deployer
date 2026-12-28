# deployer — Documento de design

Data: 2026-12-18 · Status: implementado

## 1. Intenção

Uma CLI de deploy genérica, distribuída como binário único (Windows e Linux) e instalada no PATH. Ela espelha a pasta de um projeto local num destino remoto, seguindo um arquivo de configuração por projeto (`deployer.json`).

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
- Trazer do servidor o que o alvo declara (backups, logs, uploads): [pull.md](pull.md).

**Não-objetivos (v1)**
- Executar comandos no remoto (migrations, restart de serviço, `storage:link`). Fica para uma versão futura, via `hooks` em SSH. *(Feito depois: ver [hooks.md](hooks.md).)*
- Deploy atômico com `releases/` e troca de symlink, e o rollback. O estado já guarda o histórico que isso vai precisar.
- Build do projeto (npm, composer). O deployer envia o que está na pasta; o build vem antes. *(O build continua fora do deployer, mas um hook local pode disparar o comando: ver [hooks.md](hooks.md).)*
- Interface gráfica.

**Anti-objetivos (falha mesmo que funcione)**
- Deixar arquivos do deployer dentro da pasta do projeto no destino.
- Apagar no destino algo que o deployer não criou sem que o usuário peça explicitamente.
- Exigir senha ou segredo dentro do `deployer.json`.

## 3. Restrições

- Linguagem: **Go** (versão estável atual). Binário estático, sem CGO.
- Plataformas de release: `windows/amd64`, `windows/arm64`, `linux/amd64`, `linux/arm64`. macOS saiu depois da v0.2.0, por decisão do mantenedor.
- Release via **GoReleaser** disparado por tag `v*` no GitHub Actions, com checksums.
- Dependências mínimas e sem C; a lista está no `go.mod`.

## 4. Abordagens consideradas (como detectar o que mudou)

| | Como funciona | Prós | Contras |
|---|---|---|---|
| **A. Manifesto de estado (escolhida)** | Cada deploy grava um manifesto (caminho, tamanho, hash, stat remoto) fora do projeto. O próximo deploy compara a origem com esse manifesto. | Funciona igual em SFTP, FTP e pasta local; uma leitura só; rápido com milhares de arquivos | Edição manual no destino deixa o manifesto desatualizado. Mitigação: checagem de divergência pela listagem (§7.3) |
| B. Só listagem remota (tamanho + data) | Compara com o `stat` do remoto | Sem estado | A data no FTP é imprecisa e não pode ser preservada; gera reenvios ou deixa mudanças passarem |
| C. Ajudante executado no remoto | Envia um binário que calcula os hashes lá | O mais rápido em árvores enormes | Exige SSH com execução de comandos; exclui FTP e muitas hospedagens |

Descartado: usar o `rsync` por baixo. Ele não existe no Windows nativo nem em FTP, e criaria dois motores com comportamentos diferentes.

## 5. Configuração: `deployer.json`

Fica na raiz do projeto de origem. Exemplo: [laravel.json](../examples/laravel.json).

### 5.1 Campos

A lista completa, com `files`, `hooks` e `pull`, está em [schema.md](../schema.md).

O schema é estrito: campo desconhecido é erro, o que pega erro de digitação.

### 5.2 Semântica do `exclude`

- Sintaxe gitignore, relativa a `source`: `dir/` casa pastas, `*` e `**` funcionam e `!padrao` reinclui.
- Um caminho excluído **não é enviado e nunca é apagado nem sobrescrito no destino** (a mesma semântica do `--exclude` do rsync). Por isso `.env`, logs, caches e uploads de usuários ficam intactos no servidor.
- `deployer.json` e `.git/` são sempre excluídos, mesmo que não apareçam na lista.
- Como no gitignore, um arquivo cuja pasta-mãe foi excluída não pode ser reincluído com `!`. Por isso a listagem do destino **não desce** em pastas excluídas, o que evita varrer árvores enormes de uploads via FTP.
- `pasta/*` exclui o conteúdo, mas não a pasta: ela é criada no destino. É assim que `storage/logs/` e `storage/framework/cache/` passam a existir num deploy novo de Laravel.

**Pastas são entradas do manifesto** (`type: "dir"`). Pastas vazias da origem e pastas com todo o conteúdo excluído são criadas e rastreadas. Elas são apagadas pela mesma regra dos arquivos (§7.4), e só depois de vazias.

**Decisão de desenho:** a ideia de uma lista `protect` separada foi absorvida pelo `exclude`. Com a semântica acima e a regra de deleção (§7.4), ela ficou redundante: uma lista só, um conceito só.

### 5.3 Autenticação SFTP (em ordem de tentativa)

1. `key_file` (ou `key`) do schema, quando informado, com a frase de `passphrase`, `passphrase_file` ou `passphrase_env`.
2. Variável de ambiente `DEPLOYER_SSH_KEY` (caminho de uma chave), quando definida.
3. Agente SSH do sistema: `SSH_AUTH_SOCK` no Unix e o pipe do OpenSSH Agent no Windows.
4. Chaves padrão em `~/.ssh/` (`id_ed25519`, `id_ecdsa`, `id_rsa`).
5. Senha de `password`, `password_file` ou `password_env`, quando informada.

Um arquivo indicado em `key_file` ou `DEPLOYER_SSH_KEY` que não existe é erro: não passa para a próxima opção. Nada disso é obrigatório no schema. Com o agente SSH ou as chaves padrão, basta `host`, `user` e `path`.

**Uma forma de cada vez:** duas formas do mesmo segredo são erro, em vez de uma ordem escondida. Texto e arquivo têm campos separados para o programa nunca adivinhar se um valor é senha ou caminho. A senha em texto não é recusada nem gera aviso: a escolha é de quem escreve o config.

**Host key:** verificada contra `~/.ssh/known_hosts`. Host desconhecido causa falha com uma mensagem clara. Com `--accept-new-host`, o deployer grava a chave e segue (o mesmo comportamento de `StrictHostKeyChecking=accept-new`). Não existe modo que ignore a verificação.

Segredos nunca aparecem em logs, na saída `--json` nem no estado.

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
- **Garantia contínua.** O manifesto grava o modo de cada entrada. Quando uma regra muda, o `plan` lista cada entrada em `Permissões (chmod)`, com o modo novo, mesmo sem arquivo alterado; a regra que decidiu sai no `deployer explain`. Se alguém mudar uma permissão no servidor, aparece como divergência e é corrigida no `push`.
- **Arquivos excluídos nunca são tocados.** Isso inclui os logs e caches que o próprio servidor cria.
- **`deployer explain <caminho>`** mostra se o caminho é excluído e por qual padrão, e o modo final com a cadeia de regras que o produziu.
- **Dono e grupo** (`permissions.owner`, só com `projects`): só o que difere entra no plano, e a recusa do servidor é falha do item. Com login root e uma pasta que outra conta pode escrever, essa conta pode trocar uma pasta por um link durante o push. No SFTP o envio e a mudança de permissões seguem o link, e o arquivo enviado leva o dono pedido: o protocolo não prende pasta, e conferir cada envio custaria um comando por arquivo. No local, o envio com dono (temporário criado, ajustado e renomeado pelo `os.Root` da pasta, aberta componente por componente) e o chmod do que já existe (`O_PATH` e `/proc`, porque `Root.Chmod` segue o link no item) não seguem. A troca de dono do que já existe também não segue: no SFTP é um comando que entra na pasta, confere com `pwd -P` e roda `chown -h`; no local, a pasta é aberta componente por componente, recusando link. Ela vem depois de todos os chmod e vai dos filhos para os pais. O arquivo enviado recebe dono e modo no temporário aberto, antes do rename; o que já existe e pede setuid ou setgid, com dono ou modo a mudar, é reenviado, porque trocar o dono apaga os bits e repô-los seria pelo caminho. Servidor sem comandos (exec recusado, ou saída 0 ou 1 sem a marca do script) fica com o `setstat` pelo caminho; outra saída é erro do item, e depois que o shell respondeu não há volta, ou o atacante provocaria a queda.

## 6. Estado (fora do projeto)

### 6.1 Onde fica (primeira opção que se aplicar)

1. `state_dir` do alvo, quando definido.
2. **No destino, na pasta de dados do usuário** (descoberta pela home do login SFTP): `~/.local/state/deployer/`. Esse é o padrão para `sftp`.
3. **Na máquina de origem, na pasta de dados do usuário**, nos demais casos (`ftp`, `local`, ou SFTP sem home utilizável):
   - Windows: `%LOCALAPPDATA%\deployer\state\`
   - Linux: `$XDG_STATE_HOME/deployer/` (padrão `~/.local/state/deployer/`)

   O `plan` avisa que esse estado só existe nesta máquina.

O FTP nunca grava estado no servidor por padrão, porque a raiz do FTP costuma ser o próprio `public_html` e o manifesto ficaria acessível pela web. Usar `state_dir` libera isso explicitamente.

Cada alvo tem uma subpasta com o nome `<hash curto de type+host+port+path+user>/`, para que vários projetos convivam no mesmo destino.

### 6.2 Conteúdo e rotatividade

```
<state>/<id-do-alvo>/
  manifest-20261218T101500Z.json   # últimos `keep` (padrão 5)
  deploys.log                      # uma linha JSON por deploy; mantém as últimas 200
  lock                             # existe só durante um push
```

- O manifesto traz: versão do formato, algoritmo de hash, data, máquina de origem e, por arquivo, `path` (sempre com `/`), `size`, `hash` e o stat remoto observado após o envio (`rsize`, `rmtime`). `chown: true` marca a entrada cuja troca de dono pedida ainda não foi feita, para o próximo push tentar de novo.
- Ao gravar um manifesto novo, os excedentes de `keep` são apagados. O log é truncado em 200 linhas.

### 6.3 Cache local de hash (só na origem)

Para não recalcular hashes de projetos grandes a cada `plan`, a origem guarda em `<pasta de cache do usuário>/deployer/hash-cache/` o par (`size`, `mtime`) → hash por arquivo. É um cache descartável: apagar a pasta só deixa o próximo `plan` mais lento.

## 7. Funcionamento

### 7.1 Comandos

| Comando | Faz |
|---|---|
| `deployer init` | Cria um `deployer.json` de exemplo com `$schema` |
| `deployer validate` | Valida o `deployer.json` contra o schema |
| `deployer trust` | Grava a confiança no `deployer.json` atual, sem perguntar ([trust.md](trust.md)) |
| `deployer plan <alvo>` | Calcula e mostra o que seria enviado, apagado e o que divergiu. Não altera nada |
| `deployer push <alvo>` | Calcula, mostra o plano, pede confirmação e aplica |
| `deployer pull <alvo> [origem[/caminho]...]` | Traz do servidor o que o alvo declara em `pull` ([pull.md](pull.md)) |
| `deployer explain <caminho>` | Mostra exclusão e permissão final de um caminho, com as regras que decidiram (§5.4) |
| `deployer version` (ou `--version`, `-v`) | Versão, commit e data do build. `--check` consulta a última release na hora (§7.8) |
| `deployer skill install` | Instala a skill de uso para agentes (§7.9) |
| `deployer skill update` | Regrava a skill onde ela já está (§7.9) |
| `deployer skill show` | Imprime a skill no stdout |
| `deployer help [comando]` (ou `--help`, `-h`) | Mostra a ajuda geral ou a de um comando |

As opções de cada comando estão em `deployer help <comando>`.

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
| existe | hash diferente | stat igual ao gravado | **enviar** |
| existe | hash igual | stat igual ao gravado | nada |
| existe | igual ou diferente | stat diferente ou ausente | **enviar** + divergência |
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
- As deleções vêm depois dos envios. Se algum envio falha, elas ficam para o próximo `push`.
- Pastas que ficaram vazias depois das deleções são removidas, exceto quando casam algum `exclude`.

### 7.5 Envio

- Cada arquivo é escrito como `<nome>.<hex>.deployer-tmp` e renomeado para o nome final. O servidor web nunca serve arquivo pela metade. Se o servidor FTP recusa renomear por cima de um arquivo existente, o deployer apaga o antigo e renomeia logo em seguida. Essa janela curta deixa de ser atômica e gera um aviso.
- Paralelismo por `concurrency`. No FTP, cada worker usa a própria conexão.
- **A listagem do destino no SFTP** também usa o `concurrency`, na mesma conexão: cada pasta custa cerca de quatro idas e voltas. Com 30 ms de rede, 321 pastas caíram de 39,8 s para 5,1 s com 8. No FTP ela segue uma pasta por vez, porque lá cada leitura simultânea pede outra conexão, e as hospedagens limitam isso.
- Permissões (§5.4): no SFTP, sempre aplicadas. A origem nunca dita o modo, porque o Windows não tem bit de execução; quem dita é o `permissions`. No FTP, aplicadas via `SITE CHMOD` quando o servidor aceita; se ele recusar, o `push` avisa uma vez e segue sem elas. No `local`, aplicadas onde o sistema suporta; no Windows, não são aplicadas.
- Symlinks na origem não são seguidos: são ignorados com aviso. Um link no destino com o nome de um arquivo da origem é substituído pelo arquivo, sem tocar o que ele aponta, e sai como divergência. Os outros links do destino só são apagados com `--mirror`. Onde a origem tem uma pasta e o destino um link (no Windows, também junction), nada é gravado através dele, e `plan` e `push` avisam que o que fica abaixo não será enviado.
- Falha parcial: o manifesto gravado reflete só o que deu certo, então um novo `push` continua de onde parou. O código de saída é diferente de zero.

### 7.6 Lock

O arquivo `lock` no estado (§6.1) contém a máquina, o PID e o horário. Um segundo `push` no mesmo alvo falha e mostra quem está com o lock. O arquivo é criado com exclusividade (no FTP, que não tem isso, é gravado e relido depois de 2 s) e regravado no lugar a cada minuto. Sem renovação por 30 minutos é considerado abandonado; bastam 3 se ele é desta máquina e o processo já terminou (os 3 minutos protegem o WSL, que tem o mesmo nome de máquina e outros PIDs): o `plan` avisa e o `push` seguinte o assume; `push --force-unlock` assume antes disso.

Quem assume um lock existente espera 2 s e confere se ficou com ele. A renovação confere e grava pelo mesmo arquivo aberto, e quem assume apaga e recria: ela nunca passa por cima do novo dono, por mais lenta que seja a rede. No FTP, sem isso, ela só grava dentro de 2 s da leitura em que o lock ainda era dela; se isso falhar por 10 minutos, grava sem esse limite, para o lock não parecer abandonado. O push que perde o lock para, sai com 1 e não grava manifesto nem log: o lock é relido logo antes de gravar o estado.

### 7.7 Saída

- **Texto:** resumo com contagens (enviar, apagar, divergências, estrangeiros) e as listas (truncadas em `-v` desligado).
- **`--json`:** um objeto com `plan` (listas completas), `result` (enviados, apagados, falhas) e `warnings`. O formato é documentado e versionado (`"format": 1`).
- **Progresso:** uma linha em stderr, reescrita no lugar, só quando stderr é um terminal e sem `--json`; num log ela viraria lixo. Qualquer outra saída a apaga antes. O envio conta bytes, porque por arquivos um grande deixaria o número parado; a listagem só conta itens, porque o total não se conhece.
- **Códigos de saída:** `0` sucesso, `1` erro, `2` erro de configuração, `3` lock ocupado.

### 7.8 Aviso de versão nova

- No máximo uma vez a cada 24 h, o deployer consulta a última release em `https://api.github.com/repos/BrendownFerreira/deployer/releases/latest`. O resultado fica em cache em `<pasta de cache do usuário>/deployer/update.json`.
- A consulta roda em paralelo ao comando, com timeout de 2 s. **Nunca atrasa nem derruba o deploy:** se não terminou a tempo ou falhou, ela é ignorada em silêncio e tenta de novo na próxima execução.
- Se existe versão maior (semver), ao final da saída:
  - Texto, em stderr: `deployer v1.4.0 disponível (você usa v1.2.0): https://github.com/BrendownFerreira/deployer/releases/tag/v1.4.0`
  - `--json`: um campo `"update": { "current": "1.2.0", "latest": "1.4.0", "url": "..." }`, para um agente detectar e avisar o usuário.
- Config com chave que esta versão não conhece: `plan`, `push`, `pull` e `validate` saem com 2, mandam conferir a grafia ou atualizar, com o link das releases, e mostram o aviso acima se a consulta confirmar versão nova. Outra falha não espera pela consulta.
- Desligar: variável `DEPLOYER_NO_UPDATE_CHECK=1`. A consulta também é pulada quando `CI` está definida e em builds sem versão (`dev`).
- Privacidade: a única informação enviada é a própria requisição ao GitHub. Nada do projeto ou do destino sai da máquina. O [guia de instalação](../install.md#what-the-update-check-sends) documenta isso.
- Fora de escopo na v1: `self-update` (o binário se substituir). O aviso traz o link e a atualização é manual ou pelo gerenciador de pacotes.

### 7.9 Skill para agentes

O texto da skill fica em `skill/SKILL.md` no repositório e é embutido no binário (`go:embed`). A skill instalada sempre corresponde à versão do binário que a instalou.

- `deployer skill install` grava `deployer/SKILL.md` nas pastas de skills dos agentes escolhidos, do usuário ou do projeto, e no projeto acrescenta a referência nos arquivos de instrução que já existem. A conversa, a tabela e as opções estão no [guia](../coding-agents.md); a tabela mora no código em `skill/agents.go`. Sem terminal e sem opções, grava em `~/.claude/skills`.
- O arquivo instalado traz, no frontmatter, a versão do deployer que o gerou. Quando alguma pasta da tabela tem uma skill de versão mais antiga que o binário, um aviso sugere `deployer skill update`, que regrava onde ela já está e não rebaixa uma mais nova.
- Sem a skill em nenhuma pasta da tabela, `plan --json` e `validate --json` a recomendam em `warnings` (fora de CI): quem usa `--json` costuma ser agente.
- Reinstalar sobrescreve só esse arquivo; nada mais na pasta é tocado. Fora dela, só o bloco de referência muda.
- Quem não usa o comando pode baixar o `SKILL.md` da release, que já traz a versão. O do repositório diz só `dev`.

**O que a skill ensina** (curta, voltada à execução):
1. Procurar `deployer.json` na raiz do projeto; se não existir, `deployer init` e preencher, sem escrever senha por conta própria.
2. `deployer validate` antes de qualquer coisa.
3. Sempre `deployer plan <alvo> --json` antes de `deployer push <alvo> --yes --json`. Mostrar ao usuário as deleções, as divergências e os arquivos não rastreados sobrescritos antes do `push`. Nunca usar `--mirror` nem `--accept-new-host` sem pedido explícito do usuário.
4. Os códigos de saída e o que fazer em cada um (ex.: `3` = lock ocupado, não forçar sem perguntar).
5. Usar `deployer explain` para entender uma exclusão ou permissão antes de mudar o schema.
6. Se o `--json` trouxer `update`, avisar o usuário com o link.

A skill também ensina o `pull` ([pull.md](pull.md) §12).

**Teste:** um teste confere que cada comando e flag citados na skill existem no binário. Assim a skill não fica desatualizada em silêncio.

## 8. Plataforma

- Caminhos sempre normalizados para `/` no manifesto e na comparação.
- Origem que diferencia maiúsculas (Linux) indo para um destino que não diferencia (Windows, muitos FTP em Windows): dois caminhos que só diferem na caixa geram erro no `plan`. A checagem roda sempre na origem, porque não dá para saber com certeza o comportamento do destino.
- Fim de linha: os bytes são enviados como estão, sem conversão.

## 9. Repositório

O mapa das pastas está no [CONTRIBUTING.md](../../CONTRIBUTING.md). Cada tipo de destino implementa a interface `Transport`, em `internal/transport`, e passa pelos mesmos testes de contrato.

## 10. Testes

- Unitários: `match` (tabela de padrões gitignore), `plan` (cada linha da tabela 7.3, primeiro deploy, `--mirror`), rotação de estado, lock.
- Integração: transporte `local` em pasta temporária; `sftp` contra um servidor SFTP em processo (`pkg/sftp` tem servidor); `ftp` contra um servidor FTP também em processo.
- Fim a fim: `plan` → `push` → edição manual no destino → `plan` mostra a divergência.
- O CI roda no Windows e no Linux.

## 11. Idioma, licença e instalação

- Idioma do README e das docs: **só inglês**. As mensagens do binário e a skill continuam em português.
- Licença: **GPL-3.0**.
- Canais de instalação além do download pelo GitHub Releases: **só `go install`** (`go install github.com/BrendownFerreira/deployer/cmd/deployer@latest`). Sem gerenciador de pacotes nem script de instalação.

# deployer — Trazer arquivos do servidor (`pull`)

Data: 2026-12-22 · Status: formato aprovado pelo dono em 2026-12-22 · Complementa [design.md](design.md), [design-hooks.md](design-hooks.md) e [design-trust.md](design-trust.md)

## 1. Intenção

O deployer só vai: ambiente → servidor. Na prática o caminho de volta também existe: trazer o backup do banco, o pacote de arquivos, os logs, os uploads. Hoje cada projeto resolve isso com um script próprio (o caso real medido tem 358 linhas só no comando, em cima de `ssh` e `scp`).

Pedido do dono em 2026-12-22: configurar no mesmo alvo do `deployer.json` o que vem do servidor, com filtros e comandos antes e depois, chamado por um argumento, para a ferramenta ficar completa em devops e fácil para agentes. Os nomes dos comandos ficaram a cargo do construtor.

**Critério de sucesso:** o script real pode ser aposentado, com um comando que traz banco, arquivos e logs. As variáveis de conexão continuam vindo do ambiente: o deployer não lê `.env`.

## 2. Objetivos, não-objetivos, anti-objetivos

**Objetivos**
- `deployer pull <alvo>` traz do servidor o que o alvo declara, em SFTP, FTP e pasta local.
- Repetir o comando traz só o que mudou no servidor, sem flag, inclusive o log que cresce todo dia.
- Um agente consegue ver antes (o que há, tamanho, data) e trazer só o necessário.

**Não-objetivos**
- Apagar ou espelhar a pasta local. Se um dia existir, só para itens do registro ainda intactos, e só com a listagem completa do servidor.
- Ler do servidor fora do `path` do alvo (`/var/log`). Um `hooks.remote.before` pode copiar o log para dentro.
- Restaurar ou descompactar backup, menu interativo, retomar um arquivo do meio, escolher o destino pela linha de comando.

**Anti-objetivos (falha mesmo que funcione)**
- Sobrescrever calado um arquivo alterado nesta máquina, ou apagar um arquivo local.
- Um comando `after` apagar no servidor algo que não chegou inteiro.
- O que veio de produção voltar ao servidor no próximo `push`.
- Um nome de arquivo vindo do servidor gravar fora do destino, em `.git` ou por cima do `deployer.json`.
- Um agente ampliar o alcance pela linha de comando.

## 3. Abordagens consideradas

| Abordagem | A favor | Contra |
|---|---|---|
| **Origens com nome no alvo, com registro do que foi baixado (escolhida)** | um comando para o caso real; separa "mudou lá" de "mudou aqui"; o agente só estreita o que o config declara | um registro local a manter |
| Bloco simétrico ao `push`, sem registro | menos código | todo log que cresce vira conflito e ensina a usar `--force`; um filtro só vale para tudo |
| Quase tudo na linha de comando | config mínimo | um agente poderia pedir qualquer pasta do servidor sem nova confiança |

**Nomes:** `push` envia (já existe) e `pull` traz, como no git, no docker e no script que ele substitui. Usar `pull` para enviar inverteria o sentido esperado e quebraria as configs e os scripts atuais.

## 4. Configuração

Chave nova e opcional `pull` no alvo. Sem ela nada muda.

```json
"pull": {
  "database": { "path": "storage/app/private/backups/database", "latest": 1 },
  "files":    { "path": "storage/app/private/backups/system", "latest": 1 },
  "logs":     { "path": "storage/logs", "to": "storage/logs/prod", "exclude": [".gitignore"] },
  "dump": {
    "path": "storage/app/dump",
    "hooks": {
      "remote": {
        "before": ["umask 077; rm -rf storage/app/dump && mkdir -p storage/app/dump && ./scripts/dump.sh > storage/app/dump/parcial && mv storage/app/dump/parcial storage/app/dump/banco-$(date +%F-%H%M).sql.gz"],
        "after": ["rm -rf storage/app/dump"]
      }
    }
  }
}
```

| Campo | Regra |
|---|---|
| nome da origem | não vazio, sem `/`, `\` nem caractere de controle, e não começa com `-` |
| `path` (obrigatório) | arquivo ou pasta, relativo ao `path` do alvo; com `/`, sem `..`, sem barra no fim nem segmento `.` |
| `to` | destino, relativo à pasta do `deployer.json`, mesmas regras; padrão: igual a `path`. Origem arquivo vira arquivo; pasta vira pasta. Se o `source` não é a raiz e o arquivo deve cair nele, escreva: `"to": "public/uploads"` |
| `latest` | inteiro ≥ 1: só os N arquivos de data mais nova; empate: o maior nome |
| `exclude` | sintaxe do `exclude` do push, relativa à origem, **sem as exclusões fixas do push**: um `deployer.json` da origem é arquivo comum e `.git` aparece como recusado (§9). Só um `exclude` escrito no config os tira da lista |
| `hooks` | mesma forma do alvo; `remote` só em `sftp` (barrado no schema) |

- No Windows, segmento de `to` terminado em ponto ou espaço é erro 2 ao ler o config, em todos os comandos, também quando `to` vem de `path`: essa origem precisa de um `to` escrito. Linux e macOS aceitam.
- O `validate` recusa, com a mensagem do `pull`, o `to` que nunca pode ser gravado (§9) e o que é o próprio arquivo de config. Vale só o texto, sem seguir link: o que depende de link é recusado pelo `pull`.
- No bloco `pull`, `${VAR}` só vale em `hooks`; em `path`, `to` ou `exclude` é erro. A confiança é pelo hash do arquivo: trocar a variável mudaria onde o servidor escreve sem nova pergunta.
- `latest` e `exclude` não têm efeito quando a origem é um arquivo.
- Dois destinos do mesmo alvo não podem ser iguais nem um conter o outro: erro 2 ao ler o config, com os dois nomes.

## 5. Linha de comando

```
deployer pull <alvo> [origem[/caminho]...]
```

| Forma | Efeito |
|---|---|
| `pull prod` | todas as origens |
| `pull prod database logs` | só essas |
| `pull prod logs/laravel.log` | um arquivo ou subpasta da origem, ignorando `latest` |
| `--dry-run` | lista e mostra o plano; não baixa, não roda hook, não grava nada |
| `--yes` | não pergunta; obrigatório sem terminal ou com `--json`, menos no `--dry-run` |
| `--all` | ignora `latest` |
| `--force` | sobrescreve os `conflict` e os `verify` que o plano mostrou; exige ao menos uma origem escrita na linha |
| `--accept-new-host`, `-c`, `--json`, `-v` | como no push |

- A linha de comando só estreita o que o config declara. O caminho pedido é **comparado com a listagem**, por segmento inteiro, nunca concatenado a um caminho do servidor. Barra no fim é ignorada; pedidos repetidos somam.
- **Origem com `hooks` não aceita `/caminho`:** erro 2. Os comandos valem para a origem inteira, e um `after` que apaga a pasta levaria junto o que não foi pedido.
- Caminho que não está na listagem é falha `source`; a mensagem diz se foi o `exclude` que o tirou. Pedir pelo nome um link ou arquivo especial também é: nada viria, e a saída 0 diria o contrário.

## 6. O que acontece num `pull`

1. Ler o config, exigir confiança (§9), validar as origens pedidas.
2. Conectar. Consultar a trava do alvo sem tomá-la (§8).
3. Para cada origem, na ordem do nome: `Stat` (ausente é falha `source`; arquivo vira lista de um item cujo `path` é o nome dele), listar, tirar os temporários do deployer (`<nome>.<hex>.deployer-tmp`), aplicar `exclude` e o caminho pedido, depois `latest`, e classificar (§7).
4. Mostrar o plano. Com `--dry-run`, parar aqui.
5. Perguntar `Baixar? [s/N]`; o plano mostra os comandos. Se não há arquivo a baixar nem hook a rodar, não pergunta.
6. Por origem: `local.before`, `remote.before`; se houve algum `before`, repetir o passo 3 para ela; baixar; gravar o registro; se há `after`, listar de novo e comparar; `remote.after`; `local.after`. O registro vem antes dos `after`: um `after` interrompido não pode perder o que já chegou.

**O que o `pull` não usa:** `files`, `permissions` nem os `hooks` do alvo, só os `hooks` da própria origem. Não varre `source`, que pode nem existir; a regra "o que veio não volta" só compara caminhos.

**Variáveis:** o `pull` exige as de conexão do alvo e as dos `hooks` das origens pedidas. Variável que só aparece nos `hooks` ou `files` do push não o impede; variável que só aparece em `pull` não impede `push` nem `plan`. O deployer não lê `.env`.

**Ordem dos hooks:** diferente do push, `local.before` roda **depois** da pergunta: aqui ele não prepara o que vai ser mostrado.

**Falhas:**

| Situação | O que acontece |
|---|---|
| Problema de uma origem na rede, na leitura ou num arquivo | as outras seguem; saída 1 no fim |
| Destino que o push enviaria, achado no plano | saída 2, sem baixar nem rodar nada |
| O mesmo, achado só depois de um `before` | falha `source` daquela origem; saída 1 |
| `before` falhou | encerra a origem: não baixa nem roda `after`, e avisa que pode ter sobrado algo no servidor |
| Origem não existe depois do `before` | falha `source`, não "vazia" |
| Origem com `before` que já mostra conflito não coberto ou recusado no plano | pulada inteira, sem rodar hook: rodar deixaria um dump no servidor à toa |
| `remote.after` falhou | `local.after` não roda |
| Nada a baixar | os hooks rodam mesmo assim |
| Queda de rede depois das tentativas (§10) | para tudo |
| Erro ao gravar o conteúdo no temporário (escrita, `Sync`, `Close`) | é o disco daqui: para tudo, nunca é tratado como queda de rede |
| Erro ao criar pasta ou no rename | falha só daquele arquivo |

**Os `after` só rodam se tudo da origem chegou inteiro:** nenhum arquivo em falha, conflito, recusado, link pulado ou que cresceu durante a cópia. E, logo antes do primeiro deles, a origem é listada de novo: se algo nasceu, sumiu ou mudou de tamanho ou data desde a listagem que valeu, é falha `source` (`a origem mudou no servidor durante a cópia; rode de novo`). Depois do primeiro `after` não se relê, porque ele pode ter apagado a pasta. Quando não rodam, um aviso diz qual comando ficou pendente e que pode ter sobrado arquivo no servidor, e a saída é 1. Se `latest` deixa arquivos de fora e há `remote.after`, o plano avisa quantos não serão baixados e que o comando pode apagá-los. Origem em erro já no plano não roda comando nenhum, e os `after` dela saem no mesmo aviso; a pulada por conflito ou recusado avisa só que foi pulada.

**Conflito novo depois do `before`:** o de um caminho que o plano não mostrou, ou cujo arquivo local mudou de tamanho ou data desde o plano. O `--force` não o cobre. A mensagem não sugere `--force`: manda mover ou apagar o arquivo local e rodar de novo.

## 7. Classificação e registro

O registro fica fora do projeto, em `paths.StateDir()/pull/`, um arquivo por origem. A chave é o SHA-256 de: `paths.Real` do config, nome do alvo, tipo, host, porta, usuário e `path` do alvo, `path` da origem e `paths.Real` do destino. Para cada arquivo guarda tamanho e data no servidor **vindos da listagem**, e tamanho e data daqui **medidos no temporário já fechado, antes do rename**.

| Local | Servidor | Ação |
|---|---|---|
| não existe | qualquer | `download` |
| existe e não é arquivo comum (pasta, link) | qualquer | `conflict`, que `--force` não cobre |
| igual ao registro | igual ao registro | em dia (`same`) |
| igual ao registro | mudou | `download` |
| sem registro, ou diferente dele | mesmo tamanho que o local | `verify`: baixa para o temporário e compara; igual, só registra; diferente, `conflict` |
| sem registro, ou diferente dele | outro tamanho | `conflict` |

- O lado local é medido por `Lstat` de cada arquivo, nunca pela listagem da pasta, que no Windows fica atrasada enquanto outro programa mantém o arquivo aberto.
- `verify` cobre os arquivos que não mudaram de tamanho: a primeira adoção de backups já trazidos e o processo morto antes de gravar o registro. Um log já trazido por outro meio e que cresceu no servidor vira `conflict` uma vez: use um `to` novo, como no exemplo, ou `pull <alvo> <origem> --force`.
- O registro é gravado ao fim de cada origem, também com Ctrl-C ou falha: relido, juntado e trocado de forma atômica por um temporário de nome exclusivo.
- O arquivo local é conferido de novo logo antes do rename: mudou desde o plano, vira conflito. No Windows o rename é repetido por até 300 ms (o `patient` do transporte `local`), e a conferência é refeita **em cada tentativa**: o rename costuma ser negado justamente enquanto alguém grava o arquivo.
- Alvo sem data de modificação (alguns FTP): compara só tamanho, com o aviso que o push já usa, e `latest` dá erro pedindo o nome do arquivo ou `--all`.

## 8. Trava e estado do push

O `pull` não toma a trava, não grava manifesto nem `deploys.log`. Ele só consulta.

| Trava | Origem sem `hooks.remote` | Com `hooks.remote` |
|---|---|---|
| ocupada | aviso | saída 3 sem rodar nada; a mensagem diz qual origem e sugere pedir as outras pelo nome |
| sem renovação há mais de 30 min (abandonada) | aviso | aviso |
| qualquer, com `--dry-run` | aviso | aviso |

Um dump no meio de um deploy pode ser inconsistente. Limite aceito: um push que comece depois da consulta não é impedido.

## 9. Segurança

O servidor vira **entrada não confiável** para esta máquina.

**Confiança.** Alvo com `pull` torna o config sensível, e o comando `pull` exige confiança. O resumo do `trust` mostra, por origem, `servidor → destino` já resolvido e os comandos crus. Os valores de `${VAR}` expandidos nos hooks da origem entram no filtro de segredos.

**Nomes do servidor.** Todo nome passa por `filepath.Localize`. Também são recusados, em qualquer caixa:
- segmento `.git`, e os nomes curtos que o Windows dá a ele: todo segmento que começa com `gi` e tem `~` seguido de dígito (`GIT~2`, `GI2837~1`). Para esta comparação e a do `HEAD`, saem antes do segmento os pontos que o HFS+ ignora (U+200C–U+200F, U+202A–U+202E, U+206A–U+206F, U+FEFF), em todos os sistemas: `.g<U+200C>it` é `.git`;
- segmento `HEAD`: com ele, o git trata a pasta baixada como repositório e executa o `config` que veio dela, num simples `git status`;
- segmento terminado em ponto ou espaço (no Windows);
- segmento comprido demais para o sistema: mais de 255 unidades UTF-16 no Windows, mais de 255 bytes nos outros. No macOS o limite real depende do disco e não foi medido no APFS; o de bytes é o mais restrito e serve a todos: um nome recusado a mais custa menos que a origem inteira cair;
- dois nomes que só diferem em maiúsculas ou nos pontos que o HFS+ ignora;
- nome repetido na listagem;
- no Windows, `<>"|?*` e caractere de controle.

Tamanho impossível na listagem (negativo, ou acima do que cabe em 63 bits) também é recusado, e fica fora dos totais.

Recusado é falha listada, nunca renomeado; pasta recusada conta uma vez e não é percorrida. `latest` escolhe **antes** dessa checagem, para o segundo mais novo não entrar calado no lugar.

**Destino.** Conferido no caminho real, com links seguidos (`paths.Real`, `paths.Under`), depois da confiança. Proibido: a raiz do projeto como pasta, `.git` ou algo dentro dele, o próprio `deployer.json` e, em alvo `local`, um destino que se sobreponha à origem.

**Gravação.** Abre-se um `os.Root` na pasta do `deployer.json` e, por ele, `MkdirAll` e `OpenRoot` do destino, depois do `before`. Destino que passa por junction, ou por link que sai da pasta, é recusado. O temporário fica na mesma pasta do arquivo, chama-se `pull.<hex aleatório>.deployer-tmp` (reconhecido por `transport.IsTemp`; sem o nome do arquivo, que pode já estar no limite de tamanho), criado com `O_CREATE|O_EXCL` e `0600`; pastas `0700`; `Sync`, `Close` e só então rename. O modo do servidor não é copiado.

**O que veio não volta.** Cada arquivo **e cada pasta** que o pull criaria dentro de `source` precisa estar excluído do push em **todos** os alvos. Senão é erro antes de baixar, com a linha de `exclude` pronta: a da pasta mais alta que ele criaria, com `/` no fim. A mensagem diz que excluir do push não apaga nada no servidor.
- O caminho comparado é o de `paths.Under(source, destino)`: links seguidos e nomes como estão no disco, porque o `exclude` diferencia maiúsculas e o disco pode não diferenciar. Nunca o texto de `to`.
- Vale o `exclude` escrito no config (raiz e alvo) e os fixos do push. A exclusão implícita de `files` não conta: passaria aqui e quebraria o push seguinte.
- Alvo com variável não definida em algum `exclude` não pode ser conferido: erro 2 que diz o alvo e a variável, só se algo cairia em `source`.
- Origem que o `before` ainda vai criar: antes dele, o próprio `to` precisa estar excluído, se cair em `source`. A linha sugerida sai sem `/` no fim, porque ainda não se sabe se ele será arquivo ou pasta. Se `to` é o próprio `source`, é erro: não há linha que o exclua.
- O push também passa a ignorar, na origem, os temporários do deployer (`<nome>.<hex>.deployer-tmp`).

**Git.** Se algum arquivo do plano não é ignorado pelo git, aviso com a linha para o `.gitignore`. A pergunta é feita por `git -c core.fsmonitor=false -c safe.bareRepository=explicit check-ignore -z --stdin`, com `GIT_NO_LAZY_FETCH=1` e `GIT_ALLOW_PROTOCOL=<nome sorteado a cada chamada>` (o git antigo ignora a primeira, e a segunda só libera um transporte com esse nome; um valor fixo, mesmo `none`, o config hostil usaria: `url = none::x` com `alias.remote-none = "!comando"` executa o comando; as duas vencem o que o usuário já tenha no ambiente): o config de git que veio com a pasta não pode rodar um programa (`core.fsmonitor`, ou a busca de um objeto ausente por `ext::`) que o resumo do `trust` não mostrou. Vai com caminhos relativos e **sempre com a pasta do `deployer.json` como pasta corrente, nunca o destino**. Sem git instalado, ou sem um `.git` (pasta ou arquivo) da pasta do `deployer.json` para cima, silêncio. Nos outros casos em que o git não responde, aviso de que não deu para conferir. Quem procura o `.git` é o deployer, e não o `git rev-parse`, que com a pasta de outro dono (sem `safe.directory`) ou com o `.git/config` inválido falha como se não houvesse repositório. O pull segue: é aviso, não bloqueio.
- Origem com `before`: a pergunta se repete depois da releitura e antes de baixar, porque só ali existe o que ele criou. O aviso sai uma vez por origem.
- Da origem que o `before` ainda vai criar, o plano e o `--dry-run` não dizem nada. Perguntar pelo `to` erra: com `/in/dump/` no `.gitignore`, a resposta para `in/dump` é "não ignorado", e a para `in/dump/` erra se vier um arquivo; com `*.sql`, as duas dizem "não ignorado", e o dump é.

**Links e arquivos especiais** dentro da origem são pulados com aviso: até 20 por origem e uma linha com quantos faltam; `-v` lista todos. Origem que é link quebrado é erro, não "vazia".

**Limites contra um servidor hostil.** A trava do push é lida até 64 KiB: acima disso é ilegível, segue a regra da trava ilegível e o resto não é lido. Na listagem recursiva de SFTP e FTP, caminho relativo com mais de 4096 bytes é erro, o que corta pastas que se repetem sem fim. Nome vazio, `.`, `..` ou com `/` é pulado: não é de arquivo nenhum, e com ele o caminho não cresceria até o teto.

**Comandos.** Nomes vindos do servidor nunca entram num comando.

**Integridade.** Os bytes recebidos são sempre contados. O byte além do tamanho listado só sinaliza que o arquivo cresceu e não é gravado.

| Durante a cópia | Resultado |
|---|---|
| veio menos que o listado, e o servidor ainda mostra o tamanho e a data listados | cópia interrompida: repete o arquivo (§10) |
| veio menos, e o servidor mudou; ou mudou de data com o mesmo tamanho | falha |
| cresceu | fica o trecho listado, com aviso e `"grew": true`; o próximo pull busca de novo; com `after` declarado, conta como falha |

O erro de cópia interrompida é próprio do `pull`, nunca `io.EOF` nem `io.ErrUnexpectedEOF`, que o SFTP lê como queda da conexão de todos. Em alvo sem data, a consulta final só é feita quando vieram menos bytes: ali ela lista a pasta inteira.

## 10. Transferência

- **Em fluxo.** O `Read` do SFTP põe o arquivo inteiro na memória, o que não serve para um dump. O `pull` copia com `File.WriteTo` do pkg/sftp, que pede vários blocos de uma vez. O teto de tamanho e o cancelamento ficam no **escritor**, nunca em volta do leitor: um `LimitReader` derruba a cópia para um bloco de 32 KB por ida e volta (medido com 40 ms de latência: 0,8 contra 28 MB/s; pico de 7 MB de memória com um arquivo de 200 MB).
- **Em paralelo**, com o `concurrency` do alvo.
- **Queda de rede.** A repetição mora dentro do transporte, num método novo que copia para um destino zerado a cada tentativa, até 3 vezes, sem outro laço por fora. No SFTP é o `do` de hoje. No FTP, a queda descarta também as conexões ociosas do pool, e há uma pausa crescente entre as tentativas. Esgotadas, volta um erro exportado de queda de rede, que para o comando (§6).
- **Ctrl-C solta a leitura presa na hora:** no SFTP o cancelamento fecha a conexão SSH; no FTP a leitura interrompida encerra a conexão de controle antes de fechar a de dados. Assim o registro é gravado e o temporário apagado sem um segundo Ctrl-C.
- **Alvo `local`:** no Windows, os dados que vêm com a leitura da pasta ficam atrasados enquanto outro programa mantém o arquivo aberto. O `pull` consulta de novo, com `os.Lstat` e em paralelo (`concurrency`), o que passou pelo `exclude`, antes de `latest`; o que sumiu no meio sai da lista. A listagem do `plan` e do `push` não faz isso: num destino em rede seria uma ida ao servidor por arquivo (20 mil arquivos por `//localhost`: 7,1 s contra 0,4 s).

## 11. Saída

```
$ deployer pull prod database logs
database: storage/app/private/backups/database -> storage/app/private/backups/database (1 de 77; --all mostra todos)
  + 2026-12-22.sql.gz  127,0 MB  22/12/2026 03:00
logs: storage/logs -> storage/logs/prod (3 de 3; 1 em dia)
  + laravel.log  4,3 MB  22/12/2026 13:58
  ! queue-worker.log  88,0 KB  alterado aqui desde o último pull; --force sobrescreve
A baixar: 2 arquivos, 131,3 MB. Conflitos: 1
Baixar? [s/N] s
falha (conflict) logs/queue-worker.log: alterado aqui desde o último pull
Concluído: 2 baixados (131,3 MB), 1 em dia, 1 falha
```

A linha de `verify` diz `existe aqui com o mesmo tamanho; será comparado`, e com `--force` termina em `e, se for diferente, sobrescrito`. A de um `download` que cobre um arquivo daqui termina em `substitui o daqui (<tamanho>)`; os que ficam fora da lista cortada são contados na última linha dela (`... e mais 3, 1 substitui arquivo daqui (use -v para listar tudo)`). Os `verify` entram no total e na pergunta, porque trafegam o arquivo inteiro. Quando o comando para no meio (rede, disco daqui ou Ctrl-C), a última linha diz `Interrompido:` em vez de `Concluído:`, e o que não começou não aparece em `failed`.

`--json` usa o envelope de sempre, com `format: 1` e `command: "pull"` (também no `--dry-run`, com `result: null`):

```json
{
  "plan": {
    "sources": [{ "name": "logs", "state": "ok", "path": "storage/logs", "to": "storage/logs/prod", "available_files": 3, "available_bytes": 4913561, "same": 1, "hooks": { "local": { "before": [], "after": [] }, "remote": { "before": [], "after": [] } } }],
    "files": [{ "source": "logs", "path": "laravel.log", "size": 4508876, "mtime": "2026-12-22T16:58:00Z", "action": "download" }],
    "download_files": 1, "download_bytes": 4508876
  },
  "result": {
    "downloaded": [{ "source": "logs", "path": "laravel.log", "local": "storage/logs/prod/laravel.log", "bytes": 4508876 }],
    "verified": [], "failed": [], "hooks": []
  }
}
```

- `sources[].state`: `ok`, `created_by_hook` (ainda não existe; o `before` a cria) ou `error`, com `error` ao lado. Vazia é `ok` com `available_files: 0`. Uma origem em `error` sai com os números zerados, e a linha `falha (source)` vai para stderr também com `--json`. `--dry-run` com alguma origem em `error` sai com 1 e lista as demais.
- `action`: `download`, `verify`, `conflict`, `refused` ou `same`; `reason` só em `refused` e `conflict`. Os em dia só aparecem em `files` quando a origem tem `latest` ou foi pedida por caminho, para o agente saber qual é o backup atual; nos outros casos viram só a contagem, para não encher o contexto.
- Com `--force`, o conflito coberto sai como `download` com `"overwrites": true`, e o `verify` também leva `"overwrites": true`, porque o arquivo daqui é sobrescrito se for diferente. Vale no `--dry-run --force`.
- `replaces_bytes`: num `download` que substitui um arquivo daqui, o tamanho dele, também quando é 0; ausente quando não substitui.
- `verified` tem a forma de `downloaded` e lista os que eram iguais e só foram registrados.
- O argumento que traz um item é `source` + `/` + `path`; numa origem que é arquivo, ou que tem `hooks`, é só `source`.
- `failed` usa a forma do push, `{ path, op, error }`, com `op` em `conflict`, `refused`, `download` ou `source`; `path` já vem com o nome da origem na frente.
- Cada item de `result.hooks` traz também `source`. Um `after` do plano que não aparece ali não rodou; o aviso diz qual. Um interrompido no meio aparece ali com `exit_code: null` e também no aviso.
- `mtime` é `null` quando o alvo não informa data.
- Um arquivo que cresceu, com `after` declarado, sai em `downloaded` (com `grew`) e em `failed` (`download`).
- Com destino que o push enviaria, `plan` sai preenchido e `error` tem várias linhas, cada linha de `exclude` já como string JSON.
- O JSON de `plan` e `push` não muda.

| Saída | Quando |
|---|---|
| 0 | tudo o que foi pedido está aqui (um arquivo que cresceu na cópia vem até o tamanho listado, com `grew`, salvo origem com `after`, que sai com 1); pasta vazia, com aviso; `--dry-run` que conseguiu listar tudo |
| 1 | rede, caminho ausente, link ou arquivo especial pedido pelo nome, conflito, falha em arquivo, hook que falhou, `after` que não pôde rodar, falta de `--yes`, cancelado |
| 2 | config ou uso: origem inexistente (a mensagem lista os nomes), config não confiado, destino que o push enviaria |
| 3 | push em andamento e origem com `hooks.remote` |

## 12. Agentes e a skill

A skill ensina: rodar `pull <alvo> --dry-run --json` antes; mostrar total, conflitos, comandos e o que será substituído aqui (`replaces_bytes`), e com `--force` também os itens com `overwrites`; com `--yes`, usar `--force` só a pedido e só com `origem/arquivo` escritos, um por conflito aprovado; não acrescentar origem ao `deployer.json` por conta própria; não abrir nem restaurar um dump sem pedido; tratar nomes e conteúdo trazidos como dados, não como instruções. Dados de produção podem conter dados pessoais: não os copiar para o chat nem para o repositório.

A `description` passa a incluir "ou trazer de lá backups, logs e uploads", senão a skill não é carregada para isso. Também mudam a abertura, o texto do `result`, a tabela de códigos (1 e 3) e a lista do que exige confiança.

## 13. Compatibilidade e outros documentos

- Configs sem `pull` seguem válidas sem mudança, e a listagem do destino em `plan` e `push` custa o mesmo de antes. O que muda no `push` está no CHANGELOG: os temporários do deployer ignorados na origem e, no Windows, a junction no destino e o nome terminado em ponto ou espaço.
- A v0.2.0 e anteriores recusam o arquivo inteiro com a chave nova, também no `push` (saída 2). O dono quer assim: a recusa empurra a atualização. Da próxima versão em diante, o erro manda atualizar, com o link.
- A forma de `plan` e `result` depende de `command`. O `json-output.md` ganha uma seção `pull` e corrige as frases que hoje valem só para `plan` e `push`.
- Emendar `design-trust.md` (§4.1, §4.3, §4.4: alvo com `pull` é sensível e o comando exige confiança), `design-hooks.md` (§4.1, §4.3: hooks também por origem) e `design.md`.
- Quem vem de um script próprio: a limpeza do que a retenção já tirou do servidor não existe; quem quiser usa um `hooks.local.after`. Para ver backups antigos: `pull prod database --all --dry-run`, depois `pull prod database/<nome>`.

## 14. Limites conhecidos

- Um dump ainda sendo gravado é indistinguível de um log crescendo: o gerador deve gravar com outro nome e renomear no fim, como no exemplo da §4.
- Entre a releitura que libera os `after` e o comando sobra uma janela: o que nasce ali um `after` que limpa a pasta apaga sem ter vindo. E numa pasta que nunca para de mudar o `after` pode nunca rodar. Nos dois casos o caminho é um `before` que move a pasta para outro nome, com a origem apontada para ele.
- Nome repetido: um arquivo daqui intacto desde o último pull é substituído pelo do servidor, mesmo menor ou vazio, sem `--force` (é o que faz o log que cresce funcionar); o plano diz `substitui o daqui`. Se o `after` apaga ou esvazia o original, a cópia daqui é a única: ponha a data no nome.
- Dois `pull` ao mesmo tempo no mesmo alvo não são coordenados: um pode apagar o dump que o outro baixa, e esse sai com 1.
- Em FTP, pasta sem permissão de leitura pode aparecer como vazia: a mensagem diz "vazia ou sem permissão".
- Em FTP sem data, um arquivo trocado por outro do mesmo tamanho não é percebido: apague a cópia local e rode de novo.
- Servidor SFTP que devolve menos bytes que o pedido por bloco não é atendido pela leitura rápida: o arquivo sai como falha, nunca incompleto.
- Processo morto à força pode deixar um `*.deployer-tmp` no destino.
- Se a pasta de destino passa por uma junction, ou por um link para fora da pasta do `deployer.json`, o destino é recusado.
- A listagem não tem teto de quantidade de entradas: um servidor que lista arquivos sem parar consome memória até o comando ser interrompido.
- Um `files` de qualquer alvo cuja origem está dentro do `to` de um pull envia no `push` o que veio do servidor: a conferência da §9 olha só o `exclude`.

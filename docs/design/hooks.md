# deployer — Hooks, arquivos por ambiente e variáveis no config

Data: 2026-12-18 · Status: implementado · Complementa [overview.md](overview.md)

## 1. Intenção

Em alvos SSH o deploy não termina no envio: falta reiniciar o serviço, instalar dependências, fazer backup do banco, esperar a saúde voltar. Hoje isso é feito à mão depois de cada `push`. E o `.env` de produção fica de fora do envio (por estar em `exclude`), então chega ao servidor por outro caminho.

Três peças:

1. **`hooks`**: listas de comandos antes e depois do envio, na máquina local e no servidor.
2. **`files`**: arquivos por ambiente (o `.env` de produção, um `config.prod.json`) enviados de um caminho local qualquer para um caminho no destino.
3. **`${VAR}`**: expansão de variáveis de ambiente nos campos de texto do `deployer.json`, para versionar o arquivo sem o IP do servidor nem caminhos de segredo.

Isso desfaz dois não-objetivos da v1 (overview.md §2): "executar comandos no remoto" e, em parte, "build do projeto" (o build continua fora do deployer, mas pode ser disparado por um hook local).

## 2. Objetivos, não-objetivos, anti-objetivos

**Objetivos**
- Um `push` faz o deploy inteiro de um app SSH: build local, backup, envio, `npm ci`, restart, checagem de saúde.
- O `plan` mostra tudo o que o `push` vai fazer, comandos incluídos, sem executar nada.
- O `.env` de cada ambiente sai de um arquivo local fora do repositório e chega ao destino com permissão restrita.

**Não-objetivos**
- Hooks remotos em FTP e pasta local (não há como executar comandos lá).
- Timeout, retry, paralelismo ou condições (`if`) nos hooks. Quem precisa disso escreve um script e chama o script.
- Rollback automático quando um hook `after` falha.
- Gerenciar segredos (cofre, cifragem). O `files` envia um arquivo que já existe na máquina local.

**Anti-objetivos (falha mesmo que funcione)**
- Conteúdo de um arquivo de `files` aparecer na saída, no `--json`, no log ou numa mensagem de erro.
- Um comando remoto rodar sem que o usuário tenha visto a lista (no `plan`, na pergunta do `push`, ou dado `--yes` de propósito).
- O deployer apagar ou sobrescrever o `.env` do destino por causa de `exclude`, `--mirror` ou de uma entrada removida de `files`.
- `${VAR}` não definida virar texto vazio em silêncio (um `path` vazio mira a home do usuário).

## 3. Abordagens consideradas

**Formato dos hooks** (escolhido: A)

| | Formato | A favor | Contra |
|---|---|---|---|
| **A** | `hooks.local.{before,after}` e `hooks.remote.{before,after}` | onde cada comando roda é explícito; ordem fixa e legível; validação simples (`remote` só em `sftp`) | não intercala local e remoto na mesma fase |
| B | uma lista por fase, cada item string ou `{"run", "on"}` | compacto, intercala livremente | o padrão de uma string fica implícito; comando como `root` em produção com lugar ambíguo |
| C | só remoto; build fora do deployer | menor | não cobre o build local pedido |

**Arquivo de env** (escolhido: mapa genérico)

| | Formato | A favor | Contra |
|---|---|---|---|
| **Mapa** | `"files": {"<destino>": "<arquivo local>"}` | cobre `.env` e qualquer arquivo por ambiente, em qualquer pasta e nome de destino | um conceito a mais que um campo dedicado |
| Campo | `"env_file": "<arquivo local>"`, sempre para `.env` na raiz | lê-se num relance | não cobre outros arquivos nem outro destino |

**Variáveis** (escolhido: expandir em campos de texto). A alternativa era manter o config literal.

## 4. Configuração

```json
{
  "source": "dist-deploy",
  "targets": {
    "prod": {
      "type": "sftp", "host": "${DEPLOY_SSH_HOST}", "user": "deploy", "path": "/opt/my-app",
      "exclude": ["data/", "node_modules/", ".env"],
      "files": { ".env": "${SECRETS_DIR}/my-app.prod.env" },
      "hooks": {
        "local":  { "before": ["npm run build"] },
        "remote": {
          "before": ["[ ! -f scripts/copiar-banco.sh ] || sh scripts/copiar-banco.sh"],
          "after":  ["npm ci --omit=dev", "sudo -n systemctl restart my-app", "sh scripts/esperar-saude.sh"]
        }
      }
    }
  }
}
```

### 4.1 `hooks` (no alvo)

- `hooks.local.before`, `hooks.local.after`, `hooks.remote.before`, `hooks.remote.after`: listas de strings, cada uma um comando. Todas opcionais. String vazia é erro de schema.
- `hooks` existe só dentro de um alvo, não na raiz: comandos dependem do ambiente.
- `hooks` também existe em cada origem de `pull` ([pull.md](pull.md) §6); ali `local.before` roda depois da pergunta.
- `hooks.remote` num alvo que não é `sftp` é erro de configuração (exit 2), detectado pelo schema.

### 4.2 `files` (no alvo)

- Objeto `destino → origem local`.
- **Destino**: caminho relativo ao `path` do alvo, com `/`. Não pode ser absoluto, conter `..` nem terminar em `/`. É sempre um arquivo.
- **Origem**: caminho de um arquivo local. Relativo à pasta do `deployer.json`. Pode ficar fora de `source` e fora do repositório. Precisa existir e ser um arquivo regular no `plan` e no `push`; ausente é erro de configuração (exit 2).
- Um destino de `files` que também existe em `source` e não está excluído é erro de configuração: duas origens para o mesmo arquivo.

### 4.3 `${VAR}`

- Forma: `${NOME}`, com `NOME` em `[A-Za-z_][A-Za-z0-9_]*`. `$$` vira `$` literal. `$NOME` sem chaves **não** é expandido. Isso preserva variáveis de shell nos comandos (`echo $HOME` vai para o shell como está).
- Campos: `source` e, no alvo, `host`, `user`, `path`, `key_file`, `key`, `state_dir`, os campos de senha e de frase, `exclude`, os **valores** (origens locais) de `files` e os comandos de `hooks`. `port` também expande quando é um texto com `${VAR}`, e o resultado tem de ser um número de 1 a 65535. Ficam literais: `keep`, `concurrency` e `tls`, que o schema valida como número ou enum antes da expansão, e as **chaves** (destinos) de `files`, para que o schema confira o formato delas.
- Momento: depois da validação pelo schema e antes de qualquer outra checagem do config. As checagens (sobreposição `local`/`source`, caminhos de `files`) valem sobre o valor expandido.
- Variável não definida é erro de configuração (exit 2) com o nome da variável. Definida e vazia é aceita, exceto em `host`, `user`, `path`, `key_file`, `key`, `state_dir`, os campos de senha e de frase e valores de `files`, que o schema exige não vazios: ficarem vazios depois da expansão é erro de configuração que nomeia o campo.
- `plan` e `push` expandem só o alvo escolhido e `source`: uma variável que só outro alvo usa não precisa existir. `source` é expandido ao carregar o arquivo, então todo comando (inclusive `validate`) exige as variáveis dele. `validate` confere a sintaxe de todos os `${...}` dos alvos, mas não exige que as variáveis deles existam (o `validate` roda em CI, onde elas costumam faltar). Com `--target <alvo>`, o `validate` expande esse alvo e exige as variáveis que o `push` usa; as que só os `hooks` de uma origem de `pull` usam são cobradas pelo `pull`.
- Os `hooks` das origens de `pull` também expandem `${VAR}`; os outros campos de `pull` não.
- Um `${VAR}` dentro de um comando de hook é trocado pelo valor **local** da variável antes de o comando ir ao servidor. Para usar uma variável do servidor, escreva `$NOME` ou `$${NOME}`.
- **Comandos aparecem crus.** O `plan`, a pergunta do `push`, o `--json` e as linhas `> [remoto] ...` mostram o comando como está escrito no arquivo, com `${VAR}` sem expandir. Os valores expandidos dentro de hooks entram na lista do filtro de segredos, então também não aparecem na saída dos comandos. O filtro só esconde da saída: o valor entra cru na linha de comando, então o guia manda ler senha de um arquivo no servidor.

### 4.4 `env_file` (na raiz)

Definir as variáveis em cada terminal atrapalhava quem faz deploy à mão. O campo é opcional e escrito no config: sem ele nada muda, e um `.env` nunca é lido por conta própria, porque é do aplicativo e pode ter outros valores.

- **O ambiente do processo vence o arquivo, e arquivo ausente não é erro.** No CI o mesmo config usa as variáveis de lá.
- **O conteúdo entra no hash da confiança.** Um `git pull` que troque o arquivo pode trocar o servidor ou um comando de hook; a edição do config já pede confiança, e a dele também. O resumo mostra o nome do arquivo, nunca os valores.
- **Só vale para o que o config cita** (`${VAR}`, `password_env`, `passphrase_env`). Não troca `DEPLOYER_SSH_KEY` nem o agente SSH, e não entra no ambiente dos hooks, que veriam a senha.
- **É lido antes da confiança**, porque o `Load` precisa dos valores: por isso é recusado em outra máquina, se não for arquivo comum ou se passar de 1 MiB, e o erro cita a linha, nunca o texto.
- **Os modelos trazem `.env`** (decisão do mantenedor, 2026-12-26): é onde quem usa já guarda isso. O custo é pedir confiança de novo a cada mudança dele; quem se incomoda usa um arquivo só do deploy.
- **Nunca é enviado**, nem com um `!` no `exclude`, com outras maiúsculas ou por um link.

## 5. Funcionamento

### 5.1 Sequência do `push`

| # | Passo |
|---|---|
| 1 | Carregar o config e expandir `${VAR}` |
| 2 | **`hooks.local.before`**, na pasta do `deployer.json` |
| 3 | Varrer `source` |
| 4 | Conectar, travar o lock, listar o destino |
| 5 | Montar o plano, incluindo `files` |
| 6 | Mostrar o plano e os hooks remotos e locais `after`; perguntar (ou `--yes`) |
| 7 | **`hooks.remote.before`**, com o lock |
| 8 | Aplicar o plano, incluindo `files` |
| 9 | Gravar o manifesto (só quando houve envio) |
| 10 | Se o passo 8 não teve falha: **`hooks.remote.after`**, com o lock |
| 11 | Se nada falhou até aqui: **`hooks.local.after`** |
| 11b | Gravar a linha do `deploys.log`, com `hooks` (quantos rodaram) e `hooks_ok`; `ok` exige também `hooks_ok` |
| 12 | Liberar o lock |

- `hooks.local.before` roda antes da varredura, para que o build produza o que vai ser enviado. Consequência: ele roda antes da pergunta do passo 6; responder "não" cancela o envio, mas o build já rodou. Antes da resposta, no destino só nascem a pasta de estado e o lock: nenhum arquivo do projeto muda e nenhum comando remoto roda.
- **Plano vazio com hooks remotos ou locais `after`**: o `push` não termina em "Nada a fazer." Ele mostra os hooks e faz a mesma pergunta (ou segue com `--yes`) e roda os passos 7, 10 e 11. Assim, "só reiniciar o serviço" é um `push` sem mudanças.
- Um push sem envio que só roda hooks **não grava manifesto novo** (não consome uma das `keep` versões), mas **grava a linha do log**.
- Plano vazio e só `hooks.local.before`: comportamento atual ("Nada a fazer.", exit 0, sem pergunta), já que o hook já rodou.
- `--no-hooks` pula todos os hooks (passos 2, 7, 10 e 11). `files` continua valendo.
- `--dry-run` é o `plan`: não executa nada.

### 5.2 `plan`

- Mostra os hooks na ordem em que rodariam, separados por local e remoto, e não executa nenhum. Isso inclui `hooks.local.before`: o `plan` varre `source` como ele está, sem rodar o build. A saída avisa quando há `hooks.local.before` ("o plano não reflete o build").
- Mostra cada entrada de `files` com o destino e o estado (`+` será enviado, `=` igual; no `--json`, `upload` e `same`), nunca o conteúdo.

### 5.3 Execução dos comandos

- **Remoto**: uma sessão SSH nova por comando, na mesma conexão da transferência. O comando enviado é `cd <path> || exit 1; <comando>` (o `exit` impede que um `;`, `||` ou quebra de linha no comando rode na home do usuário quando o `path` ainda não existe), com `path` entre aspas simples para o shell (aspas simples internas escapadas). Roda no shell de login do usuário. Sem pseudo-terminal. Antes do primeiro hook remoto, o `push` cria o `path` se ele ainda não existe (o envio o criaria de qualquer jeito); sem isso, o `remote.before` falhava em todo primeiro deploy. `plan` e `--dry-run` não criam nada.
- **Local**: Linux usa `sh -c <comando>`; Windows usa `cmd /S /C "<comando>"`. A pasta de trabalho é a do `deployer.json`. O ambiente é o do processo do deployer.
- **Ordem**: um comando por vez, na ordem da lista. O código de saída diferente de 0 para a lista: os comandos seguintes da fase não rodam.
- **Saída do comando**: no modo texto, stdout e stderr do comando vão para o stderr do deployer, em tempo real, precedidos de uma linha `> [remoto] <comando>` ou `> [local] <comando>`. Com `--json`, a saída é capturada e vai para `result.hooks` (§5.5), com o fim de cada saída limitado a 64 KiB.
- **Ctrl-C**: cancela o comando em andamento (no remoto, fecha a sessão; o processo remoto pode continuar até o servidor perceber), não roda os seguintes e segue a regra atual de gravar o manifesto parcial.
- **Segredos**: a saída passa pelo mesmo filtro de segredos das mensagens de erro (senha e passphrase viram `***`).

### 5.4 Falhas e código de saída

| Falha em | O que acontece | Exit |
|---|---|---|
| `hooks.local.before` | nada se conecta, nada é enviado | 1 |
| `hooks.remote.before` | nada é enviado; o lock é liberado | 1 |
| Envio com itens falhos | manifesto parcial gravado (como hoje); hooks `after` não rodam | 1 |
| `hooks.remote.after` | arquivos já estão no destino, manifesto gravado; `after` seguintes e `hooks.local.after` não rodam | 1 |
| `hooks.local.after` | idem; os seguintes não rodam | 1 |

A mensagem diz a fase, o comando e o código de saída. Hook não é motivo de exit 2 nem 3.

### 5.5 `files`

- Entram no plano como envios comuns, com o destino `files` como caminho. O conteúdo é comparado por hash, como os demais arquivos: só sobe quando mudou ou quando o destino não bate com o manifesto.
- **Exclusão implícita**: cada destino de `files` é tratado como excluído para a listagem, a deleção e o `--mirror`. Ele nunca é apagado pelo deployer, nem quando a entrada sai de `files`.
- **Permissão**: a base é `600` quando o alvo suporta chmod. `defaults` e `preset` não se aplicam a destinos de `files`; só as `rules` que casam com o destino, avaliadas sobre a base `600` (uma regra `g+r` dá `640`, uma octal `644` dá `644`). Sem suporte a chmod, o aviso atual de chmod não suportado se aplica; em FTP, um segundo aviso cita cada destino de `files` que ficou sem o modo.
- **Presença no destino**: como o destino sai da listagem, o deployer consulta cada destino de `files` com um `Stat` para saber se existe e se bate com o manifesto. Se uma pasta acima dele é link no destino, `plan` e `push` param com erro: o arquivo iria parar fora do `path`. Se `source` também tem essa pasta, vale a regra comum: um aviso, e nada é enviado abaixo dela.
- **Destino que já existe e o deployer nunca enviou** (um `.env` posto à mão): é sobrescrito com aviso, como os arquivos de `source` em `untracked_overwritten` hoje. O `plan` avisa, a pergunta do `push` mostra, e com `--yes` segue direto. *(Alternativas descartadas: recusar sem flag; renomear para backup e sobrescrever.)*
- **Nunca na saída**: o caminho de destino aparece no plano e no resultado; o caminho local de origem e o conteúdo, não. Erros de leitura da origem dizem "arquivo de files para `<destino>`" sem o caminho local, que pode revelar onde ficam os segredos.
- A origem local aparece em um só lugar: o resumo de confiança que `plan` e `push` mostram antes de pedir a confiança no config ([trust.md](trust.md)). Fora dele, nunca.
- O manifesto marca essas entradas como `files` para que a varredura de `source` não as trate como removidas da origem.

### 5.6 `--json` (format continua 1; campos novos são adições)

```json
"plan": {
  "...": "campos atuais",
  "files": [{"path": ".env", "action": "upload"}],
  "hooks": {"local": {"before": ["npm run build"], "after": []},
            "remote": {"before": ["..."], "after": ["..."]}}
},
"result": {
  "...": "campos atuais",
  "hooks": [{"where": "remote", "phase": "after", "command": "sudo -n systemctl restart my-app",
             "exit_code": 0, "output": "..."}]
}
```

`result.hooks` lista só os comandos que rodaram, na ordem. Um comando interrompido por Ctrl-C tem `exit_code: null`.

## 6. Segurança

- Hooks executam comandos arbitrários do `deployer.json`, com o usuário do SSH (muitas vezes `root`). É o mesmo modelo de confiança dos `scripts` do npm: quem roda `push` confia no arquivo. O `plan` e a pergunta do `push` listam cada comando antes de qualquer execução remota.
- A skill para agentes (overview.md §7.9) ganha a regra: rodar `plan`, ler os hooks e só depois `push --yes`; nunca adicionar hooks sem o usuário pedir.
- `files`: permissão `600`, nada do conteúdo ou da origem na saída (§5.5), exclusão implícita contra `--mirror`.
- `${VAR}`: não definida é erro, nunca vazio silencioso.

## 7. Testes

- Config: schema (`hooks.remote` em `ftp`/`local` recusado; destino de `files` absoluto, com `..` ou com `/` no fim recusado); expansão (`${X}`, `$$`, `$X` intacto, não definida = exit 2, só o alvo escolhido); conflito `files` × `source`.
- Hooks locais: ordem, parada no primeiro erro, pasta de trabalho, `--no-hooks`, plano vazio com e sem hooks `after`.
- Hooks remotos: contra o servidor SSH de teste que já existe em `internal/transport/sftp/testserver_test.go`; `cd` com caminho que tem espaço e aspas simples; código de saída; saída capturada em `--json`.
- `files`: sobe só quando muda, `600`, regra de `permissions` vence, nunca apagado com `--mirror`, conteúdo e origem ausentes da saída (teste com um conteúdo marcador procurado em stdout, stderr e JSON).
- Falhas: cada linha da tabela de §5.4 com o exit e os passos que não rodaram.

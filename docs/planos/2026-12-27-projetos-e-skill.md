# Vários projetos num `deployer.json` e instalador da skill

**Conferido em:** `8e22d02` Merge branch 'fix/trava-e-listagem'. **Estado:** proposta, espera o OK do mantenedor.

## Objetivo

1. Publicar vários projetos, inclusive de repositórios separados, com um arquivo e um comando.
2. Trocar comandos comuns (pastas, dono, links) por chaves próprias. Os hooks continuam livres para o resto.
3. Instalar a skill em qualquer agente, por projeto ou para o usuário, escolhendo numa lista.

Fora do plano: converter configs antigos por comando, projetos em paralelo, continuar depois de uma falha, incluir o `deployer.json` de outro repositório, desinstalar a skill.

## 1. O `deployer.json`

```json
{
  "$schema": "https://raw.githubusercontent.com/BrendownFerreira/deployer/main/schema/deployer.schema.json",
  "env_file": ".env.servidores",
  "exclude": ["/.github/", "/.vscode/", "/.claude/", "/.agents/", ".env", ".env.*"],
  "projects": {
    "api": {
      "path": "../minha-api",
      "to": "api",
      "targets": ["vps"],
      "exclude": ["/node_modules/", "/tests/", "/uploads/*"],
      "send_as": { ".env.production": ".env" },
      "folders": { "uploads": "2775", "logs": "2775" },
      "permissions": {
        "rules": { "bin/start.sh": "+x" },
        "owner": { "uploads/": ":www-data" }
      },
      "hooks": {
        "remote": { "after": ["npm ci --omit=dev", "sudo -n systemctl restart api"] }
      }
    },
    "site": {
      "path": ".",
      "targets": ["hospedagem"],
      "env_file": ".env",
      "exclude": ["/node_modules/", "/vendor/", "/public/hot", "/storage/logs/*"],
      "send_as": { ".env.production": ".env" },
      "folders": { "storage/app/public": "0775", "storage/framework/sessions": "0775" },
      "permissions": { "preset": "laravel" },
      "symlinks": {
        "public/storage": "../storage/app/public",
        "public_html": { "to": "public", "if_exists": "backup" }
      },
      "hooks": {
        "local": { "before": ["npm run build"] },
        "remote": {
          "after": [
            "/opt/alt/php85/usr/bin/php \"$(command -v composer)\" install --no-dev --optimize-autoloader --no-interaction --prefer-dist",
            "/opt/alt/php85/usr/bin/php artisan migrate --force",
            "/opt/alt/php85/usr/bin/php artisan optimize"
          ]
        }
      },
      "pull": { "logs": { "path": "storage/logs", "to": "storage/logs/prod" } }
    },
    "site-teste": {
      "extends": "site",
      "env_file": ".env.teste",
      "send_as": { ".env.teste": ".env" }
    },
    "docs": {
      "path": "../minha-doc",
      "source": "dist",
      "targets": ["ftp-docs"],
      "hooks": { "local": { "before": ["npm run build"] } }
    }
  },
  "targets": {
    "vps": {
      "type": "sftp",
      "host": "${VPS_HOST}",
      "user": "deploy",
      "path": "/var/www",
      "key_file": "~/.ssh/id_ed25519",
      "passphrase_file": "~/.secrets/vps.txt"
    },
    "hospedagem": {
      "type": "sftp",
      "host": "${DEPLOY_HOST}",
      "port": "${DEPLOY_PORT}",
      "user": "${DEPLOY_USER}",
      "path": "${DEPLOY_PATH}",
      "key_file": "${DEPLOY_KEY}",
      "concurrency": 8
    },
    "ftp-docs": {
      "type": "ftp",
      "host": "ftp.example.com",
      "user": "docs",
      "password": "uma-senha-fixa",
      "path": "/docs"
    }
  }
}
```

### Raiz

| Chave | Regra |
|---|---|
| `projects` | Objeto com ao menos um projeto. Com ela, `source` na raiz é erro |
| `targets` | Obrigatória. Com `projects`, um alvo só tem conexão: `exclude`, `permissions`, `files`, `hooks` e `pull` dentro dele são erro, e a mensagem manda pôr no projeto |
| `env_file` | Opcional. Variáveis comuns a todos |
| `exclude`, `permissions` | Opcionais. Valem para todos os projetos, antes das regras de cada um, como hoje valem para todos os alvos |

### Projeto

| Chave | Padrão | Regra |
|---|---|---|
| `path` | `.` | Pasta do projeto, a partir da pasta do `deployer.json`. Sem `${VAR}`, porque é dela que sai o `env_file` |
| `source` | `.` | O que enviar, a partir de `path`. Existe porque o build roda em `path` e o envio pode sair de `dist` |
| `to` | vazio | Subpasta do `path` do alvo. Relativa, sem `..` |
| `targets` | obrigatória, ou herdada | Lista de alvos, na ordem de envio |
| `env_file` | nenhum | Variáveis deste projeto |
| `extends` | nenhum | Nome de outro projeto. Chave escrita substitui a herdada inteira; só o `exclude` soma. Ciclo ou nome inexistente é erro |
| `exclude` | `[]` | Como hoje |
| `send_as` | nenhum | Seção abaixo |
| `folders` | nenhum | Seção abaixo |
| `permissions` | nenhum | Como hoje, mais `owner` |
| `symlinks` | nenhum | Seção abaixo |
| `hooks`, `pull` | nenhum | Como hoje |

Caminhos: `env_file`, origem do `send_as`, `to` do `pull` e pasta dos hooks locais partem de `path`. `exclude` e `permissions` partem de `source`. O lado do servidor parte do destino final (`path` do alvo mais `to`).

Variáveis: vence o ambiente do processo, depois o `env_file` do projeto, depois o da raiz. Um alvo é resolvido de novo para cada projeto, então dois projetos podem usar o mesmo alvo com servidores diferentes.

### `send_as`

- `"origem": "destino"`, ou `"origem": { "to": "destino", "if_exists": "keep" }`. O padrão é `replace`, que envia quando o conteúdo muda; `keep` só envia se o destino não existir.
- **Vence o `exclude`, na origem e no destino.** O `exclude` vale para o envio automático; o `send_as` é uma ordem explícita. A doc, o exemplo e a skill dizem isso com a mesma frase: "`send_as` always sends the file, even if it is in `exclude`".
- A origem não é enviada também com o próprio nome. Pode ficar fora do projeto (`../segredos/site.env`).
- O destino nunca é apagado, nem com `--mirror`, nem depois de sair do config. Modo inicial `600`, mudado só por `permissions.rules`: é a regra atual do `files`.
- Duas origens para o mesmo destino, origem ausente ou destino com `..` são erro (saída 2). O plano mostra `.env.production → .env`.

### `folders`

- `"pasta": "2775"`, ou `{ "mode": "2775", "if_exists": "keep" }`. Aceita qualquer modo que `permissions` aceita, sem opinar sobre o valor.
- Cria antes do envio, mesmo que a pasta não exista na origem ou esteja no `exclude`. Se já existe, acerta o modo; com `keep`, não toca. Nunca mexe no conteúdo.
- Ao sair do config, a pasta não é apagada.

### `permissions.owner`

- `"padrão": "usuario:grupo"`, `"usuario"` ou `":grupo"`, com nomes ou números. Mesma sintaxe de padrão e mesma ordem de `rules`.
- Vale para o que o `deployer` envia e para `folders`. Não entra no que está no `exclude`.
- Os nomes viram números com `id` e `getent` no servidor, antes de enviar; nome desconhecido é erro sem enviar nada. O dono atual vem da listagem, então só o que está diferente entra no plano.
- Aplicado **antes** do modo: trocar o dono apaga os bits especiais (`2775`) de arquivos.
- Trocar o usuário costuma exigir root; trocar o grupo exige que o login esteja nele. Recusa do servidor é falha do item, com o caminho e o motivo.

### `symlinks`

- `"link": "alvo"`, com o alvo relativo à pasta do link, como no `ln -s`; ou `{ "to": "public", "if_exists": "backup" }`.
- Link que já aponta para o lugar certo não muda. Link que aponta para outro lugar é trocado.
- Se existe um arquivo ou pasta de verdade no lugar: sem `if_exists`, erro antes de enviar; `keep` deixa; `backup` renomeia para `<nome>.old` (ou `.old-2`, `.old-3`); `replace` apaga, e o plano mostra a pasta e quantos itens serão apagados.
- O caminho do link fica fora do envio, da listagem e do `--mirror`.

### Alvo: senha e chave

| Login | Texto ou `${VAR}` | Arquivo | Nome da variável (já existe) |
|---|---|---|---|
| Senha | `password` | `password_file` | `password_env` |
| Frase da chave | `passphrase` | `passphrase_file` | `passphrase_env` |
| Chave SSH | | `key_file` | |

- Todas opcionais e sem aviso sobre a escolha. Mais de uma da mesma linha é erro: não há adivinhação.
- `key_file` relativo parte da pasta do `deployer.json`. `key` continua valendo como nome antigo, com o caminho relativo partindo da pasta do comando, como hoje; as docs passam a mostrar `key_file`.
- Os arquivos de senha, frase e `key_file` nunca são enviados, mesmo dentro do projeto, como já é com o `env_file`.
- O arquivo de senha é lido só na hora de conectar, depois da confiança. Aceita `~`, parte da pasta do `deployer.json`, até 64 KiB, e perde só a quebra de linha do fim. Ausente é erro com o nome do campo.
- O valor nunca sai em mensagem, plano, `--json`, resumo da confiança ou log.
- `type`, `concurrency`, `keep` e `tls` seguem literais.

### O que cada tipo aceita

| | SFTP | FTP | Local |
|---|---|---|---|
| `exclude`, `send_as`, `folders` | sim | sim | sim |
| Modos | sim | se o servidor aceitar | Linux |
| `owner` | sim | erro | Linux; no Windows, erro |
| `symlinks` | sim | erro | sim; no Windows, se o usuário puder criar links |
| `hooks.remote` | sim | erro | erro |

Os erros aparecem no `validate`, antes de conectar.

### Formato atual

Sem `projects`, tudo funciona como hoje: mesmas chaves, comandos, saída JSON e mesmo hash de confiança. As chaves novas do alvo (`password`, `password_file`, `passphrase`, `passphrase_file`, `key_file`) valem nos dois formatos. O histórico no servidor é achado por tipo, host, porta, `path` e usuário, então um projeto que passa para o formato novo com o mesmo destino não é reenviado.

## 2. Comandos

| Comando, no formato novo | Efeito |
|---|---|
| `push`, `plan` | Todos os projetos, na ordem do arquivo |
| `push site api` | Só esses, na ordem do arquivo |
| `push --target vps` | Só os que usam esse alvo, e só nele |
| `pull site [origem...]` | Como hoje. Projeto com mais de um alvo exige `--target` |
| `explain <arquivo> --project site` | Regras desse projeto. Obrigatório se houver mais de um |
| `validate`, `trust` | O arquivo inteiro |

### Ordem de um push

1. Confere tudo: config, confiança, origens do `send_as`, destinos repetidos.
2. `hooks.local.before` de cada projeto. Uma vez por projeto, mesmo com vários alvos.
3. Conecta, pega as travas e monta o plano de todos.
4. Mostra os planos e faz **uma** pergunta.
5. Para cada projeto e alvo: `remote.before`, `folders`, envio com dono e modo, `symlinks`, histórico, `remote.after`.
6. `hooks.local.after` do projeto, depois do último alvo dele.

- Falha até o passo 4: nada é enviado. Falha no passo 5 ou 6: para ali, sai com 1 e lista o que foi concluído, o que falhou e o que não começou. O que já subiu fica; repetir o push continua de onde parou.
- Projetos com a mesma conexão (tipo, host, porta, usuário e login) usam uma só, para não esbarrar no limite da hospedagem.
- Dois destinos iguais no mesmo servidor são erro. Um dentro do outro também, a menos que o de fora exclua a pasta do de dentro.

### `--json`

Com `projects`, o objeto ganha `projects`, uma lista de `{ project, target, status, plan, result, warnings, error }`; `status` é `planned`, `done`, `failed` ou `not_started`. `plan` e `result` da raiz ficam `null`. Dentro de `plan` entram `folders`, `owner` e `symlinks`; o `send_as` usa a lista `files`, que já existe. No formato atual nada muda, e `format` continua 1.

## 3. Instalador da skill

A skill já vem dentro do programa, então nada é baixado: a versão instalada é sempre a do `deployer` que a instalou, também sem internet.

### Onde cada agente procura

Conferido na documentação oficial em 2026-12-27.

| Agente | Detectado no usuário por | Pasta do usuário | Pasta do projeto | Referência no projeto |
|---|---|---|---|---|
| Claude Code | `~/.claude` | `~/.claude/skills` | `.claude/skills` | `CLAUDE.md` |
| Codex | `~/.codex` | `~/.agents/skills` | `.agents/skills` | `AGENTS.md` |
| Gemini CLI | `~/.gemini` | `~/.agents/skills` | `.agents/skills` | `GEMINI.md` |
| Cursor | `~/.cursor` | `~/.agents/skills` | `.agents/skills` | `AGENTS.md` |
| GitHub Copilot | `~/.copilot` | `~/.agents/skills` | `.agents/skills` | `AGENTS.md`, `.github/copilot-instructions.md` |
| OpenCode | `~/.config/opencode` | `~/.agents/skills` | `.agents/skills` | `AGENTS.md` |
| Devin (antigo Windsurf) | `~/.config/devin`, `~/.codeium/windsurf` | `~/.agents/skills` | `.agents/skills` | `AGENTS.md` |
| Antigravity | `~/.gemini/config`, `~/.gemini/antigravity` | `~/.agents/skills` | `.agents/skills` | `AGENTS.md` |

`~` é `%USERPROFILE%` no Windows e a home no Linux; as pastas são as mesmas nos dois. Quase todos leem `.agents/skills`, então uma cópia ali serve a vários. O Claude Code tem a pasta própria. Quem lê as duas pastas, como o OpenCode, pode ver duas cópias; são iguais, e `skill update` mantém as duas na mesma versão.

Fontes: [Claude Code](https://code.claude.com/docs/en/skills), [Codex](https://developers.openai.com/codex/skills.md), [Gemini CLI](https://geminicli.com/docs/cli/skills/), [Cursor](https://cursor.com/docs/skills), [Copilot](https://docs.github.com/en/copilot/concepts/agents/about-agent-skills), [OpenCode](https://opencode.ai/docs/skills/), [Devin](https://docs.windsurf.com/windsurf/cascade/skills), [Antigravity](https://antigravity.google/docs/skills).

### A conversa

```text
$ deployer skill install
Instalar a skill para:
  1) todos os seus projetos (usuário)
  2) só este projeto (D:\Projetos\meu-site)
Escolha [1]: 2

Agentes:
  1) [x] Claude Code      .claude/skills    referência em CLAUDE.md
  2) [x] Codex            .agents/skills    referência em AGENTS.md
  3) [ ] Gemini CLI       .agents/skills
  ...
Números separados por vírgula, "todos", ou Enter para os marcados: 

Vai gravar:
  .claude/skills/deployer/SKILL.md
  .agents/skills/deployer/SKILL.md
Vai acrescentar a referência em:
  CLAUDE.md
  AGENTS.md
Confirmar? [S/n]
```

- **Usuário:** vêm marcados os agentes cuja pasta existe. Os outros aparecem desmarcados.
- **Projeto:** vêm marcados os que deixaram sinal na pasta atual: a pasta do agente (`.claude`, `.codex`, `.gemini`, `.cursor`...), `CLAUDE.md`, `AGENTS.md`, `GEMINI.md` ou `.github/copilot-instructions.md`. Um `.agents` ou `AGENTS.md` sozinho marca o Codex, que usa a pasta comum.
- Lista numerada, e não menu com setas: funciona em qualquer terminal e não pede biblioteca nova.

### A referência no projeto

```markdown
<!-- deployer:skill -->
Antes de rodar `deployer` ou editar `deployer.json`, leia a skill `deployer` em `.agents/skills/deployer/SKILL.md`.
<!-- /deployer:skill -->
```

- Só em arquivo que já existe; o instalador não cria `CLAUDE.md` nem `AGENTS.md`. Sem a referência, os agentes ainda acham a skill pela pasta.
- Entra no fim do arquivo. Se o bloco já existe, é trocado no lugar: instalar de novo não duplica. O resto do arquivo, o fim de linha (CRLF ou LF) e o BOM ficam iguais. Marcador aberto sem fechar: não mexe e avisa.
- Dois nomes para o mesmo arquivo (um link) recebem um bloco só. Link que sai do projeto é recusado.
- Só no nível de projeto. Arquivos de instrução do usuário não são tocados.

### Sem terminal e atualização

| Comando | Efeito |
|---|---|
| `skill install --global` ou `--project` | Pula a primeira pergunta |
| `skill install --agent claude,codex` | Pula a segunda |
| `skill install -y` | Aceita os marcados e não pergunta |
| `skill install --no-reference` | Não mexe em `CLAUDE.md`, `AGENTS.md`... |
| `skill install --dir <pasta>` | Como hoje |
| `skill update` | Regrava a skill em toda pasta conhecida, do usuário e do projeto atual, onde ela já está. Não instala em lugar novo |

Sem terminal e sem opções, continua como hoje: instala em `~/.claude/skills`. `--project` sozinho e sem terminal continua gravando em `.claude/skills`. Nenhum script existente muda. O aviso de skill antiga passa a olhar todas as pastas da tabela e a sugerir `deployer skill update`.

## 4. Código

A ideia central: transformar cada par projeto e alvo num **trabalho** com a forma que o resto do código já usa (um `Config` e um `Target` resolvidos). O formato atual vira um trabalho por alvo. Assim, listagem, plano, envio, trava e pull não precisam saber de projetos.

| Arquivo | Mudança |
|---|---|
| `schema/deployer.schema.json` | `projects`, `$defs/project`, `owner`, campos novos do alvo, regras por tipo e entre formatos |
| `internal/config/config.go` | `Projects`; leitura das chaves do alvo novas; formato atual intacto |
| `internal/config/project.go` (novo) | `extends`, ordem do arquivo e `Jobs() []Job`, com `Job{Config, Target, Data}`: cada envio é escrito no formato atual (`Data`) e passa pela mesma carga e pela mesma avaliação de confiança |
| `internal/config/envfile.go` | Duas camadas de `env_file` |
| `internal/config/secret.go` (novo) | `Password()` e `Passphrase()` do alvo: texto, arquivo ou variável |
| `internal/transport/sftp/auth.go`, `internal/transport/ftp/ftp.go` | Usam os dois métodos no lugar de `Getenv(...Env)` |
| `internal/transport/transport.go` | `UID`, `GID` em `Info`; interfaces opcionais `Linker` (`Symlink`, `Readlink`, `Rename`) e `Owner` (`Chown`), como já é o `Runner` |
| `internal/transport/sftp`, `internal/transport/local` | Implementam as duas. A biblioteca SFTP já tem `Symlink`, `ReadLink` e `Chown` |
| `internal/perm/perm.go` | Padrões de `owner` |
| `internal/plan`, `internal/apply` | Pastas, dono (antes do modo) e links |
| `internal/cli/run.go` | `exec`, hoje uma função só, vira preparar, planejar e aplicar; um arquivo novo, `multi.go`, percorre os trabalhos e divide a conexão |
| `internal/cli/{cli,cmds,help,output,pull}.go` | Argumentos, `--project`, planos por projeto, `--json` |
| `internal/trust/trust.go` | Resume projetos: pasta fora da do config, hooks, `send_as`, links, dono e arquivos de senha (só o caminho). O hash cobre o conteúdo de todos os `env_file` |
| `skill/agents.go` (novo) | A tabela de agentes, detecção e bloco de referência |
| `skill/skill.go`, `internal/cli/skill.go` | Perguntas, opções, `update` e o aviso em todas as pastas. `Env.SkillDir` vira `Env.Home` |

## 5. Etapas

Um ramo, `feat/projetos`. Cada etapa fecha com testes escritos antes, suíte no Windows, docs, skill e changelog do que mudou. As docs de `projects` começam na etapa 4: até lá só `validate` e `trust` aceitam o formato, e os outros comandos o recusam.

- [x] **1. Senha e chave.** Independe do resto. Testes: cada origem chega ao login SFTP e FTP; duas origens juntas dão saída 2; quebra de linha do fim; nenhum valor em saída, `--json`, erro de schema e resumo da confiança; `key` e `*_env` iguais a hoje.
- [x] **2. Ler o formato novo.** Schema, `extends`, variáveis, `Jobs`, `validate`, `trust`. Testes: o modelo deste plano é válido; todos os configs de teste atuais dão o mesmo resultado e o mesmo hash; ciclo, nome inexistente, `source` com `projects`, chave de projeto no alvo; o mesmo alvo com dois `env_file`; mudança em qualquer `env_file` pede confiança.
- [x] **3. Dividir o `exec`.** Só organização, sem mudar comportamento: a suíte atual passa sem editar testes.
- [x] **4. Vários projetos no `plan` e no `push`.** Testes: ordem do arquivo; seleção por nome e alvo; build que falha não envia nada; falha no segundo não começa o terceiro, e as travas saem; uma pergunta e uma conexão; destinos iguais e aninhados; `--mirror` de um não toca o outro; `--json`.
- [x] **5. `send_as` e `folders`.** Testes: arquivo excluído é enviado com o nome novo e só com ele; `keep`; pasta excluída criada com o modo; `--mirror` preserva os dois.
- [x] **6. `symlinks`.** Aparecem no resumo da confiança. Testes: repetir três vezes não muda nada; link errado é trocado; pasta real em cada `if_exists`; `backup` com `.old` ocupado; `--mirror` preserva; erro em FTP no `validate`.
- [x] **7. `owner`.** Aparece no resumo da confiança. Testes: só o que difere entra no plano; nome desconhecido para antes de enviar; `2775` continua depois da troca; recusa do servidor aparece por item.
- [x] **8. `pull` e `explain` por projeto.** Testes: destino na pasta do projeto; a regra "o que volta não pode ser enviado" confere todos os projetos.
- [x] **9. Instalador da skill.** Independe das etapas 2 a 8. Testes, com home e projeto temporários: detecção de cada agente; escolha por número, "todos" e Enter; duas instalações deixam um bloco; CRLF, BOM e resto do arquivo iguais; link; sem terminal não pergunta; `update` só onde já existe; aviso em cada pasta.
- [x] **10. `init`, exemplos e docs.** Tabela abaixo.
- [ ] **11. Fechamento.** Suíte no Windows e no Linux, corrida (`-race`) no push de vários projetos, e um teste num servidor SFTP real, **com autorização antes**. Quando a próxima beta sair, trocar a versão citada em `docs/install.md`: a v0.3.0-beta.2 não lê `projects`. Este arquivo sai; as decisões vão para `docs/design/projects.md`.

As etapas 1 e 9 são úteis sozinhas e podem sair numa beta antes do resto, se você quiser.

## 6. Documentação

| Arquivo | Mudança |
|---|---|
| `README.md` | Início rápido no formato novo; exemplo de dois projetos |
| `docs/projects.md` (novo) | Guia: um projeto, vários, `extends`, ordem, falhas, passar do formato atual para o novo |
| `docs/schema.md` | Referência do formato novo; o atual fica numa seção própria |
| `docs/hooks.md` | `files` sai do guia e dá lugar a `send_as`; Laravel com `symlinks` e `folders` |
| `docs/permissions.md` | `owner`, `folders` |
| `docs/targets.md` | Senha e chave; sai a proibição de escrever senha no arquivo |
| `docs/deploying.md`, `docs/pull.md`, `docs/automation.md`, `docs/json-output.md`, `docs/trust.md`, `docs/troubleshooting.md` | Comandos por projeto, ordem, `projects` no JSON, resumo da confiança, mensagens novas |
| `docs/coding-agents.md` | Instalador, tabela de agentes, referência, `skill update` |
| `docs/examples/*.json`, `internal/cli/example.json` | Formato novo; mais `multi-project.json` |
| `skill/SKILL.md` | Formato novo, escolha de projetos, `send_as` vence o `exclude`, campos de senha, `skill update`. O agente não escreve senha no arquivo por conta própria, mas não recusa nem corrige a de quem escreveu |
| `CLAUDE.md` | A regra "nunca pôr segredo no config" passa a valer para o que o programa escreve |
| `docs/README.md`, `CHANGELOG.md` | Índice e *Unreleased* |

## 7. Cuidados

- **Config antigo não pode mudar de comportamento.** A etapa 2 roda todos os configs de teste atuais pelos dois caminhos.
- **`replace` em `symlinks` apaga uma pasta.** Só com a palavra escrita, e com a contagem no plano.
- **Conexão parada** enquanto outro projeto sobe: a renovação da trava, a cada minuto, a mantém viva. A etapa 4 testa a renovação das travas de quem espera; SFTP e FTP também refazem a conexão que caiu.
- **Senha fixa curta** (como `abc`) é mascarada também dentro de texto comum. Fica assim, igual a `password_env`: um tamanho mínimo deixaria a senha aparecer.
- **Agentes mudam de pasta.** A tabela mora num arquivo só, com a data da conferência.

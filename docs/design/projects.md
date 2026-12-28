# deployer — Vários projetos, chaves do servidor e instalador da skill

Data: 2026-12-27 · Status: implementado · Complementa [overview.md](overview.md), [hooks.md](hooks.md), [trust.md](trust.md) e [pull.md](pull.md)

O uso está em [projects.md](../projects.md), [schema.md](../schema.md), [permissions.md](../permissions.md) e [coding-agents.md](../coding-agents.md). Aqui fica o porquê.

## 1. Intenção

Publicar vários projetos, inclusive de repositórios separados, com um arquivo e um comando; trocar os comandos comuns (pastas, dono, links) por chaves, deixando os hooks para o resto; e instalar a skill em qualquer agente.

**Fora, de propósito:** converter um config antigo por comando, enviar projetos em paralelo, continuar depois de uma falha, incluir o `deployer.json` de outro repositório e desinstalar a skill.

## 2. `projects` separa o que enviar de para onde

No formato simples o alvo junta a conexão com o que se envia, e dois projetos no mesmo servidor não têm onde morar. Com `projects`, o projeto diz o quê e o alvo só como chegar. As duas formas não se misturam (`source` na raiz ou `exclude` no alvo são erro): cada regra tem um lugar só.

- `source` é separado de `path` porque o build roda no projeto e o envio pode sair de `dist`.
- `path` e `to` não aceitam `${VAR}`: de `path` sai o `env_file`, que é quem dá valor às variáveis.
- Um `path` de alvo que expande para vazio continua vazio (e é erro), mesmo com `to`: virar `/sub` publicaria na raiz do servidor.

## 3. Um trabalho por projeto e alvo

`Jobs()` transforma cada par num `Config` e um `Target` na forma do formato simples; o simples vira um trabalho por alvo. Cada par é escrito como um documento desse formato (`Job.Data`) e passa pela mesma carga e pela mesma avaliação de confiança.

**O que isso evitou:** ensinar `projects` à listagem, ao plano, ao envio, à trava e ao `pull`, e manter duas versões de cada regra de validação e de confiança, que acabariam divergindo.

**Armadilha:** as chaves que o formato simples não tem (`folders`, `symlinks`, `send_as` com `keep`, `owner`) não se validam sozinhas por esse caminho: a regra é escrita em `project.go`, e o resumo da confiança tem de lê-las. O schema aceita `owner` no alvo por dividir a definição; quem recusa é o `Load`.

**Compatibilidade do formato simples:** mesmas chaves, comandos e JSON, e o mesmo hash de confiança, para ninguém ter de confiar de novo por atualizar. Com `projects`, o hash leva o arquivo e o `env_file` da raiz e de todos os envios, também os não pedidos, cada um na sua posição. O histórico é achado por tipo, host, porta, `path` e usuário, e não pelo nome: migrar sem mudar o destino não reenvia nada. `key` relativa continua partindo da pasta do comando; só `key_file` parte da pasta do config.

## 4. `env_file` em camadas e segredos

Vence o ambiente do processo (regra de [hooks.md](hooks.md) §4.4), depois o `env_file` do projeto, depois o da raiz. O alvo é resolvido de novo para cada projeto: o mesmo alvo pode apontar para servidores diferentes.

Um projeto pode ter na origem o segredo de outro (pastas aninhadas ou compartilhadas). Por isso `env_file`, chaves, arquivos de senha e origens de `send_as` de **todos** os projetos e alvos ficam fora de qualquer envio. Se falta a variável que diz qual é um desses arquivos, e ele pode estar na pasta publicada, o push é recusado: sem isso o segredo subiria com o próprio nome. Vale o alvo como cada projeto o resolve (o da raiz, só se nenhum o usa). No formato simples também, menos para `key` (só avisa) e `files` (como antes), que versões publicadas já aceitavam assim.

**Senha em texto** (`password`, `passphrase`) é permitida e não gera aviso: decisão do mantenedor, a escolha é de quem escreve o config. O programa, as docs e a skill não escrevem uma por conta própria.

- Texto, arquivo e variável têm campos separados, para nunca adivinhar se um valor é senha ou caminho. Duas formas do mesmo segredo são erro, em vez de uma ordem escondida.
- Uma senha curta como `abc` é mascarada até dentro de texto comum. Fica assim: um tamanho mínimo para mascarar deixaria senhas aparecerem.

## 5. Ordem de um push

Todos os envios passam por uma fase antes de qualquer um ir para a seguinte: conferir regras e origens de `send_as`, `local.before`, ler as origens, conectar com trava e plano, uma pergunta, aplicar. Nada vai ao servidor enquanto um projeto ainda pode falhar no build ou no plano.

- **Builds antes de qualquer leitura.** Efeito colateral: dois projetos com a mesma `source` e `local.before` diferentes receberiam ambos o último build, então são recusados juntos (com `--no-hooks`, não).
- **Travas:** todas tomadas no plano e soltas no fim, antes de fechar as conexões, por onde saem. A renovação mantém viva a conexão de quem espera a vez. Como o envio dos anteriores pode demorar, a trava é relida antes de cada um começar.
- **Conexão dividida**, porque há hospedagem que só aceita umas poucas. A identidade inclui senha e frase: o mesmo alvo pode ter outras em cada projeto.
- **Para na primeira falha:** os projetos seguintes podem depender do que falhou. O que subiu fica, e repetir o push continua. Uma troca de dono recusada também é falha e para aqui.

**Destinos repetidos ou aninhados** são recusados porque cada projeto apaga e sobrescreve no seu. A conferência olha o arquivo inteiro, também o que não foi pedido. O aninhado vale só se o de fora exclui a pasta do de dentro, e como `send_as`, `symlinks` e `folders` não obedecem ao `exclude`, são conferidos à parte.

Um envio não pedido sem `host`, `user`, `port` ou `path` (variável ausente) não tem destino a comparar. Com `--mirror`, ele vale como igual no que falta e o push é recusado (também se o histórico dele, no `state_dir`, pode estar ali); sem `--mirror` nada muda. **Limite:** o histórico é do destino, não do projeto; se esse envio já usou o mesmo destino, um push sem `--mirror` apaga o que ele enviou.

## 6. Chaves do servidor

### 6.1 `send_as` e `folders`

`send_as` **vence o `exclude`**, na origem e no destino: o `exclude` vale para o envio automático, e `send_as` é uma ordem explícita. Por dentro é o `files` de [hooks.md](hooks.md) §4.2 invertido, e herda dele o modo `600` e o nunca apagar.

`folders` cria a pasta mesmo excluída ou ausente na origem, e nunca a apaga.

**Armadilha:** "nunca apagar" depois de a chave sair do config só existe porque o histórico marca o item. Por isso um push sem nada a enviar ainda pode gravar manifesto, e o que `keep` deixou no destino entra nele sem hash (o deployer não o enviou). `keep` é conferido de novo na hora do envio: entre o plano e ele há uma pergunta e hooks.

### 6.2 `symlinks`

Trocar o que está no lugar é a operação mais destrutiva do programa:

- pasta ou arquivo de verdade sem `if_exists` é erro antes de enviar; apagar exige a palavra `replace`, com a contagem no plano;
- os links vêm depois de todo o envio (com falha, nenhum muda) e antes das exclusões: a pasta antiga só sai depois de o link apontar para a nova;
- `backup` e `replace` **renomeiam primeiro**. Se o link não é criado ou não abre, o que estava volta (também com Ctrl-C). `replace` só apaga depois, e só o que o plano listou: o que surgiu no meio segura a pasta;
- as cópias `.old` saem da listagem enquanto `if_exists` é `backup`, para `--mirror` não as levar;
- no Windows, um link criado antes de o alvo existir não abre a pasta que nasce depois: os links são ordenados pelo alvo, e um `same` que não abre é refeito.

Quem monta os links do plano é o CLI, consultando o destino: `plan.Build` continua puro.

### 6.3 `permissions.owner`

- **Nomes viram números** (`id`, `getent`) antes de enviar, também os de regras que hoje não casam com nada: um erro de digitação para tudo em vez de falhar no meio.
- **A troca do que já existe vem depois de todos os chmod**, dos filhos para os pais: nada é mexido pelo caminho em algo já entregue a outra conta.
- **Bits especiais:** trocar o dono apaga setuid e setgid de arquivo. O enviado recebe dono e modo no temporário aberto, antes do rename; o que já existe, pede esses bits e tem dono ou modo a mudar é reenviado, porque repô-los seria pelo caminho.
- Recusa é falha do item, mas não segura links nem exclusões. O histórico a marca para o próximo push tentar de novo.

**Sem seguir link.** Com login root e uma pasta que outra conta escreve, essa conta pode trocar um item por um link durante o push e levar o `chown` ou o `chmod` ao alvo.

- Local: pasta aberta componente por componente (`os.Root`), recusando link; o chmod usa `O_PATH` e `/proc`, porque `Root.Chmod` segue o link no item.
- SFTP, o que já existe: um comando entra na pasta, confere com `pwd -P` e roda `chown -h`. É uma linha só e sem exclamação, para um login csh ou tcsh repassá-la intacta.
- Servidor sem comandos (exec recusado, ou saída 0 ou 1 sem a marca do script) fica com o `setstat` pelo caminho. Outra saída é erro do item, e depois que o shell respondeu não há volta, ou o atacante provocaria a queda.

**Limite do SFTP:** o envio e o chmod ainda seguem uma pasta trocada, e o arquivo enviado leva o dono pedido. O protocolo não prende pasta, e conferir cada envio custaria um comando por arquivo.

## 7. `pull` e `explain`

- O `pull` traz um projeto por vez, mas confere o `exclude` de **todos** ([pull.md](pull.md) §9): a pasta de um pode estar dentro da `source` de outro, e o que veio do servidor voltaria no push dele.
- Um `to` que contém o `deployer.json` é recusado, nos dois formatos: o servidor poderia gravar o config, que roda comandos aqui. Com `projects`, o config pode estar em qualquer lugar em relação à pasta do projeto.
- `explain` não passa pela confiança, então não segue links nem toca em caminho de rede, e compara a origem de `send_as` só pelo texto. Sem `--target`, usa o primeiro alvo e não cobra as variáveis de conexão.

## 8. Instalador da skill

A tabela de agentes mora num arquivo só, `skill/agents.go`, porque os agentes mudam de pasta. Conferida em **2026-12-27** na documentação de cada um: [Claude Code](https://code.claude.com/docs/en/skills), [Codex](https://developers.openai.com/codex/skills.md), [Gemini CLI](https://geminicli.com/docs/cli/skills/), [Cursor](https://cursor.com/docs/skills), [Copilot](https://docs.github.com/en/copilot/concepts/agents/about-agent-skills), [OpenCode](https://opencode.ai/docs/skills/), [Devin](https://docs.windsurf.com/windsurf/cascade/skills), [Antigravity](https://antigravity.google/docs/skills). Ao atualizar, mude a data aqui e no código.

- Lista numerada, e não menu com setas: funciona em qualquer terminal e não pede biblioteca.
- O Antigravity não tem sinal próprio de projeto, e nunca vem marcado ali.
- Sem terminal e sem opções, tudo como antes, para nenhum script mudar.
- **A referência é gravada no próprio arquivo**, e não por temporário e rename como a skill: `CLAUDE.md` e `AGENTS.md` são do usuário, e assim dono, ACL, modo, hardlinks e o somente leitura continuam valendo. Só em arquivo que já existe.
- **Link que sai do projeto:** o `install` grava a skill através dele, avisando ou mostrando o destino antes da confirmação, porque a pessoa está pedindo. O `update` não: regrava em lote o que veio com o repositório. A referência é recusada nos dois casos, porque mexeria num arquivo de fora. Link para outra máquina é recusado sempre, sem tocar nele.
- O `update` não rebaixa uma skill mais nova: o mesmo projeto é usado por binários de versões diferentes.

## 9. Ainda não verificado em execução

- A suíte no Linux, onde mora o código de `owner` local. No Windows ela passou também com `-race`.
- Um servidor SFTP real: os testes usam um servidor embutido. Rodar contra um real pede autorização do mantenedor.
- O script do `chown` com GNU e busybox, e através de um login csh ou tcsh.

**Antes da próxima beta:** a v0.3.0-beta.2, citada em [install.md](../install.md#beta-versions), não lê `projects`; trocar a versão lá quando a nova sair.

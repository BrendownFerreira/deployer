---
name: deployer
description: Use quando o usuário pedir para publicar, enviar ou sincronizar uma pasta do projeto com um servidor (SFTP, FTP ou pasta local) usando a CLI deployer.
deployer-version: dev
---

# deployer

O `deployer` espelha uma pasta local em um destino (SFTP, FTP ou pasta local). Tudo é configurado em `deployer.json`; outro arquivo se indica com `-c/--config`. Todo comando, menos `skill`, aceita `--json`. `plan` e `push` escrevem em stdout um único objeto com `plan`, `result` (só no `push`), `warnings`, `update` e, em caso de erro, `error`. `validate` escreve o mesmo objeto sem `plan` nem `result`. `init` e `explain` só escrevem o objeto quando falham. `version --check` escreve `update`; `version` sozinho escreve texto.

## 1. Configuração

Procure `deployer.json` na raiz do projeto. Se não existir, rode `deployer init` e preencha o arquivo. Nunca escreva senha nem passphrase no arquivo: use `password_env` ou `passphrase_env` com o nome de uma variável de ambiente. Se o usuário passar a senha no chat, não a grave em lugar nenhum; peça para ele definir a variável.

## 2. Validar

Rode `deployer validate` antes de qualquer outra coisa. Em texto, ele lista os nomes dos alvos: use um deles como `<alvo>`. Se falhar (código 2), corrija o `deployer.json` e valide de novo. Se o erro mandar atualizar o deployer, o arquivo tem uma chave que esta versão não conhece: confira a grafia e, se estiver certa, siga a seção 6. Nunca apague a chave para o comando passar.

## 3. Planejar, mostrar, enviar

1. Rode sempre `deployer plan <alvo> --json` primeiro. O plano não altera nada.
2. Mostre ao usuário, antes de qualquer envio: `delete` (arquivos que serão apagados), `remove_dir` (pastas que serão removidas; com `--mirror` inclui pastas vazias que não são do deployer), `drift` (itens alterados no destino por fora do deployer: arquivos mudados ou ausentes, que serão reenviados, modos trocados à mão, que voltam por chmod, e pastas trocadas por symlink) e `untracked_overwritten` (arquivos do destino que o deployer não conhecia e serão sobrescritos). Os itens de `foreign` não são tocados, a menos que se use `--mirror`. Repasse também o que vier em `warnings`.
3. Só depois, e com o usuário de acordo, rode `deployer push <alvo> --yes --json`. Sem `--yes` o push não roda em modo não interativo.
4. Leia `result.failed`: se não estiver vazio, relate cada falha ao usuário.

Se o alvo tiver `hooks` ou `files`, o `plan` os traz em `plan.hooks` (comandos como escritos no arquivo) e `plan.files`. Rode `plan` e leia `plan.hooks` antes do `push`: os comandos rodam no servidor, muitas vezes como root, e `push --yes` os executa sem outra pergunta. Mostre-os ao usuário junto com o resto. O `plan` nunca executa hook; o hook local de antes do envio (o build) só roda no `push`, então o plano pode não refletir o build. Leia também `result.hooks` (comandos que rodaram, com código de saída e saída). Nunca adicione `hooks` nem `files` ao `deployer.json` sem o usuário pedir, e nunca use `--no-hooks` sem pedido do usuário. Nunca escreva um segredo num comando de hook: use `${VAR}` e peça ao usuário para definir a variável.

Se `plan` ou `push` falhar com `deployer.json não confiável`, o config tem hooks, `files`, variáveis, `password_env`, algum alvo do tipo local, `source` fora da pasta ou `key` num caminho de rede e o usuário ainda não confiou nele. Nunca rode `deployer trust` por iniciativa própria, nem use `--yes` esperando que ele resolva. Leia o `deployer.json`, mostre ao usuário os hooks, os `files` com a origem, as variáveis, o `password_env`, o caminho de cada alvo local e o `source`, e peça que ele rode o comando ou autorize por escrito que você o rode.

Nunca use `--mirror` (apaga também o que o deployer não enviou), `--allow-empty` (aceita uma origem sem arquivos e apaga tudo o que o deployer enviou), `--force-delete` (apaga os arquivos antigos mesmo se o envio dos novos falhar) nem `--accept-new-host` (aceita a chave de um servidor SFTP desconhecido) sem pedido explícito do usuário. Se o push falhar por host desconhecido, explique e pergunte.

## 4. Códigos de saída

| Código | Significa | O que fazer |
|---|---|---|
| 0 | Sucesso | Resuma o resultado ao usuário. |
| 1 | Erro (rede, login, envio com falhas) | Leia `error` e `result.failed`. Não repita às cegas: corrija a causa, rode `deployer plan <alvo> --json` de novo e mostre o plano ao usuário antes de um novo push. O push continua de onde parou. |
| 2 | Erro de configuração ou de uso | Rode `deployer validate`, corrija o `deployer.json` ou o comando. |
| 3 | Alvo em uso (lock ocupado) | Outro push está rodando no alvo; a mensagem diz quem. Avise o usuário e aguarde. Nunca use `--force-unlock` sem perguntar ao usuário. |

## 5. Entender uma exclusão ou permissão

Antes de mudar `exclude` ou `permissions` no schema, rode `deployer explain <caminho>`. Ele mostra se o caminho está excluído, por qual regra, e a permissão final. Use `--target <alvo>` para incluir as regras de um alvo.

## 6. Versão nova

Se a saída `--json` trouxer `update` (campos `current`, `latest` e `url`), avise o usuário e passe o link. Não tente atualizar por conta própria: as releases ficam em https://github.com/BrendownFerreira/deployer/releases. Depois de atualizar o binário, `deployer skill install` renova este arquivo.

# Troubleshooting

Search this page (Ctrl+F) for a few words of the message you got; the program writes in Portuguese. Known limits are [at the end](#known-limits).

## Config

| Message | What to do |
|---|---|
| `open deployer.json` | There is no `deployer.json` in this folder. Go to your project folder, or use `-c <file>` |
| `a pasta de source não existe` | If `source` is a build folder, run your build first. Otherwise, correct the path |
| `arquivo de send_as para`, `arquivo de files para` | The local file does not exist. In `send_as` it is the left side, and starts from the `path` of the project. In `files` (simple format) it is the right side, and starts from the folder of `deployer.json` |
| `fora do formato do deployer.json` | The file has a wrong or missing field. Each line below the message is one problem. If the field is new, update `deployer` |
| `só vale em alvo sftp` | `remote` hooks need SFTP. Remove them from the project, or send it only to SFTP targets (in the simple format, remove them from the target) |
| `alvo "..." não existe` | The name in the command is not in the config. The message lists the ones that are |
| `deployer.json não confiável` | The config needs your review. See [Trust](trust.md) |
| `invalid character` | The JSON is broken, usually by a comma missing between two fields or left after the last one |
| `está em source e em files` | A file of the project has the same destination as one in `send_as` or `files`. Add it to `exclude` |
| `espera 1 argumento(s), recebeu 0` | Name the project: `deployer pull site`. In the [simple format](schema.md#simple-format), name the target, also for `plan` and `push` |
| `projeto "..." não existe` | The message lists the projects of the config. For a target, use `--target` |
| `vão para o mesmo destino`, `fica dentro do de`, `dentro do destino de`, `é, ou contém, a pasta` | A project would write over another one. See [Two projects on the same server](projects.md#two-projects-on-the-same-server) |
| `enviam a mesma pasta com hooks.local.before diferentes` | Push these projects one at a time. See [What happens in a push](projects.md#what-happens-in-a-push) |
| `tem mais de um alvo: use --target` | `pull` brings from one target at a time |
| `use --project` | `explain` needs to know which project's rules to show |
| `já existe "..." no destino, e não é um link` | `symlinks` found a real file or folder where the link goes. Look at what is there, then choose with [`if_exists`](projects.md#create-links-on-the-server) |
| `permissions.owner: o usuário ... não existe no destino` (or `o grupo`) | Check the name on the server with `id` or `getent group`. If the server does not run commands, write [numbers](permissions.md#owner-and-group) |
| `falha (chown)` with `trocar o usuário costuma exigir root` | The login user may not give a file away. Change only the group, to one the login user is in, or remove the rule |
| `chave duplicada` | The same field appears twice in the file. Remove one |

## Connection

| Message | What to do |
|---|---|
| `não está no known_hosts` | First connection to this server. See [The first connection](targets.md#the-first-connection-to-a-server) |
| `knownhosts: key mismatch` | The server's key changed. If you reinstalled the server, or your provider confirms the change, run `ssh-keygen -R example.com` (`ssh-keygen -R "[example.com]:2222"` for another port) and connect again as the first time. Otherwise stop: someone may be intercepting the connection |
| `ssh: no key found` | The file in `key_file` is not an OpenSSH private key. A PuTTY key (`.ppk`) must be [converted](targets.md#sftp) first |
| `lendo chave:` | The file in `key_file` or `DEPLOYER_SSH_KEY` does not exist on this computer |
| `pede passphrase ... pulando` | The key has a passphrase. [Give the passphrase](targets.md#passwords-and-passphrases), or load the key in the SSH agent |
| `ssh: unable to authenticate` | The SFTP server refused your login. Check `user`, and the key. A default key with a passphrase is skipped without a warning: load it in the SSH agent, or set `key_file` and the passphrase. With `password_env`, also check that the variable is set in this terminal: on SFTP the message does not say when it is empty |
| `password_file:` or `passphrase_file:` | The file does not exist, is empty, or is not UTF-8 text. In Windows PowerShell 5, `>` writes another format: use `Set-Content -Encoding ascii`, or save it as UTF-8 in an editor |
| `use só um destes campos` | The target gives the same password, passphrase or key in two ways. Keep one |
| `(password_env) vazia ou ausente` | FTP only: the password variable is not set in this terminal. See [Targets and login](targets.md) |
| `ftp: login em`, with `530` | The FTP server refused the user or the password |
| `tls: failed to verify certificate` | Read the end of the message. `is valid for ..., not ...`: use as `host` the server name your provider gives. `has expired` or `unknown authority`: ask the provider to fix the certificate; if they say it is fine, stop, because someone may be intercepting the connection. Do not use `tls: none` to get around it. The message usually starts with `ftp: login em`, but the password is not the problem |
| `dial tcp`, `ftp: conectando a` | Could not connect. Check `host`, `port` and your firewall |
| `variável de ambiente ... não definida` | Your config uses `${NAME}`. Set the variable the message names, in the terminal or in the file of [`env_file`](hooks.md#variables). A `.env` file is read only when `env_file` names it |
| `env_file: ... linha 3: use NOME=valor` | Line 3 of that file is not in the form `NAME=value` |
| `env_file: ... não é um texto UTF-8` | Save the file again as UTF-8. The `>` of Windows PowerShell writes another format |
| `a conexão com o servidor caiu e foi refeita` | Nothing. The connection dropped, was reopened, and the push went on |
| `a conexão caiu e não deu para refazer` | The server did not answer for a minute. Run `push` again when it is back |
| `tls none: usuário, senha e arquivos trafegam sem criptografia` | Your FTP connection is not encrypted. Use `explicit` or `implicit` in `tls` if the server allows it |

## Push

| Message | What to do |
|---|---|
| `push precisa de --yes`, `pull precisa de --yes`, `--json precisa de --yes` | There is nobody to answer the question. Add `--yes` in scripts |
| `o plano não reflete o build` | Normal when you have a `local.before` hook. `plan` does not run your build, so it shows the files as they are now. `push` builds first, and then makes its own plan |
| `estado guardado só nesta máquina` | The history is only on this computer. See [Where the history is kept](deploying.md#where-the-history-is-kept) |
| `permission denied` | The login user cannot write to `path`. On the server, create the folder and give it to that user: `sudo mkdir -p /var/www/my-site && sudo chown deploy /var/www/my-site`. If the site is already online, its subfolders may belong to another user: see them with `ls -l`, and give `deploy` the ones you send files to, not the ones your app writes in, such as uploads |
| `550`, on FTP | The server refused the folder or the file: `path` is probably wrong, or your login cannot write there. Open the same login in an FTP program and copy the folder you see. If you land inside the site folder, use `/` |
| `a origem não tem nenhum arquivo` | There is nothing to send: your build probably failed, or `source` is wrong. Use `--allow-empty` only if you want to delete everything you sent before |
| `alvo em uso por` | Another push is running, or died a few minutes ago. Wait, or see [Two people pushing at once](deploying.md#two-people-pushing-at-once) |
| `hook ... falhou` | A command failed; its own message is just above. After the upload, the files are already on the server. `sudo: a password is required` means that the [sudo rule](hooks.md#hooks-run-commands) is missing, or that its command is not exactly the same |
| `command not found`, in a `remote` hook | The program is not in the `PATH` of commands that `deployer` runs. [Use its full path](hooks.md#hooks-run-commands) |
| `a trava do alvo não foi apagada` | The connection dropped at the end of the push. If the next one is refused, wait 3 minutes and try again |
| `lock abandonado` | An earlier push died. The next one takes over by itself |
| `outro push assumiu o lock deste alvo` | Someone used `--force-unlock`, or deleted the lock file, during your push, which stopped midway. Run `plan` to see what is missing |
| `temporários órfãos no destino` | An earlier push was interrupted. The next one deletes those files |
| `exclusões adiadas porque houve falha no envio` | Old files were kept because some upload failed. Push again |
| `é um link no destino; nada abaixo dela será enviado` | A folder of your project is a link on the server. Point `path` at the real folder, or remove the link |
| `SITE CHMOD recusado pelo servidor` | This FTP server does not accept permission changes. The files were sent without them |
| `rename não atômico` | This FTP server cannot replace a file in one step, so the file was missing for an instant |
| `tratado como primeiro deploy` | The saved history could not be read. Everything is sent again, and nothing is deleted unless you use `--mirror` |
| `--mirror recusado` | It cannot tell whether the state folder is inside `path`, and will not risk deleting it. Write `path` and `state_dir` as full paths. If the message is `falta valor para ${...}`, another project may be on the same destination: set that variable, or push without `--mirror` ([projects](projects.md#two-projects-on-the-same-server)) |

## Pull

| Message | What to do |
|---|---|
| `alterado aqui desde o último pull`, `o conteúdo local é diferente` | A conflict: your copy is not the one from the server. Keep a copy of yours, then name the source and add `--force`, as below |
| `origem ... pulada` | The source has a `before` command, and a file in conflict or refused, so nothing ran. Solve that and pull again |
| `o próximo push para "..." enviaria o que veio do servidor` | Add the lines shown to `exclude`. See [Set it up](pull.md#set-it-up) |
| `existe aqui, sem registro e com outro tamanho` | A different file with that name is already here. Move it, or name the source and add `--force`: `deployer pull site logs --force` (simple format: the target name) |
| `o git não ignora o que vem do servidor` | Add the line shown to `.gitignore` |
| `não deu para conferir o .gitignore` | Git did not answer. Run `git status` in the folder to see why |
| `não rodou [remoto] depois` | A command after the copy did not run because something did not arrive. Files may be left on the server |
| `a origem mudou no servidor durante a cópia` | Files changed during the copy. Run it again |
| `origem ... vazia` | The folder on the server is empty. On FTP, `vazia ou sem permissão`: it is empty, or your user cannot read it |

## Known limits

**Push**

- After renaming `Foo.txt` to `foo.txt`, a Linux server keeps both. Delete the old one by hand.
- If the server's user has no home folder it can write to, set [`state_dir`](schema.md#where-the-state-lives) to one it can.
- A server that stops answering takes about 2 to 3 minutes to be noticed. Press Ctrl-C twice to leave at once; the next push may then have to wait 30 minutes for the lock.
- On FTP with `state_dir`, two pushes started in the same instant may not see each other: FTP cannot create a lock file exclusively, so `deployer` writes it and checks again 2 seconds later.
- FTP does not continue an interrupted file: the next push sends it again from the start.
- Links inside the project are skipped, with a warning. A `source` that is itself a link is followed.
- Two files whose names differ only in upper and lower case are an error.

**Pull**

- Two `pull` commands on the same target at the same time do not know about each other.
- On an FTP server without file dates, `latest` does not work: ask for the file by name, or use `--all`. A file replaced by another of the same size is not noticed there: delete your copy and run it again.
- A few SFTP servers send less data per request than `deployer` asks for. The file then fails; it is never left incomplete.
- A destination that goes through a link out of the project is refused.
- A `pull` that is killed may leave a file ending in `.deployer-tmp`. It is safe to delete.

Still stuck? [Open an issue](https://github.com/BrendownFerreira/deployer/issues).

# Notas de desenho

Por que o `deployer` funciona como funciona. São notas para quem mexe no código; para usar a ferramenta, veja a [documentação](../README.md), em inglês.

| Documento | Assunto |
|---|---|
| [overview.md](overview.md) | Objetivos, estado, montagem do plano, envio, lock |
| [hooks.md](hooks.md) | Hooks, `files` e `${VAR}` |
| [trust.md](trust.md) | Confiança por config |
| [pull.md](pull.md) | Trazer arquivos do servidor |
| [projects.md](projects.md) | Vários projetos, `send_as`, `folders`, `symlinks`, `owner` e instalador da skill |

No código, "design §7.4" aponta para a seção 7.4 do `overview.md`; em `internal/pull`, as seções são do `pull.md`. As notas registram a decisão na data em que foi tomada: onde divergirem da documentação, vale a documentação.

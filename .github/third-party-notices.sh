#!/bin/sh
# Licenças do que vai dentro do binário (Go e módulos), para o pacote da release.
set -eu
echo "deployer includes the software below, under these licenses."
printf '\n==== Go ====\n\n'
cat "$(go env GOROOT)/LICENSE"
mods=$(for os in windows linux; do
	GOOS=$os go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}{{"\t"}}{{.Dir}}{{end}}{{end}}' ./cmd/deployer || exit 1
done)
printf '%s\n' "$mods" | sort -u | while IFS="$(printf '\t')" read -r name dir; do
	[ -n "$name" ] || continue
	printf '\n==== %s ====\n\n' "$name"
	cat "$dir/LICENSE" # sem LICENSE, falha aqui e a release para
done

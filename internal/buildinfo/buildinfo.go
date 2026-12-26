// Package buildinfo expõe a versão do binário, preenchida por -ldflags -X na release
// e pela versão do módulo que o Go grava no binário nos outros casos (go install, go build).
package buildinfo

import (
	"fmt"
	"runtime/debug"
	"strings"

	"golang.org/x/mod/module"
)

var (
	Version = "dev"
	Commit  = ""
	Date    = ""
)

func init() {
	if Version != "dev" {
		return
	}
	if bi, ok := debug.ReadBuildInfo(); ok {
		Version = moduleVersion(bi.Main.Version)
	}
}

// moduleVersion tira o "v" da versão do módulo; sem versão ("" ou "(devel)") o binário segue "dev".
func moduleVersion(v string) string {
	if v, ok := strings.CutPrefix(v, "v"); ok {
		return v
	}
	return "dev"
}

// String é a linha de `deployer version`: "deployer v0.3.0 (abc1234, 2026-12-26)".
func String() string {
	v := Version
	if v != "dev" {
		v = "v" + v
	}
	switch {
	case Commit != "":
		return fmt.Sprintf("deployer %s (%s, %s)", v, Commit, Date)
	case v == "dev", module.IsPseudoVersion(v), strings.HasSuffix(v, "+dirty"): // compilado entre duas releases
		return "deployer " + v + " (versão de desenvolvimento)"
	}
	return "deployer " + v
}

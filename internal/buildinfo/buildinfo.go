// Package buildinfo expõe a versão do binário, preenchida por -ldflags -X na release
// e pela versão do módulo que o Go grava no binário nos outros casos (go install, go build).
package buildinfo

import (
	"fmt"
	"runtime/debug"
	"strings"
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

func String() string {
	if Commit == "" {
		return "deployer " + Version
	}
	return fmt.Sprintf("deployer %s (%s, %s)", Version, Commit, Date)
}

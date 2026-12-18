// Package buildinfo expõe a versão do binário, preenchida por -ldflags -X.
package buildinfo

import "fmt"

var (
	Version = "dev"
	Commit  = ""
	Date    = ""
)

func String() string {
	if Commit == "" {
		return "deployer " + Version
	}
	return fmt.Sprintf("deployer %s (%s, %s)", Version, Commit, Date)
}

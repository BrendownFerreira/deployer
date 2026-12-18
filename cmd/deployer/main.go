package main

import (
	"os"

	"github.com/Br3n0k/deployer/internal/cli"
)

func main() {
	os.Exit(cli.Main(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

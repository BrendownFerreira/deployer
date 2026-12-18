package main

import (
	"fmt"
	"os"

	"github.com/Br3n0k/deployer/internal/buildinfo"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "version" {
		fmt.Println(buildinfo.String())
	}
}

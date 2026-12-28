package cli

import "os/exec"

func mklinkJunction(link, target string) error {
	return exec.Command("cmd", "/c", "mklink", "/J", link, target).Run()
}

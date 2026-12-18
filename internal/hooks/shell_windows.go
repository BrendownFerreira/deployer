package hooks

import (
	"context"
	"os/exec"
	"syscall"
)

// shellCmd passa a linha ao cmd sem o reaspeamento de argumentos do Go.
func shellCmd(ctx context.Context, cmd string) *exec.Cmd {
	c := exec.CommandContext(ctx, "cmd")
	c.SysProcAttr = &syscall.SysProcAttr{CmdLine: "cmd /C " + cmd}
	return c
}

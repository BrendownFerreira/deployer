//go:build !windows

package hooks

import (
	"context"
	"os/exec"
	"syscall"
)

// shellCmd roda em grupo próprio para que o cancelamento mate também os filhos do shell.
func shellCmd(ctx context.Context, cmd string) *exec.Cmd {
	c := exec.CommandContext(ctx, "sh", "-c", cmd)
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }
	return c
}

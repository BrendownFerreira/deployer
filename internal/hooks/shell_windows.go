package hooks

import (
	"context"
	"os/exec"
	"strconv"
	"syscall"
)

// shellCmd (cmd /S mantém as aspas externas da linha) passa a linha ao cmd sem o reaspeamento de argumentos do Go e, ao cancelar, mata a árvore de processos.
func shellCmd(ctx context.Context, cmd string) *exec.Cmd {
	c := exec.CommandContext(ctx, "cmd")
	c.SysProcAttr = &syscall.SysProcAttr{CmdLine: "cmd /S /C \"" + cmd + "\""}
	c.Cancel = func() error {
		if exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(c.Process.Pid)).Run() != nil {
			return c.Process.Kill()
		}
		return nil
	}
	return c
}

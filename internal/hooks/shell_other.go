//go:build !windows

package hooks

import (
	"context"
	"os/exec"
)

func shellCmd(ctx context.Context, cmd string) *exec.Cmd {
	return exec.CommandContext(ctx, "sh", "-c", cmd)
}

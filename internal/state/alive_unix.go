//go:build unix

package state

import "syscall"

// exited diz se o processo pid desta máquina já terminou. Na dúvida, false.
func exited(pid int) bool { return syscall.Kill(pid, 0) == syscall.ESRCH }

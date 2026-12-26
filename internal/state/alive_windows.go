package state

import "syscall"

// exited diz se o processo pid desta máquina já terminou. Na dúvida, false.
func exited(pid int) bool {
	h, err := syscall.OpenProcess(syscall.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return err == syscall.Errno(87) // ERROR_INVALID_PARAMETER: não existe
	}
	defer syscall.CloseHandle(h)
	ev, err := syscall.WaitForSingleObject(h, 0)
	return err == nil && ev == syscall.WAIT_OBJECT_0
}

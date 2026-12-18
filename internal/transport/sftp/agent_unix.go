//go:build !windows

package sftp

import "net"

// dialAgent devolve nil quando não há agente utilizável (silencioso: é só um método a menos).
func dialAgent(getenv func(string) string) net.Conn {
	sock := getenv("SSH_AUTH_SOCK")
	if sock == "" {
		return nil
	}
	c, err := net.Dial("unix", sock)
	if err != nil {
		return nil
	}
	return c
}

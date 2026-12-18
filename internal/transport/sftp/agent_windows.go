package sftp

import (
	"net"

	"github.com/Microsoft/go-winio"
)

const openSSHAgentPipe = `\\.\pipe\openssh-ssh-agent`

// dialAgent devolve nil quando o pipe do OpenSSH Agent não existe (silencioso).
func dialAgent(func(string) string) net.Conn {
	c, err := winio.DialPipe(openSSHAgentPipe, nil)
	if err != nil {
		return nil
	}
	return c
}

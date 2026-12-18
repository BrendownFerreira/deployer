package sftp

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/Br3n0k/deployer/internal/config"
)

var defaultKeyNames = []string{"id_ed25519", "id_ecdsa", "id_rsa"}

// buildAuth monta a lista de métodos na ordem do design §5.3. Os closers (conexão do agente)
// devem ser fechados junto com o cliente. Nenhuma mensagem de erro ou aviso contém segredo.
func buildAuth(tg *config.Target, o Options) (methods []ssh.AuthMethod, closers []io.Closer, err error) {
	// 1 e 2: chaves pedidas explicitamente. Falha ao ler ou decifrar é erro; passphrase ausente é aviso.
	for _, p := range []string{tg.Key, o.Getenv("DEPLOYER_SSH_KEY")} {
		if p == "" {
			continue
		}
		p = expandHome(p, o.HomeDir)
		s, perr := loadKey(p, o.Getenv(tg.PassphraseEnv))
		var missing *ssh.PassphraseMissingError
		switch {
		case errors.As(perr, &missing):
			o.Warn(fmt.Sprintf("chave %s pede passphrase e a variável de ambiente não está definida; pulando", p))
		case perr != nil:
			return nil, nil, perr
		default:
			methods = append(methods, ssh.PublicKeys(s))
		}
	}
	// 3: agente do sistema
	if !o.NoAgent {
		if c := dialAgent(o.Getenv); c != nil {
			closers = append(closers, c)
			methods = append(methods, ssh.PublicKeysCallback(agent.NewClient(c).Signers))
		}
	}
	// 4: chaves padrão que não pedem passphrase
	if o.HomeDir != "" {
		for _, n := range defaultKeyNames {
			p := filepath.Join(o.HomeDir, ".ssh", n)
			if _, serr := os.Stat(p); serr != nil {
				continue
			}
			if s, perr := loadKey(p, ""); perr == nil {
				methods = append(methods, ssh.PublicKeys(s))
			}
		}
	}
	// 5: senha
	if tg.PasswordEnv != "" {
		if pw := o.Getenv(tg.PasswordEnv); pw != "" {
			methods = append(methods, ssh.Password(pw))
		}
	}
	return methods, closers, nil
}

// loadKey lê uma chave privada. Com passphrase vazia e chave cifrada, devolve *ssh.PassphraseMissingError.
func loadKey(path, passphrase string) (ssh.Signer, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("lendo chave: %w", err)
	}
	s, err := ssh.ParsePrivateKey(b)
	var missing *ssh.PassphraseMissingError
	if errors.As(err, &missing) && passphrase != "" {
		s, err = ssh.ParsePrivateKeyWithPassphrase(b, []byte(passphrase))
	}
	if err != nil && !errors.As(err, &missing) {
		return nil, fmt.Errorf("chave %s: %w", path, err)
	}
	return s, err
}

func expandHome(p, home string) string {
	if home != "" && (p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`)) {
		return filepath.Join(home, p[1:])
	}
	return p
}

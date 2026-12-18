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

	"github.com/BrendownFerreira/deployer/internal/config"
)

var defaultKeyNames = []string{"id_ed25519", "id_ecdsa", "id_rsa"}

// buildAuth monta os métodos na ordem do design §5.3. O x/crypto só tenta um método por nome e todo
// ssh.PublicKeys se chama "publickey"; por isso as chaves (explícitas, agente, padrão) vão num único
// PublicKeysCallback, que as oferece em ordem, e a senha vem depois. Os closers (conexão do agente)
// devem ser fechados junto com o cliente. Nenhuma mensagem de erro ou aviso contém segredo.
func buildAuth(tg *config.Target, o Options) (methods []ssh.AuthMethod, closers []io.Closer, err error) {
	var explicit, defaults []ssh.Signer
	var ag agent.Agent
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
			explicit = append(explicit, s)
		}
	}
	// 3: agente do sistema
	if !o.NoAgent {
		if c := dialAgent(o.Getenv); c != nil {
			closers = append(closers, c)
			ag = agent.NewClient(c)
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
				defaults = append(defaults, s)
			}
		}
	}
	if len(explicit)+len(defaults) > 0 || ag != nil {
		methods = append(methods, ssh.PublicKeysCallback(signerList(explicit, ag, defaults)))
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

// signerList devolve as chaves a oferecer: explícitas, agente (erro ignorado), padrão.
// Sem repetidas: cada oferta gasta uma tentativa do MaxAuthTries do servidor.
func signerList(explicit []ssh.Signer, ag agent.Agent, defaults []ssh.Signer) func() ([]ssh.Signer, error) {
	return func() ([]ssh.Signer, error) {
		var out []ssh.Signer
		seen := map[string]bool{}
		add := func(ss []ssh.Signer) {
			for _, s := range ss {
				if k := string(s.PublicKey().Marshal()); !seen[k] {
					seen[k] = true
					out = append(out, s)
				}
			}
		}
		add(explicit)
		if ag != nil {
			if s, err := ag.Signers(); err == nil { // agente vazio ou com erro não bloqueia o resto
				add(s)
			}
		}
		add(defaults)
		return out, nil
	}
}

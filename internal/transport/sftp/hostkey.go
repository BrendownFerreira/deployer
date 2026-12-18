package sftp

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"sync"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// ErrUnknownHost indica um host ausente do known_hosts. Não existe modo que pule a verificação.
type ErrUnknownHost struct{ Host, Fingerprint string }

func (e ErrUnknownHost) Error() string {
	return fmt.Sprintf("host %s não está no known_hosts (chave %s); confira a impressão digital e use --accept-new-host para confiar nele", e.Host, e.Fingerprint)
}

// hostKeyChecker verifica a chave do servidor contra o known_hosts.
type hostKeyChecker struct {
	path   string
	accept bool
	check  ssh.HostKeyCallback // nil: arquivo inexistente, todo host é desconhecido

	mu       sync.Mutex
	algos    []string // tipos de chave que o known_hosts tem para o host, quando o servidor ofereceu outro tipo
	verified bool     // alguma chamada aceitou a chave (conhecida, ou nova com accept)
}

func newHostKeyChecker(path string, accept bool) (*hostKeyChecker, error) {
	h := &hostKeyChecker{path: path, accept: accept}
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) && accept {
		if err := appendLine(path, ""); err != nil { // cria vazio, 0600
			return nil, err
		}
	}
	cb, err := knownhosts.New(path)
	switch {
	case err == nil:
		h.check = cb
	case !errors.Is(err, fs.ErrNotExist):
		return nil, fmt.Errorf("lendo known_hosts: %w", err)
	}
	return h, nil
}

func (h *hostKeyChecker) callback(hostname string, remote net.Addr, key ssh.PublicKey) error {
	err := h.verify(hostname, remote, key)
	if err == nil {
		h.mu.Lock()
		h.verified = true
		h.mu.Unlock()
	}
	return err
}

func (h *hostKeyChecker) isVerified() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.verified
}

func (h *hostKeyChecker) verify(hostname string, remote net.Addr, key ssh.PublicKey) error {
	var err error = &knownhosts.KeyError{}
	if h.check != nil {
		if err = h.check(hostname, remote, key); err == nil {
			return nil
		}
	}
	var ke *knownhosts.KeyError
	if !errors.As(err, &ke) {
		return err
	}
	if len(ke.Want) > 0 { // chave diferente da conhecida: erro duro, sem fallback
		h.noteAlgos(ke.Want, key)
		return err
	}
	fp := ssh.FingerprintSHA256(key)
	if !h.accept {
		return ErrUnknownHost{Host: hostname, Fingerprint: fp}
	}
	return appendLine(h.path, knownhosts.Line([]string{hostname}, key))
}

// noteAlgos guarda os algoritmos conhecidos quando o servidor só ofereceu um tipo de chave
// que o known_hosts não tem. O Dial repete uma vez pedindo esses algoritmos; a verificação continua valendo.
func (h *hostKeyChecker) noteAlgos(want []knownhosts.KnownKey, got ssh.PublicKey) {
	var algos []string
	for _, w := range want {
		if w.Key.Type() == got.Type() {
			return // mesmo tipo, chave diferente: mudou de verdade
		}
		if w.Key.Type() == ssh.KeyAlgoRSA {
			algos = append(algos, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256)
		} else {
			algos = append(algos, w.Key.Type())
		}
	}
	h.mu.Lock()
	h.algos = algos
	h.mu.Unlock()
}

func (h *hostKeyChecker) retryAlgos() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	a := h.algos
	h.algos = nil
	return a
}

// appendLine acrescenta uma linha ao known_hosts (criando pasta 0700 e arquivo 0600).
func appendLine(path, line string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if line == "" {
		return nil
	}
	if fi, err := f.Stat(); err == nil && fi.Size() > 0 { // não colar na última linha sem \n
		last := make([]byte, 1)
		if _, err := f.ReadAt(last, fi.Size()-1); err == nil && last[0] != '\n' {
			line = "\n" + line
		}
	}
	_, err = f.WriteString(line + "\n")
	return err
}

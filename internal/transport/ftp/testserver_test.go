package ftp

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ftpserver "github.com/fclairamb/ftpserverlib"
	"github.com/spf13/afero"
)

const (
	testUser = "u"
	testPass = "senha-secreta-do-teste"
)

type chmodCall struct {
	name string
	mode os.FileMode
}

// hookFs injeta comportamento de servidor no afero.Fs: recusar rename por cima e registrar chmods.
type hookFs struct {
	afero.Fs
	mu     sync.Mutex
	rename func(fs afero.Fs, old, new string) error
	chmods []chmodCall
}

func (h *hookFs) Rename(o, n string) error {
	h.mu.Lock()
	rename := h.rename
	h.mu.Unlock()
	if rename != nil {
		if err := rename(h.Fs, o, n); err != nil {
			return err
		}
	}
	return h.Fs.Rename(o, n)
}

func (h *hookFs) Chmod(name string, mode os.FileMode) error {
	h.mu.Lock()
	h.chmods = append(h.chmods, chmodCall{name, mode})
	h.mu.Unlock()
	return h.Fs.Chmod(name, mode)
}

func (h *hookFs) chmodCalls() []chmodCall {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]chmodCall(nil), h.chmods...)
}

type srvCfg struct {
	mode   string // "none" (padrão), "explicit" ou "implicit"
	noMLST bool
	noSite bool
	rename func(fs afero.Fs, old, new string) error
}

type testSrv struct {
	port    int
	dir     string // pasta real servida
	fs      *hookFs
	caPool  *x509.CertPool
	connect atomic.Int32 // total de conexões de controle aceitas
}

type testDriver struct {
	s        *testSrv
	settings ftpserver.Settings
	tlsCfg   *tls.Config
}

func (d *testDriver) GetSettings() (*ftpserver.Settings, error) { s := d.settings; return &s, nil }
func (d *testDriver) ClientConnected(ftpserver.ClientContext) (string, error) {
	d.s.connect.Add(1)
	return "deployer test", nil
}
func (d *testDriver) ClientDisconnected(ftpserver.ClientContext) {}
func (d *testDriver) AuthUser(_ ftpserver.ClientContext, user, pass string) (ftpserver.ClientDriver, error) {
	if user != testUser || pass != testPass {
		return nil, errors.New("login incorreto")
	}
	return d.s.fs, nil
}
func (d *testDriver) GetTLSConfig() (*tls.Config, error) {
	if d.tlsCfg == nil {
		return nil, errors.New("sem TLS")
	}
	return d.tlsCfg, nil
}

// newCert gera uma CA e um certificado de servidor para 127.0.0.1 assinado por ela.
func newCert(t *testing.T) (*x509.CertPool, tls.Certificate) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caTpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "deployer test CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTpl, caTpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	ca, _ := x509.ParseCertificate(caDER)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "127.0.0.1"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, ca, &key.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	return pool, tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// startServer sobe um servidor FTP em 127.0.0.1 servindo uma pasta temporária.
func startServer(t *testing.T, c srvCfg) *testSrv {
	t.Helper()
	dir := t.TempDir()
	s := &testSrv{dir: dir}
	s.fs = &hookFs{Fs: afero.NewBasePathFs(afero.NewOsFs(), dir), rename: c.rename}
	d := &testDriver{s: s, settings: ftpserver.Settings{
		ListenAddr: "127.0.0.1:0", PublicHost: "127.0.0.1",
		DisableMLST: c.noMLST, DisableMLSD: c.noMLST, DisableSite: c.noSite,
	}}
	if c.mode == "explicit" || c.mode == "implicit" {
		pool, cert := newCert(t)
		s.caPool = pool
		d.tlsCfg = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
		if c.mode == "implicit" {
			d.settings.TLSRequired = ftpserver.ImplicitEncryption
		}
	}
	srv := ftpserver.NewFtpServer(d)
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	go srv.Serve()
	t.Cleanup(func() { srv.Stop() })
	_, p, _ := net.SplitHostPort(srv.Addr())
	s.port, _ = strconv.Atoi(p)
	return s
}

// root cria uma raiz vazia dentro da pasta servida e devolve o caminho FTP e o caminho real.
func (s *testSrv) root(t *testing.T) (string, string) {
	t.Helper()
	name := "w" + strconv.Itoa(int(time.Now().UnixNano()%1e9))
	real := filepath.Join(s.dir, name)
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	return "/" + name, real
}

func (h *hookFs) setRename(f func(fs afero.Fs, old, new string) error) {
	h.mu.Lock()
	h.rename = f
	h.mu.Unlock()
}

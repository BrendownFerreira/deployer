package connect

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BrendownFerreira/deployer/internal/config"
)

// A senha que só existe no env_file chega ao transporte: o erro é o da conexão, não o de senha ausente.
func TestOpenUsesEnvFilePassword(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "deployer.json")
	for f, s := range map[string]string{p: `{"env_file":"e","targets":{"p":{"type":"ftp","tls":"none","host":"127.0.0.1","port":1,"user":"u","path":"/p","password_env":"DEP_T_PW"}}}`, filepath.Join(dir, "e"): "DEP_T_PW=x\n"} {
		if err := os.WriteFile(f, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Open(t.Context(), cfg.Targets["p"], false); err == nil || strings.Contains(err.Error(), "password_env") {
		t.Fatalf("%v", err)
	}
}

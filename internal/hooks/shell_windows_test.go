package hooks

import (
	"bytes"
	"context"
	"testing"
)

// Uma linha que começa e termina com aspas sem /S perde as aspas externas e o cmd não acha o programa.
func TestLocalQuotedExeLine(t *testing.T) {
	var out bytes.Buffer
	code, err := Local(t.TempDir())(context.Background(), `"C:\Windows\System32\where.exe" "cmd"`, &out, &out)
	if err != nil || code != 0 {
		t.Fatalf("código %d, err %v, saída %q", code, err, out.String())
	}
}

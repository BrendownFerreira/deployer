package hooks

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestQuote(t *testing.T) {
	if got := Quote("/srv/my app/it's"); got != `'/srv/my app/it'\''s'` {
		t.Fatal(got)
	}
}

func TestRunPhaseStopsOnFirstFailure(t *testing.T) {
	var ran []string
	ex := func(_ context.Context, cmd string, o, _ io.Writer) (int, error) {
		ran = append(ran, cmd)
		fmt.Fprint(o, "out:"+cmd)
		if cmd == "b" {
			return 3, nil
		}
		return 0, nil
	}
	res, err := RunPhase(context.Background(), ex, "remote", "after", []string{"A", "B", "C"}, []string{"a", "b", "c"}, io.Discard, true)
	var he *Error
	if !errors.As(err, &he) || he.Command != "B" || he.ExitCode != 3 {
		t.Fatalf("err = %v", err)
	}
	if !slices.Equal(ran, []string{"a", "b"}) || len(res) != 2 || res[1].Output != "out:b" || *res[1].ExitCode != 3 {
		t.Fatalf("ran %v res %+v", ran, res)
	}
}

func TestRunPhaseCaptureLimit(t *testing.T) {
	ex := func(_ context.Context, _ string, o, _ io.Writer) (int, error) {
		o.Write(bytes.Repeat([]byte("x"), 70000))
		o.Write([]byte("END"))
		return 0, nil
	}
	res, _ := RunPhase(context.Background(), ex, "local", "before", []string{"x"}, []string{"x"}, io.Discard, true)
	if len(res[0].Output) != 65536 || !strings.HasSuffix(res[0].Output, "END") {
		t.Fatalf("len %d", len(res[0].Output))
	}
}

func TestLocalRunsInDir(t *testing.T) {
	dir := t.TempDir()
	cmd := "echo hi>out.txt"
	var buf bytes.Buffer
	res, err := RunPhase(context.Background(), Local(dir), "local", "before", []string{cmd}, []string{cmd}, &buf, false)
	if err != nil || *res[0].ExitCode != 0 {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "out.txt")); !strings.HasPrefix(string(b), "hi") {
		t.Fatalf("out.txt = %q", b)
	}
	if !strings.Contains(buf.String(), "> [local] "+cmd) {
		t.Fatalf("sem a linha do comando: %q", buf.String())
	}
}

func TestLocalExitCode(t *testing.T) {
	_, err := RunPhase(context.Background(), Local(t.TempDir()), "local", "after", []string{"exit 7"}, []string{"exit 7"}, io.Discard, true)
	var he *Error
	if !errors.As(err, &he) || he.ExitCode != 7 {
		t.Fatal(err)
	}
}

func TestRunPhaseCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ex := func(ctx context.Context, _ string, _, _ io.Writer) (int, error) { cancel(); return -1, ctx.Err() }
	res, err := RunPhase(ctx, ex, "local", "before", []string{"x"}, []string{"x"}, io.Discard, true)
	if !errors.Is(err, context.Canceled) || len(res) != 1 || res[0].ExitCode != nil {
		t.Fatalf("err %v res %+v", err, res)
	}
}

func TestRunPhasePreCanceledDispatchesNothing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	n := 0
	ex := func(context.Context, string, io.Writer, io.Writer) (int, error) { n++; return 0, nil }
	res, err := RunPhase(ctx, ex, "remote", "after", []string{"x"}, []string{"x"}, io.Discard, true)
	if !errors.Is(err, context.Canceled) || n != 0 || len(res) != 0 {
		t.Fatalf("err %v n %d res %+v", err, n, res)
	}
}

func TestLocalCancelKillsChildren(t *testing.T) {
	cmd := "sleep 30"
	if runtime.GOOS == "windows" {
		cmd = "ping -n 30 127.0.0.1 >nul"
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	start := time.Now()
	_, err := RunPhase(ctx, Local(t.TempDir()), "local", "before", []string{cmd}, []string{cmd}, io.Discard, true)
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 4*time.Second {
		t.Fatalf("err %v após %v", err, time.Since(start))
	}
}

func TestRunPhaseConcurrentWriters(t *testing.T) {
	ex := func(_ context.Context, _ string, o, e io.Writer) (int, error) {
		var wg sync.WaitGroup
		for _, w := range []io.Writer{o, e} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for range 200 {
					w.Write([]byte("x"))
				}
			}()
		}
		wg.Wait()
		return 0, nil
	}
	for _, capture := range []bool{true, false} {
		var buf bytes.Buffer
		if _, err := RunPhase(context.Background(), ex, "local", "before", []string{"x"}, []string{"x"}, &buf, capture); err != nil {
			t.Fatal(err)
		}
	}
}

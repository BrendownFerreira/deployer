package cli

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/term"

	"github.com/BrendownFerreira/deployer/internal/manifest"
	"github.com/BrendownFerreira/deployer/internal/plan"
)

// status é a linha de progresso: reescrita no lugar, só no terminal, e apagada antes de qualquer outra saída.
// Um *status nil não faz nada.
type status struct {
	mu    sync.Mutex
	w     io.Writer
	width func() int
	shown int // colunas ocupadas na tela
	last  time.Time
}

// startStatus liga a linha quando stderr é um terminal e devolve o que a apaga e desliga.
func (a *app) startStatus(json bool) func() {
	if json || a.env.Width == nil || a.env.Width() <= 0 {
		return func() {}
	}
	s, out, errw := &status{w: a.err, width: a.env.Width}, a.out, a.err
	a.status, a.out, a.err = s, clearing{s, out}, clearing{s, errw}
	return func() {
		s.clear()
		a.status, a.out, a.err = nil, out, errw
	}
}

// stage troca de etapa: aparece na hora.
func (s *status) stage(text string) { s.draw(func() string { return text }, true) }

// update é para o que muda muitas vezes por segundo: escreve no máximo dez.
func (s *status) update(text func() string) { s.draw(text, false) }

func (s *status) draw(text func() string, now bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !now && time.Since(s.last) < 100*time.Millisecond {
		return
	}
	line, cols := fit(esc(text()), s.width()-1) // a última coluna faria alguns terminais quebrarem a linha
	fmt.Fprint(s.w, "\r"+line+strings.Repeat(" ", max(s.shown-cols, 0)))
	s.shown, s.last = cols, time.Now()
}

func (s *status) clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.shown > 0 {
		fmt.Fprint(s.w, "\r"+strings.Repeat(" ", min(s.shown, max(s.width()-1, 0)))+"\r")
		s.shown = 0
	}
}

// clearing apaga a linha de progresso antes de escrever.
type clearing struct {
	s *status
	w io.Writer
}

func (c clearing) Write(b []byte) (int, error) {
	c.s.clear()
	return c.w.Write(b)
}

// fit corta s em width colunas e devolve quantas ocupa; ideogramas e emojis contam duas.
func fit(s string, width int) (string, int) {
	cols := 0
	for i, r := range s {
		n := 1
		if r >= 0x1100 {
			n = 2
		}
		if cols+n > width {
			return s[:i], cols
		}
		cols += n
	}
	return s, cols
}

// termWidth é a largura do terminal em w, ou 0 se w não é um terminal.
func termWidth(w io.Writer) int {
	f, ok := w.(*os.File)
	if !ok {
		return 0
	}
	n, _, err := term.GetSize(int(f.Fd()))
	if err != nil {
		return 0
	}
	return n
}

// applyStatus devolve as funções que apply.Run chama (uma por vez) para mostrar o andamento; sem a linha, sent é nil.
func (a *app) applyStatus(p plan.Plan, entries []manifest.Entry) (show func(op, path string), sent func(int64, bool)) {
	st := a.status
	if st == nil {
		return func(string, string) {}, nil
	}
	up := sending{files: len(p.Upload)}
	planned := make(map[string]bool, len(p.Upload))
	for _, u := range p.Upload {
		planned[u] = true
	}
	for _, e := range entries {
		if planned[e.Path] {
			up.bytes += e.Size
		}
	}
	type step struct {
		label    string
		n, total int
	}
	steps := map[string]*step{
		"mkdir":   {label: "Criando pastas", total: len(p.Mkdir) + 1}, // e a raiz
		"chmod":   {label: "Ajustando permissões", total: len(p.Chmod)},
		"chown":   {label: "Ajustando donos"}, // o do arquivo enviado vai junto do envio e não conta
		"symlink": {label: "Criando links", total: len(p.Links)},
		"delete":  {label: "Apagando arquivos", total: len(p.Delete)},
		"rmdir":   {label: "Removendo pastas", total: len(p.RemoveDir)},
	}
	for _, c := range p.Chown {
		if !planned[c.Path] {
			steps["chown"].total++
		}
	}
	file, op := "", ""
	draw := func(o string, text func() string) {
		if o != op { // etapa nova aparece na hora
			op = o
			st.stage(text())
			return
		}
		st.update(text)
	}
	upload := func() string { return up.String() + " " + file }
	show = func(o, path string) {
		if s := steps[o]; s != nil {
			s.n++
			draw(o, func() string { return fmt.Sprintf("%s: %d de %d %s", s.label, s.n, s.total, path) })
			return
		}
		file = path
		draw(o, upload)
	}
	return show, func(n int64, done bool) {
		up.add(n, done)
		st.update(upload)
	}
}

// sending é o andamento do envio, contado em bytes.
type sending struct {
	files, done int
	bytes, sent int64
}

func (s *sending) add(n int64, done bool) {
	s.sent += n
	if done {
		s.done++
	}
}

func (s *sending) String() string {
	part, total := s.sent, s.bytes
	if total == 0 {
		part, total = int64(s.done), int64(max(s.files, 1))
	}
	pct := max(part, 0) * 100 / total
	if s.done < s.files { // lido não é gravado: 100% só com o último arquivo no lugar
		pct = min(pct, 99)
	}
	return fmt.Sprintf("Enviando %d%% (%d de %d arquivos, %s de %s)", min(pct, 100), s.done, s.files, size(s.sent), size(s.bytes))
}

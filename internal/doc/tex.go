package doc

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/tdewolff/canvas"
	"github.com/tdewolff/canvas/renderers/rasterizer"
)

// Display math is typeset by star-tex, a pure Go port of Knuth's TeX, with
// Latin Modern fonts, so no TeX install is needed. It speaks plain TeX, so
// common LaTeX (matrices, cases, \text, \mathbb…) is translated first.
// Pictures are made in the background and cached on disk; the layout shows
// the Unicode version until one is ready, and bumps DiagramsReady when it is.

// mathInk is the color math is drawn in. rdxt assumes a dark theme, like
// its Mermaid pictures.
var mathInk = color.RGBA{0xE4, 0xE4, 0xE4, 0xFF}

// MathScale is how big display math is, relative to the terminal's text.
const MathScale = 1.0

var (
	texJobs   = make(chan texJob, 64)
	texOnce   sync.Once
	texMu     sync.Mutex
	texBusy   = map[string]bool{}   // cache path → queued or drawing
	texErrors = map[string]string{} // TeX → why it couldn't be typeset
)

type texJob struct {
	tex, out string
	cw, ch   int
}

// mathPicture lays out display math as a picture. It reports false when
// there's no picture (yet), so the caller shows text.
func (l *layout) mathPicture(tex string, src int, first, rest []Span) bool {
	cw, ch := l.opts.CellW, l.opts.CellH
	if cw <= 0 || ch <= 0 {
		return false
	}
	out := mathCache(tex, cw, ch)
	if out == "" || mathFailed(tex) != "" {
		return false
	}
	f, err := os.Open(out)
	if err != nil {
		queueMath(texJob{tex: tex, out: out, cw: cw, ch: ch})
		return false
	}
	cfg, _, err := image.DecodeConfig(f)
	f.Close()
	if err != nil || cfg.Width == 0 {
		return false
	}
	// The picture is made at twice the cell size, a whole number of cells.
	cols := max((cfg.Width+cw)/(2*cw), 1)
	rows := max((cfg.Height+ch)/(2*ch), 1)
	avail := l.avail(rest)
	if cols > avail { // too wide: shrink it to fit, keeping its shape
		rows = max(int(math.Ceil(float64(rows)*float64(avail)/float64(cols))), 1)
		cols = avail
	}
	rows = min(rows, MaxFigureRows)
	id := figureID(out, cols, rows)
	indent := Span{Text: spaces((avail - cols) / 2), Style: Plain, Src: -1}
	link := l.addLink(out, "")
	l.doc.Links[link].Image = true
	start := len(l.doc.Lines)
	for r := 0; r < rows; r++ {
		p := rest
		if r == 0 {
			p = first
		}
		st := Style{FG: Default, BG: Default, Link: link, Image: id}
		l.emit(Line{Spans: append(clone(p), indent, Span{Text: PlaceholderRow(r, cols), Style: st, Src: -1}), Src: src})
	}
	l.doc.Figures = append(l.doc.Figures, Figure{ID: id, Path: out, Cols: cols, Rows: rows, Line: start,
		Width: cfg.Width, Height: cfg.Height})
	return true
}

func mathCache(tex string, cw, ch int) string {
	dir, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("v1|%d|%d|%v|%s", cw, ch, mathInk, tex)))
	return filepath.Join(dir, "rdxt", "math", hex.EncodeToString(sum[:12])+".png")
}

// mathFailed says why TeX couldn't typeset this, or "" if it could (or
// hasn't tried yet).
func mathFailed(tex string) string {
	texMu.Lock()
	defer texMu.Unlock()
	return texErrors[tex]
}

func queueMath(j texJob) {
	texMu.Lock()
	if texBusy[j.out] {
		texMu.Unlock()
		return
	}
	texBusy[j.out] = true
	texMu.Unlock()
	texOnce.Do(func() { go texWorker() })
	select {
	case texJobs <- j:
	default: // a full queue: try again at the next layout
		texMu.Lock()
		delete(texBusy, j.out)
		texMu.Unlock()
	}
}

// texWorker typesets one formula at a time. A formula that takes too long
// is given up on; its goroutine is left to finish on its own.
func texWorker() {
	for j := range texJobs {
		done := make(chan error, 1)
		go func(j texJob) { done <- renderMath(j.tex, j.out, j.cw, j.ch) }(j)
		var err error
		select {
		case err = <-done:
		case <-time.After(5 * time.Second):
			err = errors.New("TeX took too long")
		}
		texMu.Lock()
		delete(texBusy, j.out)
		if err != nil {
			texErrors[j.tex] = err.Error()
		}
		texMu.Unlock()
		DiagramsReady.Add(1)
	}
}

// renderMath typesets tex in display style and writes a PNG of it, sized to
// a whole number of cells at twice the cell size, the ink centered.
func renderMath(tex, out string, cw, ch int) error {
	plain, err := plainTeX(tex)
	if err != nil {
		return err
	}
	path, err := parseTeX(`\displaystyle ` + plain)
	if err != nil {
		return err
	}
	b := path.Bounds()
	if b.W() <= 0 || b.H() <= 0 {
		return errors.New("nothing to draw")
	}
	// TeX sets 10pt type (3.5146mm). Match the terminal's text: its font is
	// about 80% of the cell's height. Twice that, for sharp Retina screens.
	fontPx := 0.8 * float64(ch) * MathScale * 2
	dpmm := fontPx / 3.5146
	padX, padY := fontPx*0.4, fontPx*0.25
	wpx := b.W()*dpmm + 2*padX
	hpx := b.H()*dpmm + 2*padY
	cols := int(math.Ceil(wpx / float64(2*cw)))
	rows := int(math.Ceil(hpx / float64(2*ch)))
	W, H := float64(cols*2*cw), float64(rows*2*ch)
	c := canvas.New(W/dpmm, H/dpmm)
	ctx := canvas.NewContext(c)
	ctx.SetFillColor(mathInk)
	ctx.DrawPath((W/dpmm-b.W())/2-b.X0, (H/dpmm-b.H())/2-b.Y0, path)
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return err
	}
	img := rasterizer.Draw(c, canvas.DPMM(dpmm), canvas.DefaultColorSpace)
	tmp := out + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	err = png.Encode(f, img)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, out)
}

// parseTeX runs TeX, turning a panic inside it into an error.
func parseTeX(formula string) (p *canvas.Path, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("TeX failed: %v", r)
		}
	}()
	p, err = canvas.ParseLaTeX(formula)
	if err != nil {
		return nil, texError(err)
	}
	return p, nil
}

// texError keeps the line of TeX's log that says what went wrong.
func texError(err error) error {
	for _, line := range strings.Split(err.Error(), "\n") {
		if strings.HasPrefix(line, "! ") && !strings.Contains(line, "Emergency stop") {
			return errors.New(strings.TrimPrefix(line, "! "))
		}
	}
	return errors.New("TeX couldn't typeset it")
}

// forbidden are TeX primitives a formula has no business using: they read
// or write files, or can loop forever.
var forbidden = regexp.MustCompile(`\\(input|include|openin|openout|read|write|immediate|special|def|edef|gdef|xdef|let|futurelet|csname|catcode|loop|repeat|expandafter|afterassignment|everymath|everydisplay|output|shipout|dump|batchmode|errorstopmode|newcommand|renewcommand)\b`)

var (
	envRe    = regexp.MustCompile(`(?s)\\begin\{(\w+)\*?\}(\{[^}]*\})?(.*?)\\end\{(\w+)\*?\}`)
	argCmdRe = regexp.MustCompile(`\\(text|textrm|mathrm|operatorname|textbf|mathbf|boldsymbol|textit|mathit|mathbb|mathcal|mathscr|mathsf|textsf|mathtt|texttt|mbox|dfrac|tfrac|cfrac|binom|boxed|xrightarrow|xleftarrow)\b`)
	sqrtNRe  = regexp.MustCompile(`\\sqrt\s*\[([^\]]*)\]`)
	dropRe   = regexp.MustCompile(`\\(label|tag)\{[^}]*\}|\\(nonumber|notag)\b`)
)

// plainTeX translates the LaTeX people write in Markdown into plain TeX.
func plainTeX(tex string) (string, error) {
	if forbidden.MatchString(tex) {
		return "", errors.New("uses a TeX command rdxt doesn't run")
	}
	s := dropRe.ReplaceAllString(tex, "")
	// Environments, innermost first.
	for i := 0; i < 8 && envRe.MatchString(s); i++ {
		s = envRe.ReplaceAllStringFunc(s, func(m string) string {
			p := envRe.FindStringSubmatch(m)
			env, body := p[1], strings.ReplaceAll(p[3], `\\`, `\cr `)
			switch env {
			case "pmatrix":
				return `\pmatrix{` + body + `}`
			case "bmatrix":
				return `\left[\matrix{` + body + `}\right]`
			case "Bmatrix":
				return `\left\{\matrix{` + body + `}\right\}`
			case "vmatrix":
				return `\left|\matrix{` + body + `}\right|`
			case "Vmatrix":
				return `\left\Vert\matrix{` + body + `}\right\Vert`
			case "matrix", "smallmatrix", "array":
				return `\matrix{` + body + `}`
			case "cases":
				return `\rexCases{` + body + `}`
			case "aligned", "align", "alignat", "split", "gathered", "gather", "eqnarray", "multline", "equation":
				if !strings.Contains(body, "&") && !strings.Contains(body, `\cr`) {
					return body
				}
				if !strings.Contains(body, "&") {
					return `\matrix{` + body + `}`
				}
				return `\eqalign{` + body + `}`
			}
			return body
		})
	}
	if strings.Contains(s, `\begin`) || strings.Contains(s, `\end`) {
		return "", errors.New("has an environment rdxt can't typeset")
	}
	s = sqrtNRe.ReplaceAllString(s, `\root $1 \of `)
	// Commands with arguments plain TeX doesn't have, as macros of its own.
	s = argCmdRe.ReplaceAllStringFunc(s, func(m string) string {
		switch m[1:] {
		case "text", "textrm", "mathrm", "mbox":
			return `\rexRm`
		case "operatorname":
			return `\rexOp`
		case "textbf", "mathbf", "boldsymbol", "mathbb":
			return `\rexBf`
		case "textit", "mathit":
			return `\rexIt`
		case "mathcal", "mathscr":
			return `\rexCal`
		case "mathsf", "textsf", "mathtt", "texttt":
			return `\rexTt`
		case "dfrac", "tfrac", "cfrac":
			return `\frac`
		case "binom":
			return `\rexBinom`
		case "boxed":
			return `\rexBox`
		case "xrightarrow":
			return `\rexXto`
		case "xleftarrow":
			return `\rexXgets`
		}
		return m
	})
	for from, to := range texAliases {
		s = strings.ReplaceAll(s, from, to)
	}
	return texMacros + "\n" + shortLines(s), nil
}

// shortLines breaks TeX into lines at spaces, since TeX reads at most 500
// characters a line. A line break is a space to TeX.
func shortLines(s string) string {
	var b strings.Builder
	n := 0
	for _, f := range strings.Fields(s) {
		if n > 0 && n+len(f) > 200 {
			b.WriteByte('\n')
			n = 0
		} else if n > 0 {
			b.WriteByte(' ')
			n++
		}
		b.WriteString(f)
		n += len(f)
	}
	return b.String()
}

// texMacros define, inside the formula, what plainTeX's translations use.
// They're written by rdxt, so the ban on \def above doesn't apply to them.
var texMacros = strings.Join([]string{
	`\def\rexRm#1{{\rm #1}}\def\rexOp#1{\mathop{\rm #1}\nolimits}`,
	`\def\rexBf#1{{\bf #1}}\def\rexIt#1{{\it #1}}\def\rexCal#1{{\cal #1}}\def\rexTt#1{{\tt #1}}`,
	`\def\rexBinom#1#2{{#1\choose #2}}\def\rexBox#1{#1}`,
	// LaTeX's cases: both columns in math, unlike plain TeX's \cases.
	`\def\rexCases#1{\left\{\,\vcenter{\normalbaselines\mathsurround=0pt`,
	`\ialign{$##\hfil$&\quad$##\hfil$\crcr#1\crcr}}\right.}`,
	`\def\rexXto#1{\mathrel{\mathop{\longrightarrow}\limits^{#1}}}`,
	`\def\rexXgets#1{\mathrel{\mathop{\longleftarrow}\limits^{#1}}}`,
}, "\n")

// texAliases are LaTeX names for things plain TeX spells differently.
var texAliases = map[string]string{
	`\implies`: `\Longrightarrow`, `\impliedby`: `\Longleftarrow`, `\varnothing`: `\emptyset`,
	`\lvert`: `|`, `\rvert`: `|`, `\lVert`: `\Vert`, `\rVert`: `\Vert`, `\coloneqq`: `\mathrel{:=}`,
	`\iint`: `\int\!\!\int`, `\iiint`: `\int\!\!\int\!\!\int`, `\land`: `\wedge`, `\lor`: `\vee`,
	`\lnot`: `\neg`, `\dots`: `\ldots`, `\therefore`: `\mathrel{.\,\raise1ex\hbox{.}\,.}`,
	`\middle`: ``, `\tfrac`: `\frac`,
}

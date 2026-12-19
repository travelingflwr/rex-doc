package doc

import (
	"image"
	_ "image/png"
	"os"
	"strings"
	"testing"
	"time"
)

func TestMathText(t *testing.T) {
	cases := map[string]string{
		`E = mc^2`:                       "E = mc²",
		`\alpha + \beta \le \frac{1}{2}`: "α + β ≤ ½",
		`x_{i+1} = x_i^2`:                "xᵢ₊₁ = xᵢ²",
		`\sqrt{x+1}`:                     "√(x+1)",
		`\frac{a+b}{c}`:                  "(a+b)/c",
		`\mathbb{R}^n \to \mathbb{R}`:    "ℝⁿ → ℝ",
		`\sum_{i=1}^{n} i`:               "∑ᵢ₌₁ⁿ i",
		`\begin{pmatrix} a & b \\ c & d \end{pmatrix}`: "(a b; c d)",
		`f(x) = \left( x \right)`:                      "f(x) = (x)",
		`\text{if } x > 0`:                             "if x > 0",
		`e^{i\pi}`:                                     "e^(iπ)",
	}
	for in, want := range cases {
		if got := MathText(in); got != want {
			t.Errorf("MathText(%q) = %q, want %q", in, got, want)
		}
	}
}

// Prices and other dollar signs aren't math.
func TestInlineMathParsing(t *testing.T) {
	cases := map[string]string{
		"It costs $5 and $10.":       "It costs $5 and $10.",
		"Energy $E = mc^2$ here.":    "Energy E = mc² here.",
		"US$5 or $ x$":               "US$5 or $ x$",
		"Both $a$ and $b$.":          "Both a and b.",
		`An escaped \$ sign $x$.`:    "An escaped $ sign x.",
		"Display $$x^2$$ in a line.": "Display x² in a line.",
	}
	for in, want := range cases {
		d := Render([]byte(in), 80, Options{})
		if got := strings.TrimSpace(lineText(d.Lines[0])); got != want {
			t.Errorf("%q → %q, want %q", in, got, want)
		}
	}
}

func lineText(l Line) string {
	var b strings.Builder
	for _, s := range l.Spans {
		b.WriteString(s.Text)
	}
	return b.String()
}

func TestMathBlocks(t *testing.T) {
	for _, src := range []string{
		"$$\n\\int_0^1 x\\,dx\n$$\n",
		"$$ \\int_0^1 x\\,dx $$\n",
		"```math\n\\int_0^1 x\\,dx\n```\n",
		"Text before\n$$\n\\int_0^1 x\\,dx\n$$\nafter.\n",
	} {
		d := Render([]byte(src), 80, Options{})
		var all string
		for _, l := range d.Lines {
			all += lineText(l) + "\n"
		}
		if !strings.Contains(all, "∫₀¹ x dx") || strings.Contains(all, "$$") {
			t.Errorf("%q rendered as\n%s", src, all)
		}
	}
}

func TestPlainTeX(t *testing.T) {
	if _, err := plainTeX(`\input{/etc/passwd}`); err == nil {
		t.Error(`\input should be refused`)
	}
	if _, err := plainTeX(`\def\a{\a}\a`); err == nil {
		t.Error(`\def should be refused`)
	}
	got, err := plainTeX(`\begin{bmatrix} 1 & 2 \\ 3 & 4 \end{bmatrix}`)
	if err != nil || !strings.Contains(got, `\left[\matrix{ 1 & 2 \cr 3 & 4 }\right]`) {
		t.Errorf("bmatrix: %q, %v", got, err)
	}
}

// In Rex, display math becomes a picture: text first, then, once TeX has
// drawn it in the background, image cells sized to the picture.
func TestDisplayMathPicture(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("HOME", cache)
	src := []byte("$$\n\\int_0^\\infty e^{-x^2}\\,dx = \\frac{\\sqrt{\\pi}}{2}\n$$\n\n" +
		"$$\\begin{pmatrix} a & b \\\\ c & d \\end{pmatrix}$$\n\n" +
		"$$\\mathbb{R}^n \\xrightarrow{f} \\text{the reals}$$\n")
	opts := Options{Images: true, CellW: 8, CellH: 16, ScreenRows: 40}
	before := DiagramsReady.Load()
	d := Render(src, 80, opts)
	if len(d.Figures) != 0 {
		t.Fatalf("figures before TeX ran: %d", len(d.Figures))
	}
	deadline := time.Now().Add(20 * time.Second)
	for DiagramsReady.Load() < before+3 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	d = Render(src, 80, opts)
	if len(d.Figures) != 3 {
		for _, l := range d.Lines {
			t.Log(lineText(l))
		}
		t.Fatalf("figures after TeX ran: %d", len(d.Figures))
	}
	for _, f := range d.Figures {
		fh, err := os.Open(f.Path)
		if err != nil {
			t.Fatal(err)
		}
		cfg, _, err := image.DecodeConfig(fh)
		fh.Close()
		if err != nil || cfg.Width != f.Cols*16 || cfg.Height != f.Rows*32 {
			t.Errorf("%s: %dx%d px for %dx%d cells (%v)", f.Path, cfg.Width, cfg.Height, f.Cols, f.Rows, err)
		}
		if f.Rows < 2 || f.Rows > 6 {
			t.Errorf("%d rows tall", f.Rows)
		}
	}
}

package doc

import (
	"bytes"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// Math: $…$ inside a sentence, and $$…$$ (or a ```math block) on its own.
// Display math is typeset by TeX and drawn as a picture in Rex; inline math,
// and display math anywhere pictures can't go, is shown as Unicode text.

// MathInline is $…$ (or $$…$$) inside a paragraph.
type MathInline struct {
	ast.BaseInline
	Value []byte
	Start int // source offset of the opening $
}

var KindMathInline = ast.NewNodeKind("MathInline")

func (n *MathInline) Kind() ast.NodeKind { return KindMathInline }
func (n *MathInline) Dump(src []byte, level int) {
	ast.DumpHelper(n, src, level, map[string]string{"Value": string(n.Value)}, nil)
}

// MathBlock is $$…$$ on lines of its own.
type MathBlock struct {
	ast.BaseBlock
	oneLine bool // $$ x $$ on a single line: closed as soon as it opens
}

var KindMathBlock = ast.NewNodeKind("MathBlock")

func (n *MathBlock) Kind() ast.NodeKind { return KindMathBlock }
func (n *MathBlock) IsRaw() bool        { return true }
func (n *MathBlock) Dump(src []byte, level int) {
	ast.DumpHelper(n, src, level, nil, nil)
}

// Value is the block's TeX.
func (n *MathBlock) Value(src []byte) string {
	var b strings.Builder
	for i := 0; i < n.Lines().Len(); i++ {
		seg := n.Lines().At(i)
		b.Write(seg.Value(src))
		b.WriteByte('\n')
	}
	return strings.TrimSpace(b.String())
}

type mathExt struct{}

// mathExtension adds $…$ and $$…$$ to goldmark.
var mathExtension goldmark.Extender = mathExt{}

func (mathExt) Extend(m goldmark.Markdown) {
	m.Parser().AddOptions(
		parser.WithBlockParsers(util.Prioritized(mathBlockParser{}, 150)),
		parser.WithInlineParsers(util.Prioritized(mathInlineParser{}, 150)),
	)
}

type mathBlockParser struct{}

func (mathBlockParser) Trigger() []byte { return []byte{'$'} }

func (mathBlockParser) Open(parent ast.Node, reader text.Reader, pc parser.Context) (ast.Node, parser.State) {
	line, seg := reader.PeekLine()
	pos := pc.BlockOffset()
	if pos < 0 || !bytes.HasPrefix(line[pos:], []byte("$$")) {
		return nil, parser.NoChildren
	}
	node := &MathBlock{}
	rest := line[pos+2:]
	start := seg.Start + pos + 2
	body := bytes.TrimRight(rest, " \t\r\n")
	// $$ x $$ on one line.
	if bytes.HasSuffix(body, []byte("$$")) {
		inner := body[:len(body)-2]
		if len(bytes.TrimSpace(inner)) == 0 {
			return nil, parser.NoChildren
		}
		node.Lines().Append(text.NewSegment(start, start+len(inner)))
		node.oneLine = true
		reader.AdvanceToEOL()
		return node, parser.NoChildren
	}
	if len(bytes.TrimSpace(rest)) > 0 {
		node.Lines().Append(text.NewSegment(start, start+len(body)))
	}
	reader.AdvanceToEOL()
	return node, parser.NoChildren
}

func (mathBlockParser) Continue(node ast.Node, reader text.Reader, pc parser.Context) parser.State {
	if node.(*MathBlock).oneLine {
		return parser.Close
	}
	line, seg := reader.PeekLine()
	if line == nil {
		return parser.Close
	}
	body := bytes.TrimRight(line, " \t\r\n")
	if i := bytes.Index(body, []byte("$$")); i >= 0 && len(bytes.TrimSpace(body[i+2:])) == 0 {
		if len(bytes.TrimSpace(body[:i])) > 0 {
			node.Lines().Append(text.NewSegment(seg.Start, seg.Start+i))
		}
		reader.AdvanceToEOL()
		return parser.Close
	}
	node.Lines().Append(text.NewSegment(seg.Start, seg.Start+len(body)))
	reader.AdvanceToEOL()
	return parser.Continue | parser.NoChildren
}

func (mathBlockParser) Close(node ast.Node, reader text.Reader, pc parser.Context) {}
func (mathBlockParser) CanInterruptParagraph() bool                                { return true }
func (mathBlockParser) CanAcceptIndentedLine() bool                                { return false }

type mathInlineParser struct{}

func (mathInlineParser) Trigger() []byte { return []byte{'$'} }

// Parse reads $…$ the way Pandoc does, so prices aren't math: the opening $
// has no space after it, the closing $ no space before it and no digit
// after it. $$…$$ works inside a sentence too.
func (mathInlineParser) Parse(parent ast.Node, block text.Reader, pc parser.Context) ast.Node {
	line, seg := block.PeekLine()
	if len(line) < 3 {
		return nil
	}
	if prev := block.PrecendingCharacter(); prev == '$' || unicode.IsLetter(prev) || unicode.IsDigit(prev) {
		return nil
	}
	if line[1] == '$' {
		end := bytes.Index(line[2:], []byte("$$"))
		if end <= 0 {
			return nil
		}
		val := line[2 : 2+end]
		if len(bytes.TrimSpace(val)) == 0 {
			return nil
		}
		block.Advance(2 + end + 2)
		return &MathInline{Value: append([]byte(nil), val...), Start: seg.Start}
	}
	if line[1] == ' ' || line[1] == '\t' {
		return nil
	}
	for j := 1; j < len(line); j++ {
		switch line[j] {
		case '\\':
			j++ // \$ inside math is a dollar sign
		case '$':
			if line[j-1] == ' ' || line[j-1] == '\t' {
				continue
			}
			if j+1 < len(line) && line[j+1] >= '0' && line[j+1] <= '9' {
				continue
			}
			if j == 1 {
				return nil
			}
			block.Advance(j + 1)
			return &MathInline{Value: append([]byte(nil), line[1:j]...), Start: seg.Start}
		case '\n':
			return nil
		}
	}
	return nil
}

// mathStyle is how math looks as text.
var mathStyle = Style{FG: Default, BG: Default, Italic: true, Link: -1}

// displayMath lays out display math: a TeX picture in Rex, centered text
// elsewhere.
func (l *layout) displayMath(tex string, src int, first, rest []Span) {
	if l.opts.Images && l.mathPicture(tex, src, first, rest) {
		return
	}
	avail := l.avail(rest)
	p := first
	for _, line := range strings.Split(MathText(tex), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		pad := Span{Text: spaces((avail - textWidth(line)) / 2), Style: Plain, Src: -1}
		spans := append(clone(p), pad)
		l.emit(wrap([]Span{{Text: line, Style: mathStyle, Src: src}}, l.width, spans, append(clone(rest), pad), src)...)
		p = rest
	}
	if why := mathFailed(tex); why != "" {
		note := Style{FG: BrightBlack, BG: Default, Italic: true, Link: -1}
		l.emit(Line{Spans: append(clone(rest), Span{Text: "math · shown as text: " + why, Style: note, Src: src}), Src: src})
	}
}

// MathText is TeX as readable Unicode text: α ≤ ½, x², √(x+1).
func MathText(tex string) string {
	t := &texText{s: tex}
	out := t.run(false)
	// Collapse runs of spaces on each line.
	lines := strings.Split(out, "\n")
	for i, ln := range lines {
		lines[i] = strings.Join(strings.Fields(ln), " ")
	}
	out = strings.TrimSpace(strings.Join(lines, "\n"))
	return strings.NewReplacer("( ", "(", " )", ")", "[ ", "[", " ]", "]", " ;", ";").Replace(out)
}

type texText struct {
	s      string
	i      int
	matrix int // inside how many matrices: \\ separates rows with ;
}

func (t *texText) run(stopAtBrace bool) string {
	var b strings.Builder
	for t.i < len(t.s) {
		c := t.s[t.i]
		switch {
		case c == '}' && stopAtBrace:
			t.i++
			return b.String()
		case c == '{':
			t.i++
			b.WriteString(t.run(true))
		case c == '}':
			t.i++
		case c == '^' || c == '_':
			t.i++
			arg := t.arg()
			b.WriteString(script(arg, c == '^'))
		case c == '&':
			t.i++
			b.WriteString("  ")
		case c == '~':
			t.i++
			b.WriteByte(' ')
		case c == '\\':
			b.WriteString(t.command())
		case c == '\n' || c == '\t' || c == '\r':
			t.i++
			b.WriteByte(' ')
		default:
			r, n := utf8.DecodeRuneInString(t.s[t.i:])
			t.i += n
			b.WriteRune(r)
		}
	}
	return b.String()
}

// arg reads one argument: a {group}, a \command or one character.
func (t *texText) arg() string {
	for t.i < len(t.s) && t.s[t.i] == ' ' {
		t.i++
	}
	if t.i >= len(t.s) {
		return ""
	}
	switch t.s[t.i] {
	case '{':
		t.i++
		return t.run(true)
	case '\\':
		return t.command()
	}
	r, n := utf8.DecodeRuneInString(t.s[t.i:])
	t.i += n
	return string(r)
}

// rawArg reads a {group} without interpreting it.
func (t *texText) rawArg() string {
	for t.i < len(t.s) && t.s[t.i] == ' ' {
		t.i++
	}
	if t.i >= len(t.s) || t.s[t.i] != '{' {
		return t.arg()
	}
	depth := 0
	start := t.i + 1
	for ; t.i < len(t.s); t.i++ {
		switch t.s[t.i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				t.i++
				return t.s[start : t.i-1]
			}
		}
	}
	return t.s[start:]
}

func (t *texText) command() string {
	t.i++ // the backslash
	if t.i >= len(t.s) {
		return ""
	}
	start := t.i
	if !isLetter(t.s[t.i]) {
		t.i++
		switch c := t.s[start]; c {
		case ',', ':', ';', ' ':
			return " "
		case '!':
			return ""
		case '\\':
			if t.matrix > 0 {
				return "; "
			}
			return "\n"
		default:
			return string(c) // \{ \} \$ \% \_ \#
		}
	}
	for t.i < len(t.s) && isLetter(t.s[t.i]) {
		t.i++
	}
	name := t.s[start:t.i]
	switch name {
	case "frac", "dfrac", "tfrac", "cfrac":
		num, den := t.arg(), t.arg()
		if v, ok := vulgar[num+"/"+den]; ok {
			return v
		}
		return group(num) + "/" + group(den)
	case "binom":
		n, k := t.arg(), t.arg()
		return "C(" + n + ", " + k + ")"
	case "sqrt":
		idx := ""
		if t.i < len(t.s) && t.s[t.i] == '[' {
			end := strings.IndexByte(t.s[t.i:], ']')
			if end > 0 {
				idx = t.s[t.i+1 : t.i+end]
				t.i += end + 1
			}
		}
		x := t.arg()
		root := "√"
		switch idx {
		case "3":
			root = "∛"
		case "4":
			root = "∜"
		case "":
		default:
			root = script(idx, true) + "√"
		}
		return root + group(x)
	case "text", "textrm", "textit", "textbf", "mathrm", "mathit", "mathsf", "mathtt", "operatorname", "mbox", "hbox":
		return " " + t.rawArgText() + " "
	case "mathbf", "boldsymbol", "bm":
		return t.arg()
	case "mathbb":
		return mapLetters(t.arg(), doubleStruck)
	case "mathcal", "mathscr":
		return mapLetters(t.arg(), script_)
	case "left", "right", "big", "Big", "bigg", "Bigg", "bigl", "bigr", "Bigl", "Bigr", "middle":
		if t.i < len(t.s) && t.s[t.i] == '.' {
			t.i++
		}
		return ""
	case "begin":
		env := strings.TrimSuffix(t.rawArg(), "*")
		if strings.HasSuffix(env, "matrix") || env == "array" {
			t.matrix++
		}
		switch env {
		case "pmatrix":
			return "("
		case "bmatrix":
			return "["
		case "vmatrix":
			return "|"
		case "Bmatrix", "cases":
			return "{ "
		case "array":
			t.rawArg() // column spec
		}
		return ""
	case "end":
		env := strings.TrimSuffix(t.rawArg(), "*")
		if (strings.HasSuffix(env, "matrix") || env == "array") && t.matrix > 0 {
			t.matrix--
		}
		switch env {
		case "pmatrix":
			return ")"
		case "bmatrix":
			return "]"
		case "vmatrix":
			return "|"
		case "Bmatrix":
			return " }"
		}
		return ""
	case "hat", "widehat":
		return combine(t.arg(), '\u0302')
	case "bar", "overline":
		return combine(t.arg(), '\u0305')
	case "vec":
		return combine(t.arg(), '\u20D7')
	case "dot":
		return combine(t.arg(), '\u0307')
	case "ddot":
		return combine(t.arg(), '\u0308')
	case "tilde", "widetilde":
		return combine(t.arg(), '\u0303')
	case "label", "tag":
		t.rawArg()
		return ""
	case "nonumber", "notag", "displaystyle", "textstyle", "limits", "nolimits":
		return ""
	}
	if s, ok := texSymbols[name]; ok {
		return s
	}
	return name // \sin, \log and unknown commands read as their names
}

// rawArgText is a {group}'s text with TeX's escapes undone.
func (t *texText) rawArgText() string {
	inner := &texText{s: t.rawArg()}
	return inner.run(false)
}

func isLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

// group puts parentheses around anything longer than one symbol.
func group(s string) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= 1 || isNumber(s) {
		return s
	}
	return "(" + s + ")"
}

func isNumber(s string) bool {
	for _, r := range s {
		if !unicode.IsDigit(r) && r != '.' {
			return false
		}
	}
	return s != ""
}

func combine(s string, mark rune) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) == 1 {
		return s + string(mark)
	}
	return s
}

const (
	supFrom = "0123456789+-=()abcdefghijklmnoprstuvwxyzABDEGHIJKLMNOPRTUVW"
	supTo   = "⁰¹²³⁴⁵⁶⁷⁸⁹⁺⁻⁼⁽⁾ᵃᵇᶜᵈᵉᶠᵍʰⁱʲᵏˡᵐⁿᵒᵖʳˢᵗᵘᵛʷˣʸᶻᴬᴮᴰᴱᴳᴴᴵᴶᴷᴸᴹᴺᴼᴾᴿᵀᵁⱽᵂ"
	subFrom = "0123456789+-=()aehijklmnoprstuvx"
	subTo   = "₀₁₂₃₄₅₆₇₈₉₊₋₌₍₎ₐₑₕᵢⱼₖₗₘₙₒₚᵣₛₜᵤᵥₓ"
)

var supMap, subMap = pairMap(supFrom, supTo), pairMap(subFrom, subTo)

func pairMap(from, to string) map[rune]rune {
	m := map[rune]rune{}
	t := []rune(to)
	for i, r := range []rune(from) {
		m[r] = t[i]
	}
	m['−'] = m['-']
	m['′'] = '′'
	for _, r := range to { // already raised or lowered
		m[r] = r
	}
	return m
}

// script writes s raised or lowered, with Unicode superscripts or
// subscripts when every character has one, and ^(…) or _(…) otherwise.
func script(s string, up bool) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	m := subMap
	if up {
		m = supMap
	}
	var b strings.Builder
	for _, r := range s {
		if r == ' ' {
			continue
		}
		c, ok := m[r]
		if !ok {
			mark := "_"
			if up {
				mark = "^"
			}
			if utf8.RuneCountInString(s) == 1 || s == "′" {
				if s == "′" {
					return s
				}
				return mark + s
			}
			return mark + "(" + s + ")"
		}
		b.WriteRune(c)
	}
	return b.String()
}

var vulgar = map[string]string{
	"1/2": "½", "1/3": "⅓", "2/3": "⅔", "1/4": "¼", "3/4": "¾", "1/5": "⅕",
	"1/6": "⅙", "1/8": "⅛", "3/8": "⅜", "5/8": "⅝", "7/8": "⅞",
}

var doubleStruck = map[rune]rune{'C': 'ℂ', 'H': 'ℍ', 'N': 'ℕ', 'P': 'ℙ', 'Q': 'ℚ', 'R': 'ℝ', 'Z': 'ℤ'}
var script_ = map[rune]rune{'B': 'ℬ', 'E': 'ℰ', 'F': 'ℱ', 'H': 'ℋ', 'I': 'ℐ', 'L': 'ℒ', 'M': 'ℳ', 'R': 'ℛ'}

func mapLetters(s string, m map[rune]rune) string {
	var b strings.Builder
	for _, r := range s {
		if c, ok := m[r]; ok {
			b.WriteRune(c)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

var texSymbols = map[string]string{
	// Greek
	"alpha": "α", "beta": "β", "gamma": "γ", "delta": "δ", "epsilon": "ϵ", "varepsilon": "ε",
	"zeta": "ζ", "eta": "η", "theta": "θ", "vartheta": "ϑ", "iota": "ι", "kappa": "κ",
	"lambda": "λ", "mu": "μ", "nu": "ν", "xi": "ξ", "pi": "π", "varpi": "ϖ", "rho": "ρ",
	"varrho": "ϱ", "sigma": "σ", "varsigma": "ς", "tau": "τ", "upsilon": "υ", "phi": "ϕ",
	"varphi": "φ", "chi": "χ", "psi": "ψ", "omega": "ω",
	"Gamma": "Γ", "Delta": "Δ", "Theta": "Θ", "Lambda": "Λ", "Xi": "Ξ", "Pi": "Π",
	"Sigma": "Σ", "Upsilon": "Υ", "Phi": "Φ", "Psi": "Ψ", "Omega": "Ω",
	// Operators
	"sum": "∑", "prod": "∏", "coprod": "∐", "int": "∫", "iint": "∬", "iiint": "∭", "oint": "∮",
	"bigcup": "⋃", "bigcap": "⋂", "bigoplus": "⨁", "bigotimes": "⨂",
	"pm": "±", "mp": "∓", "times": "×", "div": "÷", "cdot": "·", "ast": "∗", "star": "⋆",
	"circ": "∘", "bullet": "•", "oplus": "⊕", "ominus": "⊖", "otimes": "⊗", "odot": "⊙",
	"cup": "∪", "cap": "∩", "setminus": "∖", "wedge": "∧", "land": "∧", "vee": "∨", "lor": "∨",
	"neg": "¬", "lnot": "¬", "nabla": "∇", "partial": "∂",
	// Relations
	"le": "≤", "leq": "≤", "ge": "≥", "geq": "≥", "ne": "≠", "neq": "≠", "approx": "≈",
	"equiv": "≡", "sim": "∼", "simeq": "≃", "cong": "≅", "propto": "∝", "ll": "≪", "gg": "≫",
	"in": "∈", "notin": "∉", "ni": "∋", "subset": "⊂", "supset": "⊃", "subseteq": "⊆",
	"supseteq": "⊇", "perp": "⊥", "parallel": "∥", "mid": "∣", "models": "⊨", "vdash": "⊢",
	"prec": "≺", "succ": "≻", "lesssim": "≲", "gtrsim": "≳", "coloneqq": "≔", "doteq": "≐",
	// Arrows
	"to": "→", "rightarrow": "→", "leftarrow": "←", "gets": "←", "leftrightarrow": "↔",
	"Rightarrow": "⇒", "Leftarrow": "⇐", "Leftrightarrow": "⇔", "implies": "⟹", "impliedby": "⟸",
	"iff": "⟺", "mapsto": "↦", "longrightarrow": "⟶", "longleftarrow": "⟵", "uparrow": "↑",
	"downarrow": "↓", "hookrightarrow": "↪", "xrightarrow": "→", "rightleftharpoons": "⇌",
	// Misc
	"infty": "∞", "forall": "∀", "exists": "∃", "nexists": "∄", "emptyset": "∅", "varnothing": "∅",
	"aleph": "ℵ", "hbar": "ℏ", "ell": "ℓ", "Re": "ℜ", "Im": "ℑ", "wp": "℘", "angle": "∠",
	"triangle": "△", "square": "□", "therefore": "∴", "because": "∵", "top": "⊤", "bot": "⊥",
	"prime": "′", "degree": "°", "dagger": "†", "ldots": "…", "cdots": "⋯", "vdots": "⋮",
	"ddots": "⋱", "dots": "…", "langle": "⟨", "rangle": "⟩", "lceil": "⌈", "rceil": "⌉",
	"lfloor": "⌊", "rfloor": "⌋", "lvert": "|", "rvert": "|", "vert": "|", "Vert": "‖",
	"lVert": "‖", "rVert": "‖", "|": "‖", "quad": "  ", "qquad": "    ", "colon": ":",
	"lbrace": "{", "rbrace": "}", "checkmark": "✓",
}

// looksLikeMath tells a ```tex block holding a formula from one holding a
// TeX document, which stays code.
func looksLikeMath(src string) bool {
	return !strings.Contains(src, `\documentclass`) && !strings.Contains(src, `\usepackage`) &&
		!strings.Contains(src, `\section`) && strings.Count(src, "\n") < 20
}

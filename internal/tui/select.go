package tui

import (
	"encoding/base64"
	"fmt"
	"strings"

	"github.com/mattn/go-runewidth"

	"github.com/travelingflwr/rex-doc/internal/doc"
)

// Mouse reporting: clicks, drags (?1002) and the wheel, SGR-encoded.
const (
	mouseOn  = "\x1b[?1000h\x1b[?1002h\x1b[?1006h"
	mouseOff = "\x1b[?1006l\x1b[?1002l\x1b[?1000l"
)

// textPos is a place in the laid-out document: a line and a byte offset
// into that line's text (see doc.Line.Text).
type textPos struct{ line, off int }

func (a textPos) before(b textPos) bool {
	return a.line < b.line || (a.line == b.line && a.off < b.off)
}

// textSel is a text selection made by dragging in View mode. rdxt has the
// mouse, so it selects and copies text itself instead of the terminal.
type textSel struct {
	// anchor is where the press was; anchorEnd is just past the character
	// pressed on, so it's included when dragging back over it.
	anchor, anchorEnd, head textPos
	// px, py is the cell pressed on (py in document lines).
	px, py int
	// dragging is true once the mouse has moved off the anchor.
	dragging bool
	// down is true while the button is held.
	down bool
}

func (s *textSel) ordered() (textPos, textPos) {
	if s.head.before(s.anchor) {
		return s.head, s.anchorEnd
	}
	return s.anchor, s.head
}

// posAt maps a screen cell in the reading area to a place in the text.
func (v *viewer) posAt(x, y int) textPos {
	if len(v.doc.Lines) == 0 {
		return textPos{}
	}
	i := min(max(v.top+y, 0), len(v.doc.Lines)-1)
	text := v.doc.Lines[i].Text()
	col := x - v.doc.Margin
	if col <= 0 {
		return textPos{i, 0}
	}
	w := 0
	for off, r := range text {
		rw := runewidth.RuneWidth(r)
		// A cell belongs to the character drawn in it; past its middle,
		// the selection includes it.
		if w+rw > col {
			return textPos{i, off}
		}
		w += rw
	}
	return textPos{i, len(text)}
}

// selPress starts a possible selection at a press in the reading area.
func (v *viewer) selPress(x, y int) {
	p := v.posAt(x, y)
	v.tsel = &textSel{anchor: p, anchorEnd: v.posAt(x+1, y), head: p, px: x, py: v.top + y, down: true}
}

// selDrag extends the selection while the button is held, scrolling when the
// pointer goes above or below the text.
func (v *viewer) selDrag(x, y int) {
	s := v.tsel
	if s == nil || !s.down {
		return
	}
	switch {
	case y < 0:
		v.scroll(-1)
		y = 0
	case y >= v.rows():
		v.scroll(1)
		y = v.rows() - 1
	}
	// A press that wobbles within its own cell is still a click.
	if x == s.px && v.top+y == s.py {
		return
	}
	s.dragging = true
	// Include the character under the pointer, whichever way the drag goes.
	if h := v.posAt(x, y); h.before(s.anchor) {
		s.head = h
	} else {
		s.head = v.posAt(x+1, y)
	}
}

// selRelease ends a drag. It reports whether the release finished a
// selection (and so isn't a click).
func (v *viewer) selRelease() bool {
	s := v.tsel
	if s == nil || !s.down {
		return false
	}
	s.down = false
	if !s.dragging {
		v.tsel = nil
		return false
	}
	text := v.selectedText()
	if text == "" {
		v.tsel = nil
		return true
	}
	v.copyText(text)
	n := len([]rune(text))
	v.setFlash(fmt.Sprintf("copied %d character%s", n, map[bool]string{true: "", false: "s"}[n == 1]))
	return true
}

// selectedText is the selection as plain text, one line per row, without
// images and trailing spaces.
func (v *viewer) selectedText() string {
	if v.tsel == nil || v.doc == nil {
		return ""
	}
	a, b := v.tsel.ordered()
	var rows []string
	for i := a.line; i <= b.line && i < len(v.doc.Lines); i++ {
		start, end := 0, 1<<30
		if i == a.line {
			start = a.off
		}
		if i == b.line {
			end = b.off
		}
		var row strings.Builder
		off := 0
		for _, sp := range v.doc.Lines[i].Spans {
			lo, hi := max(start-off, 0), min(end-off, len(sp.Text))
			if sp.Style.Image == 0 && lo < hi {
				row.WriteString(sp.Text[lo:hi])
			}
			off += len(sp.Text)
		}
		rows = append(rows, strings.TrimRight(doc.Safe(row.String()), " "))
	}
	return strings.Trim(strings.Join(rows, "\n"), "\n")
}

// selOverlays highlights the selection on the lines in view.
func (v *viewer) selOverlays(out map[int][]doc.Overlay) {
	if v.tsel == nil || !v.tsel.dragging {
		return
	}
	a, b := v.tsel.ordered()
	for i := max(a.line, v.top); i <= b.line && i < v.top+v.rows() && i < len(v.doc.Lines); i++ {
		start, end := 0, len(v.doc.Lines[i].Text())
		if i == a.line {
			start = a.off
		}
		if i == b.line {
			end = b.off
		}
		if start >= end {
			continue
		}
		out[i] = append(out[i], doc.Overlay{Start: start, End: end, Restyle: func(s doc.Style) doc.Style {
			s.FG, s.BG, s.Dim = doc.Black, doc.Cyan, false
			return s
		}})
	}
}

// copyText puts text on the clipboard with OSC 52, which Rex (and most
// terminals) pass to the system clipboard, over SSH too.
func (v *viewer) copyText(text string) {
	v.write("\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte(text)) + "\x07")
}

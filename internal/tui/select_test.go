package tui

import (
	"encoding/base64"
	"os"
	"strings"
	"testing"

	"github.com/travelingflwr/rex-doc/internal/doc"
)

func selViewer(t *testing.T, src string) (*viewer, *os.File) {
	t.Helper()
	out, err := os.CreateTemp(t.TempDir(), "out")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { out.Close() })
	v := &viewer{width: 60, height: 20, path: "x.md", sel: -1, out: out}
	v.doc = doc.Render([]byte(src), v.width, doc.Options{})
	return v, out
}

// lineOf finds the screen row (below the bar) and column where text starts.
func lineOf(t *testing.T, v *viewer, text string) (x, y int) {
	t.Helper()
	for i, l := range v.doc.Lines {
		if j := strings.Index(l.Text(), text); j >= 0 {
			return v.doc.Margin + len([]rune(l.Text()[:j])), i - v.top + v.topH()
		}
	}
	t.Fatalf("%q not in document", text)
	return
}

func sgr(btn, x, y int, press bool) string {
	end := "m"
	if press {
		end = "M"
	}
	return "\x1b[<" + itoa(btn) + ";" + itoa(x+1) + ";" + itoa(y+1) + end
}


func copied(t *testing.T, out *os.File) string {
	t.Helper()
	b, _ := os.ReadFile(out.Name())
	s := string(b)
	i := strings.LastIndex(s, "\x1b]52;c;")
	if i < 0 {
		return ""
	}
	enc := s[i+len("\x1b]52;c;"):]
	enc = enc[:strings.Index(enc, "\x07")]
	dec, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		t.Fatal(err)
	}
	return string(dec)
}

func TestDragCopiesText(t *testing.T) {
	v, out := selViewer(t, "# Title\n\nHello brave new world.\n\nSecond paragraph here.\n")
	x, y := lineOf(t, v, "brave")
	x2, y2 := lineOf(t, v, "paragraph")
	v.input([]byte(sgr(0, x, y, true) + sgr(32, x+3, y, true) + sgr(32, x2+8, y2, true) + sgr(0, x2+8, y2, false)))
	want := "brave new world.\n\nSecond paragraph"
	if got := copied(t, out); got != want {
		t.Fatalf("copied %q, want %q", got, want)
	}
	if !strings.HasPrefix(v.flash, "copied") {
		t.Fatalf("flash = %q", v.flash)
	}
}

func TestDragBackwardIncludesPressedCharacter(t *testing.T) {
	v, out := selViewer(t, "Hello brave world.\n")
	x, y := lineOf(t, v, "world")
	v.input([]byte(sgr(0, x+4, y, true) + sgr(32, x, y, true) + sgr(0, x, y, false)))
	if got := copied(t, out); got != "world" {
		t.Fatalf("copied %q, want %q", got, "world")
	}
}

func TestClickStillFollowsLinks(t *testing.T) {
	v, out := selViewer(t, "See [the anchor](#end).\n\n## End\n")
	x, y := lineOf(t, v, "the anchor")
	v.input([]byte(sgr(0, x+2, y, true) + sgr(32, x+2, y, true) + sgr(0, x+2, y, false)))
	if got := copied(t, out); got != "" {
		t.Fatalf("a click copied %q", got)
	}
	if v.tsel != nil {
		t.Fatalf("a click left a selection")
	}
	if len(v.back) == 0 {
		t.Fatalf("the click didn't follow the link")
	}
}

func TestEscClearsSelectionFirst(t *testing.T) {
	v, _ := selViewer(t, "Hello brave world.\n")
	v.floating = true
	x, y := lineOf(t, v, "brave")
	v.input([]byte(sgr(0, x, y, true) + sgr(32, x+4, y, true) + sgr(0, x+4, y, false)))
	if v.key("esc") {
		t.Fatalf("Esc closed the window instead of clearing the selection")
	}
	if v.tsel != nil {
		t.Fatalf("Esc didn't clear the selection")
	}
}

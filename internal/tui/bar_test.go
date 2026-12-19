package tui

import (
	"strings"
	"testing"
)

// The top bar must never be wider than the pane: a wrapped row pushes the
// whole screen up and hides the bar (issue #6, rdxt on an iPhone).
func TestBarFitsEveryWidth(t *testing.T) {
	t.Setenv("REX_BLOCK", "block:test")
	for _, floating := range []bool{false, true} {
		for w := 12; w <= 140; w++ {
			v := &viewer{width: w, height: 20, path: "a-rather-long-document-name.md", rich: true, floating: floating}
			v.back = []place{{path: "first.md"}, {path: "second.md"}}
			lines, hits := v.bar()
			for i, line := range lines {
				if got := visibleWidth(line); got > w {
					t.Errorf("width %d floating %v: row %d is %d columns", w, floating, i, got)
				}
			}
			for _, h := range hits {
				if h.x1 > w {
					t.Errorf("width %d floating %v: %s target ends at column %d", w, floating, h.action, h.x1)
				}
			}
		}
	}
}

// What a phone keeps: Back, the mode, Outline and Search.
func TestBarKeepsTouchControls(t *testing.T) {
	t.Setenv("REX_BLOCK", "block:test")
	for _, w := range []int{30, 40, 45, 52} {
		v := &viewer{width: w, height: 20, path: "README.md", rich: true}
		_, hits := v.bar()
		var got []string
		for _, h := range hits {
			got = append(got, h.action)
		}
		have := strings.Join(got, " ")
		for _, want := range []string{"back", "mode", "outline", "search"} {
			if !strings.Contains(have, want) {
				t.Errorf("width %d: missing %s in %q", w, want, have)
			}
		}
	}
	// A wide pane keeps everything.
	v := &viewer{width: 100, height: 20, path: "README.md", rich: true}
	_, hits := v.bar()
	if len(hits) != 7 {
		t.Errorf("width 100: %d targets, want 7", len(hits))
	}
}

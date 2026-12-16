package rex

// Opening in the place of a pane: rdxt takes a pane's place in its window,
// and the pane leaves the window but keeps running (an agent keeps working).
// When rdxt quits, it puts the pane back. Rex closes a pane whose program
// exits, but leaves a pane taken out of the window out, so rdxt must.

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
)

const shellFlavor = "com.superlogical.terminal.shell"

// call runs a Rex API method in the session that holds block.
func call(block, method string, args map[string]any, res any) error {
	body, _ := json.Marshal(args)
	out, err := exec.Command(Bin(), "api", "call", "-s", block, method, string(body)).CombinedOutput()
	if err != nil {
		if len(out) > 0 {
			return errors.New(string(out))
		}
		return err
	}
	if res != nil {
		return json.Unmarshal(out, res)
	}
	return nil
}

// placement is "placed" or "detached", or "" when Rex has no such block.
func placement(block string) string {
	if block == "" {
		return ""
	}
	var res struct {
		Block struct {
			Placement string `json:"placement"`
		} `json:"block"`
	}
	if call(block, "session.describe_block", map[string]any{"block_id": block}, &res) != nil {
		return ""
	}
	return res.Block.Placement
}

func sessionOf(block string) (string, error) {
	var res struct {
		SessionID string `json:"session_id"`
	}
	err := call(block, "session.view", map[string]any{}, &res)
	if err == nil && res.SessionID == "" {
		err = errors.New("Rex named no session")
	}
	return res.SessionID, err
}

// putAfter places block, which may be out of the window, right of anchor.
func putAfter(block, anchor string) error {
	s, err := sessionOf(anchor)
	if err != nil {
		return err
	}
	return call(anchor, "session.move_block", map[string]any{
		"session_id": s, "block_id": block, "anchor_block_id": anchor, "side": "after",
	}, nil)
}

// OpenInPlaceOf runs `self --back-to pane args...` in a new pane that takes
// pane's place, takes pane out of the window, and focuses the new pane.
func OpenInPlaceOf(pane, self string, args []string, dir, label string) error {
	if placement(pane) != "placed" {
		return errors.New("that pane isn't in a window: " + pane)
	}
	s, err := sessionOf(pane)
	if err != nil {
		return err
	}
	opts := map[string]any{"command": append([]string{self, "--back-to", pane}, args...)}
	if dir != "" {
		opts["cwd"] = dir
	}
	var res struct {
		BlockID string `json:"block_id"`
	}
	if err := call(pane, "session.new_block", map[string]any{
		"session_id": s, "flavor": shellFlavor, "label": label, "options": opts,
	}, &res); err != nil {
		return err
	}
	closeNew := func() {
		call(pane, "block.close", map[string]any{"session_id": s, "block_id": res.BlockID}, nil)
	}
	if err := putAfter(res.BlockID, pane); err != nil {
		closeNew()
		return err
	}
	if err := call(pane, "session.detach_block", map[string]any{"session_id": s, "block_id": pane}, nil); err != nil {
		closeNew()
		return err
	}
	quiet("focus", res.BlockID)
	return nil
}

// Restore puts pane back in the window if rdxt took it out: beside this pane
// while it is in the window, or else beside the focused one.
func Restore(pane string) {
	if placement(pane) != "detached" {
		return
	}
	anchor := os.Getenv("REX_BLOCK")
	if placement(anchor) != "placed" {
		anchor = focused(pane)
	}
	if anchor != "" && putAfter(pane, anchor) == nil {
		quiet("focus", pane)
	}
}

// RestoreOnSignal puts pane back if the pane rdxt runs in closes under it.
func RestoreOnSignal(pane string) {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGHUP, syscall.SIGTERM)
	go func() {
		<-sig
		Restore(pane)
		os.Exit(0)
	}()
}

// focused returns the focused pane of the active window in block's session.
func focused(block string) string {
	var v struct {
		Active  string `json:"active_window_id"`
		Windows []struct {
			ID      string `json:"window_id"`
			Focused string `json:"focused_block_id"`
		} `json:"windows"`
	}
	if call(block, "session.view", map[string]any{}, &v) != nil {
		return ""
	}
	for _, w := range v.Windows {
		if w.ID == v.Active && placement(w.Focused) == "placed" {
			return w.Focused
		}
	}
	return ""
}

// Package rex opens rdxt in Rex: beside a pane, in a floating window or in
// a new tab. It works from inside a Rex terminal and from outside one (the
// Cmd-click handler, a shell another program started), where it finds the
// session you were last using, or the one the server can name.
package rex

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// appRex is where the Rex app keeps its command-line tool.
const appRex = "Library/Application Support/com.superlogical.rex/RexServer/Versions/Current/Rex Server.app/Contents/MacOS/rex"

// Bin returns the rex command: $RDXT_REX, then rex on PATH, then the one
// inside the Rex app.
func Bin() string {
	if b := os.Getenv("RDXT_REX"); b != "" {
		return b
	}
	if b, err := exec.LookPath("rex"); err == nil {
		return b
	}
	if home, err := os.UserHomeDir(); err == nil {
		if p := filepath.Join(home, appRex); fileExists(p) {
			return p
		}
	}
	return "rex"
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

// target is the session named with --session, which wins over everything.
var target string

// SetTarget makes Session return s (a session ID or label, or a block ID).
func SetTarget(s string) { target = s }

// Here returns what to pass to `rex -s` for the session this terminal is in,
// or "" outside Rex. Rex servers from 0.1.0-preview.23 no longer set
// $REX_SESSION, but -s takes a block ID to mean the session holding it, so
// $REX_BLOCK works on old and new servers alike.
func Here() string {
	if s := os.Getenv("REX_SESSION"); s != "" {
		return s
	}
	return os.Getenv("REX_BLOCK")
}

// rexVars are the variables a Rex pane sets that rdxt cares about.
var rexVars = []string{"REX_BLOCK", "REX_SESSION", "REX_SERVER"}

// Adopt finds the Rex pane this process was started under when its own
// environment doesn't say. A program that runs in a Rex pane may start
// shells without the pane's environment (T3 Code does), but its own process
// still has it: Adopt walks up the parent processes, takes the first Rex
// environment it finds, and sets it here, so rdxt opens beside that pane.
// It only adopts a block the server still has. It needs /proc (Linux, WSL);
// on a Mac, Session reads the Rex app's last focused session instead.
func Adopt() {
	if Here() != "" {
		return
	}
	env := inheritedRexEnv(os.Getppid())
	if env["REX_BLOCK"] == "" && env["REX_SESSION"] == "" {
		return
	}
	for _, k := range rexVars {
		if v := env[k]; v != "" && os.Getenv(k) == "" {
			os.Setenv(k, v)
		}
	}
	if b := os.Getenv("REX_BLOCK"); b != "" {
		body, _ := json.Marshal(map[string]string{"block_id": b})
		if quiet("api", "call", "-s", b, "session.describe_block", string(body)) != nil {
			// The pane is gone: don't open beside it.
			for _, k := range rexVars {
				if env[k] != "" {
					os.Unsetenv(k)
				}
			}
		}
	}
}

// inheritedRexEnv returns the Rex variables of the nearest ancestor of pid
// (pid itself included) that has any.
func inheritedRexEnv(pid int) map[string]string {
	for i := 0; i < 64 && pid > 1; i++ {
		data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "environ"))
		if err != nil {
			return nil
		}
		if env := parseRexEnv(data); env != nil {
			return env
		}
		if pid = parentOf(pid); pid <= 0 {
			return nil
		}
	}
	return nil
}

// parseRexEnv picks the Rex variables out of a NUL-separated environment.
func parseRexEnv(data []byte) map[string]string {
	var env map[string]string
	for _, kv := range strings.Split(string(data), "\x00") {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || v == "" || !slices.Contains(rexVars, k) {
			continue
		}
		if env == nil {
			env = map[string]string{}
		}
		env[k] = v
	}
	return env
}

// parentOf reads a process's parent from /proc/PID/stat. The command name
// is in parentheses and may hold spaces, so read from after the last ")".
func parentOf(pid int) int {
	data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return 0
	}
	s := string(data)
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return 0
	}
	f := strings.Fields(s[i+1:]) // state, ppid, ...
	if len(f) < 2 {
		return 0
	}
	ppid, _ := strconv.Atoi(f[1])
	return ppid
}

// Session returns the Rex session to open in: the one named with
// --session, the one this terminal is in (see Here), the one the Rex app
// on this Mac last had focused, or else the one the server can name for
// certain (see serverSession).
func Session() string {
	if target != "" {
		return target
	}
	if s := Here(); s != "" {
		return s
	}
	if s := macFocused(); s != "" {
		return s
	}
	s, _ := serverSession()
	return s
}

// macFocused reads the session the Rex app on this Mac last had focused.
func macFocused() string {
	// The key has a dot in it, so read it from the exported XML.
	out, err := exec.Command("defaults", "export", "com.superlogical.rex", "-").Output()
	if err != nil {
		return ""
	}
	m := focusedRE.FindSubmatch(out)
	if m == nil {
		return ""
	}
	data, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(string(m[1])), ""))
	if err != nil {
		return ""
	}
	var v struct {
		SessionID string `json:"sessionID"`
	}
	if json.Unmarshal(data, &v) != nil {
		return ""
	}
	return v.SessionID
}

// Server state, for serverSession and the error rdxt gives.
var (
	ErrNoServer   = errors.New("Rex isn't running")
	ErrNoSessions = errors.New("Rex is running but has no sessions")
	ErrAmbiguous  = errors.New("this shell isn't inside a Rex session, and Rex has more than one")
)

// serverSession asks the Rex server, without starting one, which session to
// use: the only session there is, or else the only one a Rex app has open.
// The server doesn't say which session has the focus, so with more than
// one it returns ErrAmbiguous rather than guess.
func serverSession() (string, error) {
	out, err := exec.Command(Bin(), "--autostart=false", "ls", "--json").Output()
	if err != nil {
		return "", ErrNoServer
	}
	var ls struct {
		Sessions []struct {
			ID string `json:"session_id"`
		} `json:"sessions"`
	}
	if json.Unmarshal(out, &ls) != nil {
		return "", ErrNoServer
	}
	return pickSession(len(ls.Sessions), func(i int) string { return ls.Sessions[i].ID }, appSessions())
}

// pickSession chooses among n sessions given the ones a Rex app shows.
func pickSession(n int, id func(int) string, shown map[string]bool) (string, error) {
	switch n {
	case 0:
		return "", ErrNoSessions
	case 1:
		return id(0), nil
	}
	var only string
	for i := 0; i < n; i++ {
		if shown[id(i)] {
			if only != "" {
				return "", ErrAmbiguous
			}
			only = id(i)
		}
	}
	if only == "" {
		return "", ErrAmbiguous
	}
	return only, nil
}

// appSessions returns the sessions that a connected Rex app has open.
func appSessions() map[string]bool {
	out, err := exec.Command(Bin(), "--autostart=false", "client", "ls", "--json").Output()
	if err != nil {
		return nil
	}
	var v struct {
		Clients []struct {
			Info struct {
				Kind string `json:"kind"`
			} `json:"info"`
			State    string   `json:"connection_state"`
			Sessions []string `json:"session_ids"`
		} `json:"clients"`
	}
	if json.Unmarshal(out, &v) != nil {
		return nil
	}
	shown := map[string]bool{}
	for _, c := range v.Clients {
		if c.Info.Kind == "app" && c.State == "connected" {
			for _, s := range c.Sessions {
				shown[s] = true
			}
		}
	}
	return shown
}

// Why says why there's no session to open in: ErrNoServer, ErrNoSessions
// or ErrAmbiguous.
func Why() error {
	if _, err := serverSession(); err != nil {
		return err
	}
	return errors.New("no Rex session found")
}

var focusedRE = regexp.MustCompile(`<key>Workspace\.lastFocusedSession</key>\s*<data>([^<]*)</data>`)

// Available reports whether there's a Rex session to open in.
func Available() bool { return Session() != "" }

// Where rdxt opens.
type Where int

const (
	Float  Where = iota // a floating window over the current tab
	Split               // a pane beside the calling one
	Tab                 // a new tab
	Beside              // a pane beside the focused one, taking the focus
)

// Open runs `self args...` in Rex. For Split it goes beside $REX_BLOCK and
// leaves the focus where it was (so an agent's pane keeps it).
func Open(where Where, self string, args []string, dir, label string) error {
	session := Session()
	if session == "" {
		return errors.New("no Rex session found")
	}
	cmd := append([]string{self}, args...)
	switch where {
	case Split:
		a := []string{"split", "-s", session, "--focus=false"}
		if b := os.Getenv("REX_BLOCK"); b != "" && target == "" {
			a = append(a, "-b", b)
		}
		if dir != "" {
			a = append(a, "-c", dir)
		}
		return run(append(append(a, "--"), cmd...)...)
	case Beside:
		a := []string{"split", "-s", session}
		if dir != "" {
			a = append(a, "-c", dir)
		}
		return run(append(append(a, "--"), cmd...)...)
	case Tab:
		a := []string{"run", "-s", session}
		if dir != "" {
			a = append(a, "-c", dir)
		}
		return run(append(append(a, "--"), cmd...)...)
	}
	opts := map[string]any{"command": cmd}
	if dir != "" {
		opts["cwd"] = dir
	}
	body, _ := json.Marshal(map[string]any{
		"bounds": []float64{0.1, 0.06, 0.8, 0.88},
		"focus":  true,
		"layout": map[string]any{"block": map[string]any{
			"flavor": "com.superlogical.terminal.shell", "label": label, "options": opts,
		}},
	})
	return run("api", "call", "-s", session, "session.new_layer", string(body))
}

// quiet runs rex and reports only whether it worked.
func quiet(args ...string) error { return exec.Command(Bin(), args...).Run() }

func run(args ...string) error {
	out, err := exec.Command(Bin(), args...).CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return errors.New(msg)
	}
	return nil
}

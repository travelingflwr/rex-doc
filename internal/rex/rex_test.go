package rex

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestSessionFromRexPreferences(t *testing.T) {
	if _, err := os.Stat(os.ExpandEnv("$HOME/Library/Preferences/com.superlogical.rex.plist")); err != nil {
		t.Skip("Rex isn't installed here")
	}
	t.Setenv("REX_SESSION", "")
	t.Setenv("REX_BLOCK", "")
	if s := Session(); !strings.HasPrefix(s, "session:") {
		t.Fatalf("Session() = %q, want a session: ID from Rex's preferences", s)
	}
}

func TestHereUsesBlockWhenSessionIsUnset(t *testing.T) {
	t.Setenv("REX_SESSION", "")
	t.Setenv("REX_BLOCK", "block:abc")
	if got := Here(); got != "block:abc" {
		t.Fatalf("Here() = %q, want the block ID (new Rex servers don't set REX_SESSION)", got)
	}
	t.Setenv("REX_SESSION", "session:xyz")
	if got := Here(); got != "session:xyz" {
		t.Fatalf("Here() = %q, want REX_SESSION when an older server set it", got)
	}
	t.Setenv("REX_SESSION", "")
	t.Setenv("REX_BLOCK", "")
	if got := Here(); got != "" {
		t.Fatalf("Here() = %q outside Rex, want empty", got)
	}
}

func TestParseRexEnv(t *testing.T) {
	env := parseRexEnv([]byte("HOME=/home/a\x00REX_BLOCK=block:b1\x00REX_SERVER=unix:///s.sock\x00REX_SESSION=\x00PATH=/bin"))
	if env["REX_BLOCK"] != "block:b1" || env["REX_SERVER"] != "unix:///s.sock" {
		t.Fatalf("parseRexEnv = %v", env)
	}
	if _, ok := env["REX_SESSION"]; ok {
		t.Fatalf("parseRexEnv kept an empty REX_SESSION: %v", env)
	}
	if env := parseRexEnv([]byte("HOME=/home/a\x00PATH=/bin")); env != nil {
		t.Fatalf("parseRexEnv = %v without Rex variables, want nil", env)
	}
}

// A child started without Rex's variables finds them on its parent: what
// happens when T3 Code, running in a Rex pane, starts an agent's shell.
func TestInheritedRexEnvFindsAnAncestor(t *testing.T) {
	if _, err := os.Stat("/proc/self/environ"); err != nil {
		t.Skip("no /proc here")
	}
	if os.Getenv("RDXT_TEST_CHILD") == "1" {
		env := inheritedRexEnv(os.Getppid())
		if os.Getenv("REX_BLOCK") != "" || env["REX_BLOCK"] != "block:parent" {
			t.Fatalf("child: own REX_BLOCK %q, inherited %v; want block:parent from the parent", os.Getenv("REX_BLOCK"), env)
		}
		return
	}
	if os.Getenv("REX_BLOCK") != "block:parent" {
		// Re-run this test with REX_BLOCK set, so the next process up has it.
		cmd := exec.Command(os.Args[0], "-test.run=^TestInheritedRexEnvFindsAnAncestor$")
		cmd.Env = append(os.Environ(), "REX_BLOCK=block:parent")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "REX_") {
			env = append(env, kv)
		}
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestInheritedRexEnvFindsAnAncestor$", "-test.v")
	cmd.Env = append(env, "RDXT_TEST_CHILD=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if parentOf(os.Getpid()) != os.Getppid() {
		t.Fatalf("parentOf(self) = %d, want %d", parentOf(os.Getpid()), os.Getppid())
	}
}

func TestPickSession(t *testing.T) {
	ids := []string{"session:a", "session:b", "session:c"}
	id := func(i int) string { return ids[i] }
	cases := []struct {
		n     int
		shown map[string]bool
		want  string
		err   error
	}{
		{0, nil, "", ErrNoSessions},
		{1, nil, "session:a", nil},
		{3, nil, "", ErrAmbiguous},
		{3, map[string]bool{"session:b": true}, "session:b", nil},
		{3, map[string]bool{"session:a": true, "session:c": true}, "", ErrAmbiguous},
	}
	for _, c := range cases {
		got, err := pickSession(c.n, id, c.shown)
		if got != c.want || err != c.err {
			t.Errorf("pickSession(%d, %v) = %q, %v; want %q, %v", c.n, c.shown, got, err, c.want, c.err)
		}
	}
}

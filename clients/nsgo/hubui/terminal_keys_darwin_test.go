//go:build darwin && !ios

package hubui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/base/terminal"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestTerminalCommandMarkNavigation(t *testing.T) {
	term, err := terminal.New(terminal.Options{Command: []string{"/bin/zsh", "-dfc", `printf '\033]133;A\007start\n'; repeat 50 print line; printf '\033]133;A\007end\n'; read wait`}, Dir: t.TempDir(), Scrollback: 512 << 10})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = term.Close() })
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		return reservedTerminalView{View: terminal.View{Terminal: term, AutoFocus: true, Style: fill}, toggle: func() {}}
	}, nsgotest.Size(640, 240), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, AppleKeyboard: true}))
	app.WaitUntil(4*time.Second, func() bool { return len(term.CommandMarks()) >= 2 })
	app.Key("mod+shift+up")
	app.Settle()
	if term.PreviousCommandMark() {
		t.Error("previous shortcut failed to reach first mark")
	}
	app.Key("mod+shift+down")
	app.Settle()
	if term.NextCommandMark() || !term.PreviousCommandMark() {
		t.Error("next shortcut failed to return to bottom")
	}
}

func TestMacTerminalOptionArrowsEditWords(t *testing.T) {
	dir := t.TempDir()
	term, err := terminal.New(terminal.Options{Command: []string{"/bin/zsh", "-dfi"}, Dir: dir,
		Env: []string{"HOME=" + dir, "ZDOTDIR=" + dir, "HISTFILE=/dev/null", "EDITOR=emacs", "VISUAL=emacs", "PROMPT=fixture> "}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = term.Close() })
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		return reservedTerminalView{View: terminal.View{Terminal: term, Ref: &terminal.Ref{}, AutoFocus: true, RightClickAction: terminal.RightClickIgnore, Style: fill}, toggle: func() {}}
	}, nsgotest.Size(720, 340), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, AppleKeyboard: true}))
	app.WaitUntil(4*time.Second, func() bool { return strings.Contains(term.Text(), "fixture>") })
	term.Send([]byte("> result print -r -- one two three"))
	app.WaitUntil(time.Second, func() bool { return strings.Contains(term.Text(), "one two three") })
	app.Key("alt+left")
	app.Key("alt+left")
	app.Key("x")
	app.Key("alt+right")
	app.Key("y")
	app.Key("enter")
	var line []byte
	app.WaitUntil(3*time.Second, func() bool {
		line, _ = os.ReadFile(filepath.Join(dir, "result"))
		return len(line) != 0
	})
	if string(line) != "one xtwo ythree\n" {
		t.Fatalf("Option-arrow editing produced %q", line)
	}
}

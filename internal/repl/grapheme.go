//go:build !js || !wasm

package repl

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/clipperhouse/uax29/v2/graphemes"
	"github.com/reeflective/readline"
	"github.com/reeflective/readline/inputrc"
)

func configureTerminalEditing(terminal *readline.Shell) error {
	// UTF-8 terminals send Alt as an ESC prefix. Treating U+0080..U+00FF
	// as Meta keys turns literal text into commands and decodes partial
	// UTF-8 chunks before the bracketed paste has been assembled.
	if err := terminal.Config.Set("convert-meta", false); err != nil {
		return err
	}
	if err := configureEditingKeys(terminal.Config); err != nil {
		return err
	}

	commands := terminal.Keymap.Commands()
	for _, name := range []string{
		"self-insert", "backward-char", "forward-char", "backward-delete-char",
		"delete-char", "end-of-file", "undo", "bracketed-paste-begin", "yank",
		"up-line-or-history", "down-line-or-history", "abort",
	} {
		if commands[name] == nil {
			return fmt.Errorf("readline %s command is unavailable", name)
		}
	}

	// Capture the original commands before Register updates the map.
	insert, up := commands["self-insert"], commands["up-line-or-history"]
	afterEdit := func(edit func()) func() {
		return func() {
			edit()
			snapCursor(terminal)
		}
	}
	terminal.Keymap.Register(map[string]func(){
		"abort": interruptCommand(terminal, commands["abort"]),
		"self-insert": afterEdit(func() {
			key := terminal.Keys.Caller()
			if len(key) == 0 {
				return
			}
			if (len(key) == 1 && key[0] < utf8.RuneSelf) || unicode.IsControl(key[0]) {
				insert()
				return
			}
			// The default command inserts just the first rune and moves
			// by its display width. Keep the whole key in rune coordinates.
			terminal.History.SkipSave()
			terminal.Cursor().InsertAt(key...)
		}),
		"up-line-or-history": afterEdit(func() {
			if history := terminal.History.Current(); history != nil && history.Len() > 0 && terminal.Cursor().LinePos() == 0 {
				rememberInsertionPoint(terminal)
			}
			up()
		}),
		"down-line-or-history":  afterEdit(commands["down-line-or-history"]),
		"undo":                  afterEdit(commands["undo"]),
		"bracketed-paste-begin": afterEdit(commands["bracketed-paste-begin"]),
		"yank":                  afterEdit(commands["yank"]),
		"forward-char":          graphemeCommand(terminal, commands["forward-char"], 1, false),
		"backward-char":         graphemeCommand(terminal, commands["backward-char"], -1, false),
		"end-of-file":           graphemeCommand(terminal, commands["end-of-file"], 1, true),
		"delete-char":           graphemeCommand(terminal, commands["delete-char"], 1, true),
		"backward-delete-char":  graphemeCommand(terminal, commands["backward-delete-char"], -1, true),
	})
	return nil
}

// Readline's abort command checks for a terminator by dispatching a
// pending key. This can consume the start of the next submission.
func interruptCommand(terminal *readline.Shell, abort func()) func() {
	input := terminal.Line()
	return func() {
		// Search and provisional selections have separate buffers. Let
		// readline restore the draft and cursor in those cases.
		if terminal.Line() != input {
			abort()
			return
		}
		key := string(terminal.Keys.Caller())
		if terminal.Keymap.Local() == "menu-select" {
			// A list with no selection still maps deletion keys to abort.
			// Dismiss it and edit the draft with our normal grapheme commands.
			var edit string
			switch key {
			case "\x7f", "\x08":
				edit = "backward-delete-char"
			case "\x1b[3~":
				edit = "delete-char"
			case "\x04":
				edit = "end-of-file"
			}
			if edit != "" {
				terminal.Keymap.ResetLocal()
				terminal.Keymap.Commands()[edit]()
				return
			}
		}
		if terminal.Keys.Empty() || key != "\x03" && !strings.HasSuffix(key, "\x07") {
			abort()
			return
		}
		terminal.Iterations.Reset()
		terminal.Selection().Reset()
		if key == "\x03" && terminal.Config.GetBool("echo-control-characters") {
			fmt.Print("^C")
		}
		terminal.Display.AcceptLine()
		terminal.History.Accept(false, false, readline.ErrInterrupt)
	}
}

func configureEditingKeys(config *inputrc.Config) error {
	// The incremental search bindings initially share the completion menu's
	// map. Backspace should edit the query and still cancel a Tab selection.
	search := maps.Clone(config.Binds["isearch"])
	config.Binds["isearch"] = search
	for _, key := range []string{"\x08", "\x7f"} {
		if bind := search[key]; bind.Action == "abort" && !bind.Macro {
			delete(search, key)
		}
	}
	// The REPL has one history source. Another Ctrl-R moves to an older match.
	if _, bound := search["\x12"]; !bound {
		if err := config.Bind("isearch", "\x12", "menu-complete", false); err != nil {
			return err
		}
	}
	for _, keymap := range []string{"emacs", "emacs-standard"} {
		if _, bound := config.Binds[keymap]["\x1b[3~"]; !bound {
			if err := config.Bind(keymap, "\x1b[3~", "delete-char", false); err != nil {
				return err
			}
		}
	}
	return nil
}

// A zero displacement rounds a position inside a newly joined cluster up
// to its next boundary. Positions at a boundary are left unchanged.
func graphemeOffset(line []rune, pos, delta int) int {
	edges := []int{0}
	iter := graphemes.FromString(string(line))
	for iter.Next() {
		edges = append(edges, edges[len(edges)-1]+utf8.RuneCountInString(iter.Value()))
	}
	at, exact := slices.BinarySearch(edges, pos)
	if !exact && delta > 0 {
		at--
	}
	return edges[max(0, min(at+delta, len(edges)-1))]
}

func snapCursor(terminal *readline.Shell) {
	line, pos := *terminal.Line(), terminal.Cursor().Pos()
	if pos > 0 && pos < len(line) && (line[pos-1] >= utf8.RuneSelf || line[pos] >= utf8.RuneSelf) {
		terminal.Cursor().Set(graphemeOffset(line, pos, 0))
	}
}

// Readline repeats its own commands once per rune. Translate a count of
// visible characters to that unit before it handles undo, paired delimiters,
// history suggestions and EOF. Clamp at the edge of the buffer so a repeated
// deletion cannot start deleting from the opposite side of the cursor.
func graphemeCommand(terminal *readline.Shell, command func(), direction int, deleting bool) func() {
	return func() {
		line, pos := *terminal.Line(), terminal.Cursor().Pos()
		count := terminal.Iterations.Get()
		if len(line) == 0 || (!deleting && direction > 0 && pos == len(line)) {
			command()
			return
		}
		if count <= 0 {
			return
		}
		end := graphemeOffset(line, pos, direction*min(count, len(line)))
		runes := (end - pos) * direction
		if runes <= 0 {
			terminal.History.SkipSave()
			return
		}
		if deleting {
			rememberInsertionPoint(terminal)
		}
		if runes > 1 {
			terminal.Iterations.Add(strconv.Itoa(runes))
			defer terminal.Iterations.Reset()
		}
		command()
		snapCursor(terminal)
	}
}

// A new undo entry uses a vi command position, even in insertion mode.
// History.Save on an identical line updates it to the actual cursor.
// Seed that entry before readline saves the draft for Up, Backspace or Delete.
func rememberInsertionPoint(terminal *readline.Shell) {
	pos := terminal.Cursor().Pos()
	if pos > 0 && (pos == terminal.Line().Len() || (*terminal.Line())[pos] == '\n') {
		terminal.History.Save()
	}
}

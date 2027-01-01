//go:build !js || !wasm

package repl

import (
	"testing"

	"github.com/reeflective/readline/inputrc"
)

func TestGraphemeOffset(t *testing.T) {
	line := []rune("か\u3099🧑🏽\u200d💻🇯🇵\nक्\u200dष")
	// Both the cursor and readline's command counts use rune positions.
	edges := []int{0, 2, 6, 8, 9, 13}
	for i, edge := range edges {
		for delta := -len(edges); delta <= len(edges); delta++ {
			want := edges[max(0, min(i+delta, len(edges)-1))]
			if got := graphemeOffset(line, edge, delta); got != want {
				t.Fatalf("position %d, move %d: got %d, want %d", edge, delta, got, want)
			}
		}
		if i == 0 {
			continue
		}
		for pos := edges[i-1] + 1; pos < edge; pos++ {
			for delta, want := range map[int]int{-1: edges[i-1], 0: edge, 1: edge} {
				if got := graphemeOffset(line, pos, delta); got != want {
					t.Fatalf("joined at %d, move %d: got %d, want %d", pos, delta, got, want)
				}
			}
		}
	}
	for _, delta := range []int{-1, 0, 1} {
		if got := graphemeOffset(nil, 0, delta); got != 0 {
			t.Fatalf("empty line, move %d: got %d", delta, got)
		}
	}
}

func TestEditingKeys(t *testing.T) {
	cfg := inputrc.NewConfig()
	if err := configureEditingKeys(cfg); err != nil {
		t.Fatal(err)
	}
	if got := cfg.Binds["isearch"]["\x12"].Action; got != "menu-complete" {
		t.Fatalf("repeat search = %q", got)
	}
	for _, keymap := range []string{"emacs", "emacs-standard"} {
		if got := cfg.Binds[keymap]["\x1b[3~"].Action; got != "delete-char" {
			t.Fatalf("%s Delete = %q", keymap, got)
		}
	}

	cfg = inputrc.NewConfig()
	menu := map[string]inputrc.Bind{
		"\x7f": {Action: "abort"},
		"\x08": {Action: "abort", Macro: true},
		"\x12": {Action: "custom-search"},
	}
	cfg.Binds["menu-select"], cfg.Binds["isearch"] = menu, menu
	if err := cfg.Bind("emacs", "\x1b[3~", "custom-delete", false); err != nil {
		t.Fatal(err)
	}
	if err := configureEditingKeys(cfg); err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.Binds["isearch"]["\x7f"]; ok {
		t.Fatal("backspace still cancels search")
	}
	if got := cfg.Binds["menu-select"]["\x7f"].Action; got != "abort" {
		t.Fatal("changed completion menu")
	}
	if got := cfg.Binds["isearch"]["\x08"]; !got.Macro || got.Action != "abort" {
		t.Fatalf("overwrote user macro: %+v", got)
	}
	if got := cfg.Binds["isearch"]["\x12"].Action; got != "custom-search" {
		t.Fatalf("overwrote search command: %s", got)
	}
	if got := cfg.Binds["emacs"]["\x1b[3~"].Action; got != "custom-delete" {
		t.Fatalf("overwrote Delete: %s", got)
	}
}

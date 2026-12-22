package peco

import (
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/peco/peco/filter"
	"github.com/stretchr/testify/require"
)

// TestPromptCursorFollowsDrawnCells checks that, with the caret at the end of
// the query, the terminal cursor sits on the cell after the drawn text. It draws
// through TcellScreen so the cells are the ones a terminal session receives.
func TestPromptCursorFollowsDrawnCells(t *testing.T) {
	testcases := []struct {
		name  string
		query string
	}{
		{name: "emoji presentation sequence", query: "\u2764\ufe0fX"},
		{name: "keycap sequence", query: "1\ufe0f\u20e3X"},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			sim := tcell.NewSimulationScreen("")
			require.NoError(t, sim.Init())
			t.Cleanup(sim.Fini)
			sim.SetSize(80, 10)
			screen := NewTcellScreen()
			screen.screen = sim

			state := New()
			state.screen = screen
			state.Filters().Add(filter.NewIgnoreCase())
			state.Query().Set(tc.query)
			state.Caret().SetPos(len([]rune(tc.query)))

			prompt, err := NewUserPrompt(screen, AnchorTop, 0, "QUERY>", &state.config.Style)
			require.NoError(t, err)
			prompt.Draw(state)

			xColumn := -1
			for col := range 16 {
				if str, _, _ := sim.Get(col, 0); str == "X" {
					xColumn = col
				}
			}
			require.GreaterOrEqual(t, xColumn, 0, "X was not drawn")

			cursorColumn, _, _ := sim.GetCursor()
			require.Equal(t, xColumn+1, cursorColumn)
		})
	}
}

// TestPromptCursorInsideText checks that, with the caret on a character inside
// the query, the terminal cursor sits on the cell that character was drawn in.
func TestPromptCursorInsideText(t *testing.T) {
	// Every query has its caret on the final "X".
	testcases := []struct {
		name  string
		query string
	}{
		{name: "emoji presentation sequence", query: "\u2764\ufe0fX"},
		{name: "keycap sequence", query: "1\ufe0f\u20e3X"},
		{name: "wide character", query: "\u65e5X"},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			sim := tcell.NewSimulationScreen("")
			require.NoError(t, sim.Init())
			t.Cleanup(sim.Fini)
			sim.SetSize(80, 10)
			screen := NewTcellScreen()
			screen.screen = sim

			state := New()
			state.screen = screen
			state.Filters().Add(filter.NewIgnoreCase())
			state.Query().Set(tc.query)
			state.Caret().SetPos(len([]rune(tc.query)) - 1)

			prompt, err := NewUserPrompt(screen, AnchorTop, 0, "QUERY>", &state.config.Style)
			require.NoError(t, err)
			prompt.Draw(state)

			xColumn := -1
			for col := range 16 {
				if str, _, _ := sim.Get(col, 0); str == "X" {
					xColumn = col
				}
			}
			require.GreaterOrEqual(t, xColumn, 0, "X was not drawn")

			cursorColumn, _, _ := sim.GetCursor()
			require.Equal(t, xColumn, cursorColumn)
		})
	}
}

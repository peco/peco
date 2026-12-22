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

// TestPromptUndrawnRuneTakesNoColumns checks that a rune which is not drawn when
// stored in its own cell leaves no blank columns between the text before it and
// whatever follows: more text or the cursor.
func TestPromptUndrawnRuneTakesNoColumns(t *testing.T) {
	// The query text starts at column 7. U+1F44D covers columns 7 and 8, and
	// U+0995 covers column 7. xCol is where "X" is drawn, if the query has one.
	testcases := []struct {
		name  string
		query string
		caret int
		want  int
		xCol  int
	}{
		{name: "caret after trailing modifier", query: "\U0001F44D\U0001F3FD", caret: 2, want: 9},
		{name: "caret on text after modifier", query: "\U0001F44D\U0001F3FDX", caret: 2, want: 9, xCol: 9},
		{name: "caret after text after modifier", query: "\U0001F44D\U0001F3FDX", caret: 3, want: 10, xCol: 9},
		{name: "caret after trailing vowel sign", query: "\u0995\u09be", caret: 2, want: 8},
		{name: "caret on text after vowel sign", query: "\u0995\u09beX", caret: 2, want: 8, xCol: 8},
		{name: "halfwidth voicing mark keeps its column", query: "\uff8a\uff9f", caret: 2, want: 9},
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
			state.Caret().SetPos(tc.caret)

			prompt, err := NewUserPrompt(screen, AnchorTop, 0, "QUERY>", &state.config.Style)
			require.NoError(t, err)
			prompt.Draw(state)

			if tc.xCol > 0 {
				str, _, _ := sim.Get(tc.xCol, 0)
				require.Equal(t, "X", str)
			}

			cursorColumn, _, _ := sim.GetCursor()
			require.Equal(t, tc.want, cursorColumn)
		})
	}
}

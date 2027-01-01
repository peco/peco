package filter

import (
	"context"
	"fmt"
	"regexp"
	"testing"
	"time"

	"github.com/peco/peco/line"
	"github.com/peco/peco/pipeline"
	"github.com/stretchr/testify/require"
)

type indexer interface {
	Indices() [][]int
}

func TestCheckCancelled(t *testing.T) {
	t.Run("returns nil for non-boundary iterations", func(t *testing.T) {
		ctx := context.Background()
		for _, i := range []int{1, 2, 999, 1001, 2999} {
			require.NoError(t, checkCancelled(ctx, i))
		}
	})

	t.Run("returns nil at boundary when context is active", func(t *testing.T) {
		ctx := context.Background()
		for _, i := range []int{0, 1000, 2000, 3000} {
			require.NoError(t, checkCancelled(ctx, i))
		}
	})

	t.Run("returns error at boundary when context is cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		require.ErrorIs(t, checkCancelled(ctx, 0), context.Canceled)
		require.ErrorIs(t, checkCancelled(ctx, 1000), context.Canceled)
	})

	t.Run("returns nil off-boundary even when context is cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		require.NoError(t, checkCancelled(ctx, 1))
		require.NoError(t, checkCancelled(ctx, 999))
	})
}

// TestFuzzy tests the Fuzzy filter against various inputs.
//
//	testFuzzy: simple substring match
//	testFuzzyLongest: sorted longest substring match
//	testFuzzyMatch: match position without sorting
//	testFuzzyLongestMatch: match position with sorting
func TestFuzzy(t *testing.T) {
	octx := t.Context()

	testFuzzy(octx, t, NewFuzzy(false))
	testFuzzyLongest(octx, t, NewFuzzy(true))
	testFuzzyMatch(octx, t, NewFuzzy(false))
}

// testFuzzy tests if given filter matches/rejects the query.
// This test checks the following functionalities:
//   - Fuzzy substring match
//   - Case-insensitive match
//   - Multi-byte rune match
func testFuzzy(octx context.Context, t *testing.T, filter Filter) {
	testValues := []struct {
		input    string
		query    string
		selected bool
	}{
		{"this is a test to test the fuzzy Filter", "tf", true},  // normal selection
		{"this is a test to test the fuzzy Filter", "wp", false}, // incorrect selection
		{"THIS IS A TEST TO TEST THE FUZZY FILTER", "tu", true},  // case insensitivity
		{"this is a Test to test the fuzzy filter", "Tu", true},  // case sensitivity
		{"this is a Test to test the fUzzy filter", "TU", true},  // case sensitivity
		{"this is a test to test the fuzzy filter", "Tu", false}, // case sensitivity
		{"this is a test to Test the fuzzy filter", "TU", false}, // case sensitivity
		{"日本語は難しいです", "難", true},                                 // kanji
		{"あ、日本語は難しいですよ", "あい", true},                             // hiragana
		{"パソコンは遅いですネ", "ソネ", true},                               // katakana
		{"🚴🏻 abcd efgh", "🚴🏻e", true},                            // unicode
		{"This is a test to Test the fuzzy filteR", "TTR", true},
	}
	for i, v := range testValues {
		t.Run(fmt.Sprintf(`"%s" against "%s", expect "%t"`, v.input, v.query, v.selected), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(filter.NewContext(octx, v.query), 10*time.Second)
			defer cancel()

			ch := make(chan line.Line, 1)
			l := line.NewRaw(uint64(i), v.input, false, false)
			err := filter.Apply(ctx, []line.Line{l}, pipeline.ChanOutput(ch))
			require.NoError(t, err, `filter.Apply should succeed`)

			select {
			case l, ok := <-ch:
				require.True(t, ok, `channel read should succeed`)
				t.Logf("%#v", l.(indexer).Indices())
			case <-ctx.Done():
				require.False(t, v.selected, "did NOT expect to timeout")
			}
		})
	}
}

// testFuzzyLongest tests if given filter matches/rejects the query.
// This test check the following functionalities:
//   - Longest substring match
//   - Ordering the match result by precedence (substring length > match index > string length)
func testFuzzyLongest(octx context.Context, t *testing.T, filter Filter) {
	testValues := []struct {
		name   string
		query  string
		input  []string
		expect []string
	}{
		{
			name:  "The longer the matched string, the higher it ranks",
			query: "abcd",
			input: []string{
				"abc-d",
				"ab-cd",
				"abcd",
				"a-bcd",
			},
			expect: []string{
				"abcd",
				"abc-d",
				"a-bcd",
				"ab-cd",
			},
		},
		{
			name:  "The earlier it matches, the higher it ranks",
			query: "abcd",
			input: []string{
				"___abcd",
				"_abcd",
				"abcd",
				"__abcd",
			},
			expect: []string{
				"abcd",
				"_abcd",
				"__abcd",
				"___abcd",
			},
		},
		{
			name:  "The shorter the original string, the higher it ranks",
			query: "abcd",
			input: []string{
				"abcdef",
				"abcdefg",
				"abcd",
				"abcde",
			},
			expect: []string{
				"abcd",
				"abcde",
				"abcdef",
				"abcdefg",
			},
		},
		{
			name:  "Mixed precedence",
			query: "abcd",
			input: []string{
				"abc-d",
				"ab-cd",
				"abcd",
				"ab_abcd",
				"a-bcd",
				"___abcd",
				"_abcd",
				"abcd",
				"__abcd",
				"abcdef",
				"abcdefg",
				"abcd",
				"abcde",
			},
			expect: []string{
				"abcd",
				"abcd",
				"abcd",
				"abcde",
				"abcdef",
				"abcdefg",
				"_abcd",
				"__abcd",
				"ab_abcd", // ab_abcd shall be above ___abcd because matched lines are stable-sorted
				"___abcd",
				"abc-d",
				"a-bcd",
				"ab-cd",
			},
		},
	}

	for i, v := range testValues {
		t.Run(v.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(filter.NewContext(octx, v.query), 10*time.Second)
			defer cancel()

			var lines []line.Line
			for _, raw := range v.input {
				lines = append(lines, line.NewRaw(uint64(i), raw, false, false))
			}

			var actual []string
			lc := make(chan line.Line)
			ec := make(chan error)
			go func() {
				ec <- filter.Apply(ctx, lines, pipeline.ChanOutput(lc))
			}()

		OUTER:
			for {
				select {
				case l := <-lc:
					actual = append(actual, l.DisplayString())
				case err := <-ec:
					require.NoError(t, err, `filter.Apply should succeed`)
					break OUTER
				case <-ctx.Done():
					require.Fail(t, "unexpected timeout")
				}
			}

			require.Equal(t, v.expect, actual, "result is ordered in expected order")
		})
	}
}

// testFuzzyMatch tests if non-sorted & sorted Fuzzy filter returns the expected result
func TestSplitQueryTerms(t *testing.T) {
	tests := []struct {
		name    string
		query   string
		wantPos []string
		wantNeg []string
	}{
		{
			name:    "simple positive",
			query:   "foo bar",
			wantPos: []string{"foo", "bar"},
		},
		{
			name:    "single negative",
			query:   "-foo",
			wantNeg: []string{"foo"},
		},
		{
			name:    "mixed positive and negative",
			query:   "foo -bar baz",
			wantPos: []string{"foo", "baz"},
			wantNeg: []string{"bar"},
		},
		{
			name:    "all negative",
			query:   "-foo -bar",
			wantNeg: []string{"foo", "bar"},
		},
		{
			name:    "escaped negative becomes positive",
			query:   `\-foo`,
			wantPos: []string{"-foo"},
		},
		{
			name:    "bare hyphen is positive literal",
			query:   "-",
			wantPos: []string{"-"},
		},
		{
			name:    "double hyphen is positive literal",
			query:   "--",
			wantPos: []string{"--"},
		},
		{
			name:    "mixed with escaping",
			query:   `foo -bar \-baz`,
			wantPos: []string{"foo", "-baz"},
			wantNeg: []string{"bar"},
		},
		{
			name:    "extra spaces are skipped",
			query:   "  foo   -bar  ",
			wantPos: []string{"foo"},
			wantNeg: []string{"bar"},
		},
		{
			name:  "empty query",
			query: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotPos, gotNeg := SplitQueryTerms(tt.query, DefaultNegationPrefix)
			require.Equal(t, tt.wantPos, gotPos, "positive terms")
			require.Equal(t, tt.wantNeg, gotNeg, "negative terms")
		})
	}
}

func TestSplitQueryTermsNegationPrefix(t *testing.T) {
	tests := []struct {
		name    string
		prefix  string
		query   string
		wantPos []string
		wantNeg []string
	}{
		{
			name:    "empty prefix matches every term as typed",
			prefix:  "",
			query:   `--some-option -v \-x`,
			wantPos: []string{"--some-option", "-v", `\-x`},
		},
		{
			name:    "bang prefix negates",
			prefix:  "!",
			query:   "foo !bar",
			wantPos: []string{"foo"},
			wantNeg: []string{"bar"},
		},
		{
			name:    "hyphen is an ordinary character under a bang prefix",
			prefix:  "!",
			query:   "--some-option",
			wantPos: []string{"--some-option"},
		},
		{
			name:    "bang prefix can be escaped",
			prefix:  "!",
			query:   `\!foo`,
			wantPos: []string{"!foo"},
		},
		{
			name:    "bare bang is a positive literal",
			prefix:  "!",
			query:   "!",
			wantPos: []string{"!"},
		},
		{
			name:    "multi character prefix negates",
			prefix:  "not:",
			query:   "foo not:bar",
			wantPos: []string{"foo"},
			wantNeg: []string{"bar"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotPos, gotNeg := SplitQueryTerms(tt.query, tt.prefix)
			require.Equal(t, tt.wantPos, gotPos, "positive terms")
			require.Equal(t, tt.wantNeg, gotNeg, "negative terms")
		})
	}
}

func TestNegationPrefixFiltering(t *testing.T) {
	lines := makeLines(
		"git commit --amend",
		"git commit",
		"ls -l",
		"ls",
	)

	t.Run("empty prefix matches a hyphen-prefixed query literally", func(t *testing.T) {
		filters := map[string]Filter{
			"IgnoreCase":    NewIgnoreCase(WithNegationPrefix("")),
			"CaseSensitive": NewCaseSensitive(WithNegationPrefix("")),
			"SmartCase":     NewSmartCase(WithNegationPrefix("")),
			"Fuzzy":         NewFuzzy(false, WithNegationPrefix("")),
		}

		for name, f := range filters {
			t.Run(name, func(t *testing.T) {
				results := collectFilterResults(t, f, "--amend", lines)
				require.Len(t, results, 1)
				require.Equal(t, "git commit --amend", results[0].DisplayString())
			})
		}
	})

	t.Run("default prefix excludes instead", func(t *testing.T) {
		results := collectFilterResults(t, NewIgnoreCase(), "--amend", lines)
		require.Len(t, results, 3, "every line without '-amend' should match")
	})

	t.Run("bang prefix negates and hyphens stay literal", func(t *testing.T) {
		f := NewIgnoreCase(WithNegationPrefix("!"))

		results := collectFilterResults(t, f, "-l", lines)
		require.Len(t, results, 1)
		require.Equal(t, "ls -l", results[0].DisplayString())

		results = collectFilterResults(t, f, "git !amend", lines)
		require.Len(t, results, 1)
		require.Equal(t, "git commit", results[0].DisplayString())
	})
}

// collectFilterResults runs the filter and collects all emitted lines.
func collectFilterResults(t *testing.T, f Filter, query string, inputLines []line.Line) []line.Line {
	t.Helper()
	ctx, cancel := context.WithTimeout(f.NewContext(context.Background(), query), 10*time.Second)
	defer cancel()

	ch := make(chan line.Line, len(inputLines)+1)
	err := f.Apply(ctx, inputLines, pipeline.ChanOutput(ch))
	require.NoError(t, err, "filter.Apply should succeed")
	close(ch)

	var results []line.Line
	for l := range ch {
		results = append(results, l)
	}
	return results
}

func makeLines(inputs ...string) []line.Line {
	lines := make([]line.Line, len(inputs))
	for i, s := range inputs {
		lines[i] = line.NewRaw(uint64(i), s, false, false)
	}
	return lines
}

func makeANSILines(inputs ...string) []line.Line {
	lines := make([]line.Line, len(inputs))
	for i, s := range inputs {
		lines[i] = line.NewRaw(uint64(i), s, false, true)
	}
	return lines
}

func TestNegativeMatchingRegexp(t *testing.T) {
	filters := map[string]Filter{
		"IgnoreCase":    NewIgnoreCase(),
		"CaseSensitive": NewCaseSensitive(),
		"SmartCase":     NewSmartCase(),
		"Regexp":        NewRegexp(),
	}

	for name, f := range filters {
		t.Run(name, func(t *testing.T) {
			lines := makeLines(
				"hello world",
				"hello tests",
				"goodbye world",
				"goodbye tests",
			)

			t.Run("positive with negative exclusion", func(t *testing.T) {
				results := collectFilterResults(t, f, "hello -tests", lines)
				require.Len(t, results, 1)
				require.Equal(t, "hello world", results[0].DisplayString())
			})

			t.Run("multiple negative terms", func(t *testing.T) {
				results := collectFilterResults(t, f, "hello -world -tests", lines)
				require.Len(t, results, 0)
			})
		})
	}
}

func TestAllNegativeQuery(t *testing.T) {
	filters := map[string]Filter{
		"IgnoreCase": NewIgnoreCase(),
		"Regexp":     NewRegexp(),
		"Fuzzy":      NewFuzzy(false),
	}

	lines := makeLines(
		"alpha",
		"beta",
		"gamma",
	)

	for name, f := range filters {
		t.Run(name, func(t *testing.T) {
			results := collectFilterResults(t, f, "-beta", lines)
			require.Len(t, results, 2)
			names := make([]string, 0, len(results))
			for _, r := range results {
				names = append(names, r.DisplayString())
			}
			require.Contains(t, names, "alpha")
			require.Contains(t, names, "gamma")
		})
	}
}

func TestNegativeNoHighlight(t *testing.T) {
	f := NewIgnoreCase()
	lines := makeLines("alpha", "beta", "gamma")
	results := collectFilterResults(t, f, "-beta", lines)
	require.Len(t, results, 2)

	for _, r := range results {
		idx, ok := r.(indexer)
		require.True(t, ok, "result should implement indexer")
		require.Nil(t, idx.Indices(), "all-negative query should produce nil indices")
	}
}

func TestNegativeMatchingFuzzy(t *testing.T) {
	f := NewFuzzy(false)
	lines := makeLines(
		"hello world",
		"hello tests",
		"goodbye world",
		"goodbye tests",
	)

	t.Run("fuzzy positive with negative exclusion", func(t *testing.T) {
		// Fuzzy query "hlo" should match "hello" lines; -tests excludes one
		results := collectFilterResults(t, f, "hlo -tests", lines)
		require.Len(t, results, 1)
		require.Equal(t, "hello world", results[0].DisplayString())
	})

	t.Run("fuzzy all-negative", func(t *testing.T) {
		results := collectFilterResults(t, f, "-world", lines)
		require.Len(t, results, 2)
		names := make([]string, 0, len(results))
		for _, r := range results {
			names = append(names, r.DisplayString())
		}
		require.Contains(t, names, "hello tests")
		require.Contains(t, names, "goodbye tests")
	})
}

func TestLiteralHyphenMatching(t *testing.T) {
	lines := makeLines(
		"hello-world",
		"hello world",
		"-foo bar",
		"foo bar",
		"--verbose flag",
		"verbose flag",
	)

	f := NewIgnoreCase()

	t.Run("escaped negative matches literal hyphen-prefixed term", func(t *testing.T) {
		// \-foo should match lines containing literal "-foo"
		results := collectFilterResults(t, f, `\-foo`, lines)
		require.Len(t, results, 1)
		require.Equal(t, "-foo bar", results[0].DisplayString())
	})

	t.Run("bare hyphen matches lines containing hyphen", func(t *testing.T) {
		// bare "-" should be a positive literal matching any line with a hyphen
		results := collectFilterResults(t, f, "-", lines)
		require.Len(t, results, 3)
		names := make([]string, 0, len(results))
		for _, r := range results {
			names = append(names, r.DisplayString())
		}
		require.Contains(t, names, "hello-world")
		require.Contains(t, names, "-foo bar")
		require.Contains(t, names, "--verbose flag")
	})

	t.Run("double hyphen matches lines containing double hyphen", func(t *testing.T) {
		results := collectFilterResults(t, f, "--", lines)
		require.Len(t, results, 1)
		require.Equal(t, "--verbose flag", results[0].DisplayString())
	})

	t.Run("escaped negative with positive term", func(t *testing.T) {
		// Search for lines containing both "bar" and literal "-foo"
		results := collectFilterResults(t, f, `bar \-foo`, lines)
		require.Len(t, results, 1)
		require.Equal(t, "-foo bar", results[0].DisplayString())
	})
}

func TestIsExcluded(t *testing.T) {
	rxFoo := regexp.MustCompile(`(?i)foo`)
	rxBar := regexp.MustCompile(`(?i)bar`)

	tests := []struct {
		name       string
		negRegexps []*regexp.Regexp
		text       string
		want       bool
	}{
		{
			name:       "nil regexps never excludes",
			negRegexps: nil,
			text:       "anything",
			want:       false,
		},
		{
			name:       "empty regexps never excludes",
			negRegexps: []*regexp.Regexp{},
			text:       "anything",
			want:       false,
		},
		{
			name:       "single match excludes",
			negRegexps: []*regexp.Regexp{rxFoo},
			text:       "contains foo here",
			want:       true,
		},
		{
			name:       "no match does not exclude",
			negRegexps: []*regexp.Regexp{rxFoo},
			text:       "contains baz here",
			want:       false,
		},
		{
			name:       "second regexp matches",
			negRegexps: []*regexp.Regexp{rxFoo, rxBar},
			text:       "has bar in it",
			want:       true,
		},
		{
			name:       "neither regexp matches",
			negRegexps: []*regexp.Regexp{rxFoo, rxBar},
			text:       "has baz in it",
			want:       false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, isExcluded(tt.negRegexps, tt.text))
		})
	}
}

// testFuzzyMatch tests if non-sorted & sorted Fuzzy filter returns the expected result
func testFuzzyMatch(octx context.Context, t *testing.T, filter Filter) {
	testValues := []struct {
		name   string
		sort   bool
		query  string
		input  string
		expect [][]int
	}{
		{
			name:  "Fuzzy: exact match",
			sort:  false,
			query: "asdf",
			input: "___asdf",
			//         ^^^^
			expect: [][]int{
				{3, 4},
				{4, 5},
				{5, 6},
				{6, 7},
			},
		},
		{
			name:  "Fuzzy: scattered match",
			sort:  false,
			query: "asdf",
			input: "as_asdf",
			//      ^^   ^^
			expect: [][]int{
				{0, 1},
				{1, 2},
				{5, 6},
				{6, 7},
			},
		},
		{
			name:  "FuzzyLongest: exact match",
			sort:  true,
			query: "asdf",
			input: "___asdf",
			//         ^^^^
			expect: [][]int{
				{3, 4},
				{4, 5},
				{5, 6},
				{6, 7},
			},
		},
		{
			name:  "FuzzyLongest: scattered match",
			sort:  true,
			query: "asdf",
			input: "as_asdf",
			//         ^^^^
			expect: [][]int{
				{3, 4},
				{4, 5},
				{5, 6},
				{6, 7},
			},
		},
	}

	for i, v := range testValues {
		t.Run(v.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(filter.NewContext(octx, v.query), 10*time.Second)
			defer cancel()

			filter := NewFuzzy(v.sort)
			lc := make(chan line.Line)
			ec := make(chan error)
			go func() {
				ec <- filter.Apply(ctx, []line.Line{line.NewRaw(uint64(i), v.input, false, false)}, pipeline.ChanOutput(lc))
			}()

		OUTER:
			for {
				select {
				case l := <-lc:
					require.Implements(t, (*indexer)(nil), l, "result is an indexer")
					require.Equal(t, v.expect, l.(indexer).Indices(), "result has expected indices")
				case err := <-ec:
					require.NoError(t, err, `filter.Apply should succeed`)
					break OUTER
				case <-ctx.Done():
					require.Fail(t, "unexpected timeout")
				}
			}
		})
	}
}

func TestMergeMatches(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		a    []int
		b    []int
		want []int
	}{
		{"a before b overlapping", []int{1, 5}, []int{3, 7}, []int{1, 7}},
		{"b before a overlapping", []int{3, 7}, []int{1, 5}, []int{1, 7}},
		{"identical ranges", []int{2, 4}, []int{2, 4}, []int{2, 4}},
		{"a contains b", []int{0, 10}, []int{3, 7}, []int{0, 10}},
		{"adjacent ranges", []int{0, 3}, []int{3, 6}, []int{0, 6}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := mergeMatches(tt.a, tt.b)
			require.Equal(t, tt.want, got)
			// Verify in-place mutation: got should be the same slice as a
			require.Same(t, &tt.a[0], &got[0], "mergeMatches should mutate a in place")
		})
	}
}

// TestMatchAcrossANSIColorBoundary verifies that filter queries match
// against the ANSI-stripped text, so a pattern spanning characters
// rendered in different colors still produces a match.
func TestMatchAcrossANSIColorBoundary(t *testing.T) {
	// "\033[31mfoo\033[34mbar\033[0m" renders as red "foo" + blue "bar",
	// but the stripped text is "foobar". A query "oba" spans the boundary.
	lines := makeANSILines(
		"\x1b[31mfoo\x1b[34mbar\x1b[0m",        // red "foo" + blue "bar"
		"\x1b[32mhello\x1b[0m world",           // green "hello" + plain " world"
		"plain text no ansi",                   // no ANSI at all
		"\x1b[1m\x1b[33mBRI\x1b[35mGHT\x1b[0m", // bold yellow "BRI" + bold magenta "GHT"
	)

	filters := map[string]Filter{
		"IgnoreCase":    NewIgnoreCase(),
		"CaseSensitive": NewCaseSensitive(),
		"Regexp":        NewRegexp(),
		"Fuzzy":         NewFuzzy(false),
	}

	for name, f := range filters {
		t.Run(name, func(t *testing.T) {
			t.Run("match spans two color regions", func(t *testing.T) {
				// "oba" spans red "foo" and blue "bar"
				results := collectFilterResults(t, f, "oba", lines)
				require.Len(t, results, 1)
				require.Equal(t, "foobar", results[0].DisplayString())
			})

			t.Run("match spans color and plain regions", func(t *testing.T) {
				// "lo w" spans green "hello" and plain " world"
				results := collectFilterResults(t, f, "lo w", lines)
				require.Len(t, results, 1)
				require.Equal(t, "hello world", results[0].DisplayString())
			})

			t.Run("match spans bold color change", func(t *testing.T) {
				// "RIGH" spans bold-yellow "BRI" and bold-magenta "GHT"
				results := collectFilterResults(t, f, "RIGH", lines)
				require.Len(t, results, 1)
				require.Equal(t, "BRIGHT", results[0].DisplayString())
			})
		})
	}
}

func TestIgnoreCaseLiteralOffsets(t *testing.T) {
	f := NewIgnoreCase()
	ctx := f.NewContext(t.Context(), "k -skip")
	out := make(pipeline.ChanOutput, 3)
	require.NoError(t, f.Apply(ctx, makeLines("éKK_k", "skip k", "ok"), out))
	require.Len(t, out, 2)
	require.Equal(t, [][]int{{2, 6}, {7, 8}}, (<-out).(indexer).Indices())
	require.Equal(t, [][]int{{1, 2}}, (<-out).(indexer).Indices())
}

func TestMultiTermLiteralOffsets(t *testing.T) {
	testcases := []struct {
		name  string
		query string
		line  string
		want  [][]int
	}{
		{name: "repeated terms", query: "ab cd", line: "ab cd ab cd", want: [][]int{{0, 2}, {3, 5}, {6, 8}, {9, 11}}},
		{name: "touching matches", query: "ab cd", line: "ababcd", want: [][]int{{0, 6}}},
		{name: "overlapping matches", query: "abc bcd", line: "abcd", want: [][]int{{0, 4}}},
		{name: "contained match", query: "abcd bc", line: "xabcd", want: [][]int{{1, 5}}},
		{name: "multibyte text", query: "é k", line: "ékxék", want: [][]int{{0, 3}, {4, 7}}},
		{name: "regexp characters", query: "a.b (", line: "axb a.b(", want: [][]int{{4, 8}}},
		{name: "term missing", query: "ab zz", line: "ab-ab", want: nil},
	}
	filters := map[string]*Regexp{
		"IgnoreCase":    NewIgnoreCase(),
		"CaseSensitive": NewCaseSensitive(),
		"SmartCase":     NewSmartCase(),
	}

	for filterName, f := range filters {
		for _, tc := range testcases {
			t.Run(filterName+"/"+tc.name, func(t *testing.T) {
				ctx := f.NewContext(t.Context(), tc.query)
				out := make(pipeline.ChanOutput, 1)
				require.NoError(t, f.Apply(ctx, makeLines(tc.line), out))
				if tc.want == nil {
					require.Empty(t, out)
					return
				}
				require.Len(t, out, 1)
				require.Equal(t, tc.want, (<-out).(indexer).Indices())
			})
		}
	}
}

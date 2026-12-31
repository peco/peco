package filter

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/peco/peco/internal/util"
	"github.com/peco/peco/line"
	"github.com/peco/peco/pipeline"
)

// internal stuff
type regexpFlags interface {
	flags(string) []string
}

type regexpFlagList []string

type regexpFlagFunc func(string) []string

type regexpQueryFactory struct {
	compiled       map[string]regexpQuery
	mutex          sync.Mutex
	negationPrefix string
	threshold      time.Duration
}

type regexpQuery struct {
	positive []*regexp.Regexp
	negative []*regexp.Regexp
	lastUsed time.Time
}

var ignoreCaseFlags = regexpFlagList([]string{"i"})
var defaultFlags = regexpFlagList{}

// Regexp is a filter that matches lines using regular expressions.
type Regexp struct {
	baseFilter
	factory   *regexpQueryFactory
	flags     regexpFlags
	quotemeta bool
	name      string
}

func (r regexpFlagList) flags(_ string) []string {
	return []string(r)
}

func (r regexpFlagFunc) flags(s string) []string {
	return r(s)
}

// regexpFor compiles q into a regexp, optionally quoting meta characters
// and prepending inline flags (e.g. case-insensitive).
func regexpFor(q string, flags []string, quotemeta bool) (*regexp.Regexp, error) {
	reTxt := q
	if quotemeta {
		reTxt = regexp.QuoteMeta(q)
	}

	if len(flags) > 0 {
		reTxt = fmt.Sprintf("(?%s)%s", strings.Join(flags, ""), reTxt)
	}

	re, err := regexp.Compile(reTxt)
	if err != nil {
		return nil, fmt.Errorf("failed to compile regular expression '%s': %w", reTxt, err)
	}
	return re, nil
}

// SplitQueryTerms splits a query string into positive and negative term slices.
// Terms starting with the negation prefix (followed by at least one more char)
// are negative (the prefix is stripped).
// Terms starting with a backslash followed by the prefix are positive literals
// (the backslash is stripped).
// A term that is exactly the prefix, or the prefix twice, is a positive literal.
// An empty prefix turns negative matching off: every term is positive, and
// backslashes are left alone.
// Empty tokens are skipped.
func SplitQueryTerms(query, negationPrefix string) (positive, negative []string) {
	tokens := strings.SplitSeq(strings.TrimSpace(query), " ")
	for tok := range tokens {
		if tok == "" {
			continue
		}
		if negationPrefix == "" {
			// Negative matching is off: everything is matched as typed
			positive = append(positive, tok)
			continue
		}
		if strings.HasPrefix(tok, `\`+negationPrefix) {
			// Escaped negative: treat as literal positive term (strip the backslash)
			positive = append(positive, tok[1:])
		} else if tok == negationPrefix || tok == negationPrefix+negationPrefix {
			// Bare prefix: literal positive
			positive = append(positive, tok)
		} else if strings.HasPrefix(tok, negationPrefix) {
			// Negative term: strip the prefix
			negative = append(negative, tok[len(negationPrefix):])
		} else {
			positive = append(positive, tok)
		}
	}
	return
}

// termsToRegexps compiles a slice of terms into regexps, using the full
// original query for flag computation (needed for SmartCase).
func termsToRegexps(terms []string, fullQuery string, flags regexpFlags, quotemeta bool) ([]*regexp.Regexp, error) {
	regexps := make([]*regexp.Regexp, 0, len(terms))
	for _, t := range terms {
		re, err := regexpFor(t, flags.flags(fullQuery), quotemeta)
		if err != nil {
			return nil, fmt.Errorf("failed to compile regular expression '%s': %w", t, err)
		}
		regexps = append(regexps, re)
	}
	return regexps, nil
}

// newRegexpFilter is an internal helper that constructs a Regexp filter
// with the given name, flags, and quotemeta setting.
func newRegexpFilter(name string, flags regexpFlags, quotemeta bool, options []Option) *Regexp {
	rf := &Regexp{
		factory: &regexpQueryFactory{
			compiled:       make(map[string]regexpQuery),
			threshold:      time.Minute,
			negationPrefix: buildOptions(options).negationPrefix,
		},
		flags:     flags,
		quotemeta: quotemeta,
		name:      name,
	}
	rf.impl = rf
	return rf
}

// NewRegexp creates a new regexp based filter
func NewRegexp(options ...Option) *Regexp {
	return newRegexpFilter("Regexp", defaultFlags, false, options)
}

// NewIRegexp creates a new case-insensitive regexp based filter
func NewIRegexp(options ...Option) *Regexp {
	return newRegexpFilter("IRegexp", ignoreCaseFlags, false, options)
}

const maxRegexpCacheSize = 100

// evictLRU removes the least recently used entries from the cache until its
// size is at or below targetSize. The caller must hold f.mutex.
func (f *regexpQueryFactory) evictLRU(targetSize int) {
	type cacheEntry struct {
		key      string
		lastUsed time.Time
	}

	entries := make([]cacheEntry, 0, len(f.compiled))
	for k, v := range f.compiled {
		entries = append(entries, cacheEntry{key: k, lastUsed: v.lastUsed})
	}

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].lastUsed.Before(entries[j].lastUsed)
	})

	toRemove := len(f.compiled) - targetSize
	for i := range toRemove {
		delete(f.compiled, entries[i].key)
	}
}

// Compile parses the query string into positive and negative regexp slices,
// caching compiled results for reuse within the expiry threshold.
func (f *regexpQueryFactory) Compile(s string, flags regexpFlags, quotemeta bool) ([]*regexp.Regexp, []*regexp.Regexp, error) {
	f.mutex.Lock()
	defer f.mutex.Unlock()

	rq, ok := f.compiled[s]
	if ok {
		if time.Since(rq.lastUsed) < f.threshold {
			return rq.positive, rq.negative, nil
		}
		delete(f.compiled, s)
	}

	posTerms, negTerms := SplitQueryTerms(s, f.negationPrefix)

	var posRxs, negRxs []*regexp.Regexp
	if len(posTerms) > 0 {
		var err error
		posRxs, err = termsToRegexps(posTerms, s, flags, quotemeta)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to compile positive regular expressions: %w", err)
		}
	}
	if len(negTerms) > 0 {
		var err error
		negRxs, err = termsToRegexps(negTerms, s, flags, quotemeta)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to compile negative regular expressions: %w", err)
		}
	}

	// Evict stale entries if cache is over the size limit
	if len(f.compiled) >= maxRegexpCacheSize {
		for k, v := range f.compiled {
			if time.Since(v.lastUsed) >= f.threshold {
				delete(f.compiled, k)
			}
		}
		// If still over limit after evicting stale entries, evict the
		// least recently used entries to bring cache down to half capacity.
		if len(f.compiled) >= maxRegexpCacheSize {
			f.evictLRU(maxRegexpCacheSize / 2)
		}
	}

	rq.lastUsed = time.Now()
	rq.positive = posRxs
	rq.negative = negRxs
	f.compiled[s] = rq
	return posRxs, negRxs, nil
}

// applyInternal matches each line against the compiled positive and negative
// regexps, deduplicating overlapping match ranges before emitting results.
func (rf *Regexp) applyInternal(ctx context.Context, lines []line.Line, em LineEmitter) error {
	query := pipeline.QueryFromContext(ctx)
	posRegexps, negRegexps, err := rf.factory.Compile(query, rf.flags, rf.quotemeta)
	if err != nil {
		return fmt.Errorf("failed to compile queries as regular expression: %w", err)
	}

	// Pre-allocate match and dedup slices outside the loop so they can
	// be reused across lines, avoiding per-line heap allocations.
	var matches [][]int
	var deduped [][]int

	for i, l := range lines {
		if err := checkCancelled(ctx, i); err != nil {
			return err
		}
		v := l.DisplayString()

		// Check negative terms first (fail-fast, no index collection)
		if isExcluded(negRegexps, v) {
			continue
		}

		// All-negative query: emit line with nil indices (no highlighting)
		if len(posRegexps) == 0 {
			em.Emit(ctx, line.GetMatched(l, nil))
			continue
		}

		if rf.quotemeta && len(posRegexps) == 1 {
			if indices := literalMatchIndices(posRegexps[0], v); len(indices) > 0 {
				em.Emit(ctx, line.GetMatched(l, indices))
			}
			continue
		}

		// Positive matching (existing AND logic)
		allMatched := true
		matches = matches[:0]
	TryRegexps:
		for _, rx := range posRegexps {
			match := rx.FindAllStringIndex(v, -1)
			if match == nil {
				allMatched = false
				break TryRegexps
			}
			matches = append(matches, match...)
		}

		if !allMatched {
			continue
		}

		sort.Sort(byMatchStart(matches))

		// We need to "dedupe" the results. For example, if we matched the
		// same region twice, we don't want that to be drawn

		deduped = deduped[:0]

		for j, m := range matches {
			// Always push the first one
			if j == 0 {
				deduped = append(deduped, m)
				continue
			}

			prev := deduped[len(deduped)-1]
			switch {
			case matchContains(prev, m):
				// If the previous match contains this one, then
				// don't do anything
				continue
			case matchOverlaps(prev, m):
				// If the previous match overlaps with this one,
				// merge the results and make it a bigger one
				deduped[len(deduped)-1] = mergeMatches(prev, m)
			default:
				deduped = append(deduped, m)
			}
		}

		// Make a copy of deduped for emission since we reuse the slice
		result := make([][]int, len(deduped))
		copy(result, deduped)
		em.Emit(ctx, line.GetMatched(l, result))
	}
	return nil
}

// A single non-empty literal matches in order without overlaps, so only
// adjacent highlights need merging. Keep regexp's Unicode case folding.
func literalMatchIndices(rx *regexp.Regexp, text string) [][]int {
	var indices [][]int
	for offset := 0; offset < len(text); {
		m := rx.FindStringIndex(text[offset:])
		if m == nil {
			break
		}
		m[0] += offset
		m[1] += offset
		if len(indices) > 0 && m[0] == offset {
			indices[len(indices)-1][1] = m[1]
		} else {
			indices = append(indices, m)
		}
		offset = m[1]
	}
	return indices
}

func (rf *Regexp) SupportsParallel() bool {
	return true
}

func (rf *Regexp) String() string {
	return rf.name
}

// NewIgnoreCase creates a case-insensitive literal string filter.
func NewIgnoreCase(options ...Option) *Regexp {
	return newRegexpFilter("IgnoreCase", ignoreCaseFlags, true, options)
}

// NewCaseSensitive creates a case-sensitive literal string filter.
func NewCaseSensitive(options ...Option) *Regexp {
	return newRegexpFilter("CaseSensitive", defaultFlags, true, options)
}

// NewSmartCase creates a filter that turns ON the ignore-case flag in the regexp
// if the query contains no upper-case character
func NewSmartCase(options ...Option) *Regexp {
	return newRegexpFilter("SmartCase", regexpFlagFunc(func(q string) []string {
		if util.ContainsUpper(q) {
			return defaultFlags
		}
		return []string{"i"}
	}), true, options)
}

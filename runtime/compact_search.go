package runtime

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
)

var qualifiedName = regexp.MustCompile(`^[a-zA-Z0-9_-]+(\.[a-zA-Z0-9_-]+)+$`)

func (m *compactMember) hasKeyword(term string) bool {
	return strings.Contains(m.keywords, " "+term+" ")
}

// A compact group is small. Segment against only the caller's candidate set:
// a hidden operation must not affect token boundaries or ranking. Bound both
// phrase length and query length so a pasted document cannot dominate a search.
func searchTerms(query string, members []*compactMember) []string {
	var terms []string
	add := func(term string) {
		switch term {
		case "the", "and", "for", "how", "can", "please", "find", "show", "list", "get",
			"查询", "查看", "获取", "列出", "如何", "怎么", "请问", "一下", "支持", "哪些", "什么", "是否", "多少":
			return
		}
		if !slices.Contains(terms, term) {
			terms = append(terms, term)
		}
	}
	runes := []rune(query)
	han := func(r rune) bool { return unicode.Is(unicode.Han, r) }
	for i := 0; i < len(runes); {
		start := i
		if han(runes[i]) {
			for i < len(runes) && han(runes[i]) {
				i++
			}
			for start < i {
				width := min(10, i-start)
				for ; width >= 2; width-- {
					word := string(runes[start : start+width])
					if slices.ContainsFunc(members, func(m *compactMember) bool { return strings.Contains(m.search, word) }) {
						add(word)
						break
					}
				}
				start += max(1, width)
			}
			continue
		}
		for i < len(runes) && !han(runes[i]) && (unicode.IsLetter(runes[i]) || unicode.IsNumber(runes[i])) {
			i++
		}
		if i == start {
			i++
		} else if i-start >= 2 && unicode.IsLetter(runes[start]) {
			add(string(runes[start:i]))
		}
	}
	return terms
}

type searchHit struct {
	*compactMember
	MatchedTerms []string `json:"matched_terms,omitempty"`
	score        int
}

// Keep strong matches intact. In relaxed mode an incidental parameter match
// weighs less than an operation name or an explicitly registered keyword.
func rankMembers(members []*compactMember, query string, relaxed bool) ([]searchHit, string) {
	hits := []searchHit{}
	terms := strings.Fields(query)
	for _, m := range members {
		score := m.score(query, terms)
		if score == 0 {
			continue
		}
		if relaxed && query != "" && score < 80 {
			if m.hasKeyword(query) {
				score = 70
			} else if score == 10 && slices.ContainsFunc(terms, m.hasKeyword) {
				score = 20
			}
		}
		hits = append(hits, searchHit{compactMember: m, score: score})
	}
	mode := "strict"
	if relaxed && query != "" && len(hits) == 0 {
		mode = "relaxed"
		terms = searchTerms(query, members)
		for _, m := range members {
			hit := searchHit{compactMember: m}
			for _, term := range terms {
				switch {
				case m.hasKeyword(term):
					hit.score += 5
				case strings.Contains(m.searchName, term):
					hit.score += 4
				case strings.Contains(m.search, term):
					hit.score += 2
				default:
					continue
				}
				hit.MatchedTerms = append(hit.MatchedTerms, term)
			}
			if hit.score > 0 {
				hits = append(hits, hit)
			}
		}
	}
	// Members are pre-sorted by operation. For equally relevant candidates
	// show read-only inspection before mutation in enhanced groups.
	slices.SortStableFunc(hits, func(a, b searchHit) int {
		if a.score != b.score {
			return b.score - a.score
		}
		if relaxed && query != "" {
			return strings.Compare(a.labels["capability"], b.labels["capability"])
		}
		return 0
	})
	if mode == "relaxed" && len(hits) > 0 {
		// Drop weak single-word coincidences when several terms agree.
		end := 1
		for end < len(hits) && hits[end].score*2 > hits[0].score {
			end++
		}
		hits = hits[:end]
	}
	return hits, mode
}

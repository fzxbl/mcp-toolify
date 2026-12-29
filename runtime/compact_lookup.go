package runtime

import "context"

type compactViewKey struct{}
type compactView struct {
	catalog *compactCatalog
	rule    *tokenRule
}

// CompactOperation is an exact discovery result, not an execution grant.
type CompactOperation struct {
	Operation string `json:"operation"`
	Entry     string `json:"entry"`
	Risk      string `json:"risk,omitempty"`
}

func (e *compactEntry) discoverable(rule *tokenRule, m *compactMember) bool {
	return m != nil && e.allows(rule, m) && m.route.allows(rule, m)
}

// LookupCompactOperation lets a standalone tool link to an operation by
// canonical ID or search_alias. Outside an authorized request it returns false.
func LookupCompactOperation(ctx context.Context, help, id string) (CompactOperation, bool) {
	v, ok := ctx.Value(compactViewKey{}).(compactView)
	if !ok {
		return CompactOperation{}, false
	}
	e := v.catalog.entries[help]
	if e == nil || !e.help {
		return CompactOperation{}, false
	}
	m := e.byOperation[id]
	if m == nil {
		m = e.byAlias[id]
	}
	if !e.discoverable(v.rule, m) {
		return CompactOperation{}, false
	}
	return CompactOperation{m.Operation, m.Entry, m.Risk}, true
}

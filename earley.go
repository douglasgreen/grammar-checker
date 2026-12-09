package main

import (
	"fmt"
	"sort"
	"strings"
)

type ParseNode struct {
	Symbol   string
	Token    *Token
	Entry    *LexEntry
	Children []*ParseNode
}

type State struct {
	Rule            *Rule
	Dot             int
	Origin          int
	End             int
	Bindings        map[string]string
	SentenceCount   int
	VirtualDotCount int
	Children        []*ParseNode
	Key             string
}

type ParseDiagnostic struct {
	Vertex  int
	Message string
}

type ParseOutcome struct {
	OK              bool
	Tree            *ParseNode
	StartSymbol     string
	SentenceCount   int
	VirtualDotCount int
	Progress        int
	UnknownWords    []string
	StallPoints     []string
	Diagnostics     []ParseDiagnostic
}

type Chart struct {
	Grammar       *Grammar
	Lexicon       *Lexicon
	Lattice       *Lattice
	States        [][]*State
	stateIndex    []map[string]*State
	Diagnostics   []ParseDiagnostic
	diagSeen      map[string]bool
	Finals        []*State
	capped        map[int]bool
	maxStatesPerV int
}

const maxStatesPerVertex = 200000

func newChart(lat *Lattice, g *Grammar, lex *Lexicon) *Chart {
	n := lat.NumVertices
	c := &Chart{
		Grammar:       g,
		Lexicon:       lex,
		Lattice:       lat,
		States:        make([][]*State, n),
		stateIndex:    make([]map[string]*State, n),
		diagSeen:      make(map[string]bool),
		capped:        make(map[int]bool),
		maxStatesPerV: maxStatesPerVertex,
	}
	for i := range c.stateIndex {
		c.stateIndex[i] = make(map[string]*State)
	}
	return c
}

func copyBindings(b map[string]string) map[string]string {
	out := make(map[string]string, len(b)+1)
	for k, v := range b {
		out[k] = v
	}
	return out
}

func copyChildren(children []*ParseNode) []*ParseNode {
	if len(children) == 0 {
		return nil
	}
	out := make([]*ParseNode, len(children))
	copy(out, children)
	return out
}

func bindingsKey(b map[string]string) string {
	if len(b) == 0 {
		return ""
	}
	keys := make([]string, 0, len(b))
	for k := range b {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var sb strings.Builder
	for _, k := range keys {
		sb.WriteString(k)
		sb.WriteByte('=')
		sb.WriteString(b[k])
		sb.WriteByte('\x1f')
	}
	return sb.String()
}

func stateKey(st *State) string {
	return fmt.Sprintf("%d|%d|%d|%d|%d|%s",
		st.Rule.ID, st.Dot, st.Origin,
		st.SentenceCount, st.VirtualDotCount,
		bindingsKey(st.Bindings))
}

func (c *Chart) addState(vertex int, st *State) *State {
	if vertex < 0 || vertex >= len(c.States) {
		return nil
	}
	if st.Key == "" {
		st.Key = stateKey(st)
	}
	if existing, ok := c.stateIndex[vertex][st.Key]; ok {
		return existing
	}
	if len(c.States[vertex]) >= c.maxStatesPerV {
		if !c.capped[vertex] {
			c.capped[vertex] = true
			c.addDiagnostic(vertex, "state limit reached; parse search was truncated")
		}
		return nil
	}
	c.stateIndex[vertex][st.Key] = st
	c.States[vertex] = append(c.States[vertex], st)
	return st
}

func (c *Chart) addDiagnostic(vertex int, msg string) {
	if msg == "" || len(c.Diagnostics) >= 4000 {
		return
	}
	key := fmt.Sprintf("%d\x00%s", vertex, msg)
	if c.diagSeen[key] {
		return
	}
	c.diagSeen[key] = true
	c.Diagnostics = append(c.Diagnostics, ParseDiagnostic{Vertex: vertex, Message: msg})
}

func (c *Chart) run(startSymbol string) {
	if len(c.States) == 0 {
		return
	}
	for _, r := range c.Grammar.RulesByLHS[startSymbol] {
		st := &State{
			Rule:     r,
			Dot:      0,
			Origin:   0,
			End:      0,
			Bindings: make(map[string]string),
		}
		st.Key = stateKey(st)
		c.addState(0, st)
	}

	for v := 0; v < len(c.States); v++ {
		for i := 0; i < len(c.States[v]); i++ {
			c.processState(c.States[v][i])
		}
	}

	final := c.Lattice.Final
	if final < 0 || final >= len(c.States) {
		return
	}
	for _, st := range c.States[final] {
		if st.Origin == 0 && st.Dot == len(st.Rule.RHS) && st.Rule.LHS.Name == startSymbol {
			c.Finals = append(c.Finals, st)
		}
	}
}

func (c *Chart) processState(st *State) {
	if st == nil {
		return
	}
	v := st.End
	if v < 0 || v >= len(c.States) {
		return
	}
	if st.Dot >= len(st.Rule.RHS) {
		c.completeState(st)
		return
	}
	sym := st.Rule.RHS[st.Dot]
	if !sym.IsLiteral && c.Grammar.NonTerminals[sym.Name] {
		c.predict(st, sym)
		c.completeNullableFor(st, sym)
		return
	}
	c.scan(st, sym)
}

func (c *Chart) predict(st *State, sym SymbolSpec) {
	for _, r := range c.Grammar.RulesByLHS[sym.Name] {
		ns := &State{
			Rule:     r,
			Dot:      0,
			Origin:   st.End,
			End:      st.End,
			Bindings: make(map[string]string),
		}
		ns.Key = stateKey(ns)
		c.addState(st.End, ns)
	}
}

// completeNullableFor lets a state that expects a nullable nonterminal advance
// even when that nonterminal was completed before the current state was added.
// This is the symmetric half of the Aycock-Horspool nullable-rule handling.
func (c *Chart) completeNullableFor(st *State, sym SymbolSpec) {
	n := len(c.States[st.End])
	for i := 0; i < n; i++ {
		child := c.States[st.End][i]
		if child.Origin != st.End || child.Dot != len(child.Rule.RHS) {
			continue
		}
		if child.Rule.LHS.Name != sym.Name {
			continue
		}
		domains, ok := completedDomains(child)
		if !ok {
			continue
		}
		c.advanceParent(st, sym, child, domains)
	}
}

func (c *Chart) scan(st *State, sym SymbolSpec) {
	edges := c.Lattice.Edges[st.End]
	for ei := range edges {
		edge := &edges[ei]
		matches, rejections := c.matchTerminal(sym, edge.Token, st.Bindings)
		for _, rej := range rejections {
			c.addDiagnostic(st.End, rej)
		}
		for _, m := range matches {
			tokCopy := edge.Token
			leaf := &ParseNode{
				Symbol: sym.Name,
				Token:  &tokCopy,
				Entry:  m.Entry,
			}
			ns := &State{
				Rule:            st.Rule,
				Dot:             st.Dot + 1,
				Origin:          st.Origin,
				End:             edge.To,
				Bindings:        m.Bindings,
				SentenceCount:   st.SentenceCount,
				VirtualDotCount: st.VirtualDotCount,
				Children:        append(copyChildren(st.Children), leaf),
			}
			if edge.Token.VirtualDot {
				ns.VirtualDotCount++
			}
			ns.Key = stateKey(ns)
			c.addState(edge.To, ns)
		}
	}
}

func (c *Chart) completeState(st *State) {
	domains, ok := completedDomains(st)
	if !ok {
		return
	}
	parents := c.States[st.Origin]
	n := len(parents)
	for i := 0; i < n; i++ {
		parent := parents[i]
		if parent.Dot >= len(parent.Rule.RHS) {
			continue
		}
		sym := parent.Rule.RHS[parent.Dot]
		if sym.IsLiteral || !c.Grammar.NonTerminals[sym.Name] {
			continue
		}
		if sym.Name != st.Rule.LHS.Name {
			continue
		}
		c.advanceParent(parent, sym, st, domains)
	}
}

func (c *Chart) advanceParent(parent *State, sym SymbolSpec, child *State, domains map[string]*FeatureDomain) {
	bindingSets, ok := unifyCompletion(sym, domains, parent.Bindings)
	if !ok {
		c.addDiagnostic(child.End, fmt.Sprintf(
			"completed %s cannot satisfy %s",
			formatCompleted(child), formatSpec(sym, parent.Bindings)))
		return
	}

	childSC := child.SentenceCount
	if child.Rule.LHS.Name == "Sentence" {
		childSC++
	}
	childNode := &ParseNode{
		Symbol:   child.Rule.LHS.Name,
		Children: copyChildren(child.Children),
	}

	for _, b := range bindingSets {
		ns := &State{
			Rule:            parent.Rule,
			Dot:             parent.Dot + 1,
			Origin:          parent.Origin,
			End:             child.End,
			Bindings:        b,
			SentenceCount:   parent.SentenceCount + childSC,
			VirtualDotCount: parent.VirtualDotCount + child.VirtualDotCount,
			Children:        append(copyChildren(parent.Children), childNode),
		}
		ns.Key = stateKey(ns)
		c.addState(child.End, ns)
	}
}

type terminalMatch struct {
	Bindings map[string]string
	Entry    *LexEntry
}

func (c *Chart) matchTerminal(sym SymbolSpec, tok Token, parentBindings map[string]string) ([]terminalMatch, []string) {
	if sym.IsLiteral {
		if tok.Norm == sym.Name || NormalizeText(tok.Surface) == sym.Name {
			return []terminalMatch{{
				Bindings: copyBindings(parentBindings),
				Entry:    literalEntry(tok),
			}}, nil
		}
		return nil, nil
	}

	var matches []terminalMatch
	var rejections []string
	for i := range tok.Entries {
		entry := &tok.Entries[i]
		if !strings.EqualFold(entry.POS, sym.Name) {
			continue
		}
		b, ok := unifyEntry(entry.Features, sym.Constraints, parentBindings)
		if !ok {
			rejections = append(rejections, fmt.Sprintf(
				"%q (%s %s) does not satisfy %s",
				tok.Surface, entry.POS, formatEntry(entry), formatSpec(sym, parentBindings)))
			continue
		}
		matches = append(matches, terminalMatch{Bindings: b, Entry: entry})
	}
	return matches, rejections
}

func literalEntry(tok Token) *LexEntry {
	if len(tok.Entries) == 0 {
		return nil
	}
	first := &tok.Entries[0]
	for i := 1; i < len(tok.Entries); i++ {
		if !strings.EqualFold(tok.Entries[i].POS, first.POS) ||
			tok.Entries[i].FeatureKey != first.FeatureKey {
			return nil
		}
	}
	return first
}

func unifyEntry(feats map[string]string, cons []Constraint, parentBindings map[string]string) (map[string]string, bool) {
	b := copyBindings(parentBindings)
	for _, c := range cons {
		val, has := feats[c.Key]
		if c.IsVar {
			if c.Op == "=" {
				if !has {
					continue // blank CSV cell is a wildcard
				}
				if cur, ok := b[c.VarName]; ok {
					if cur != val {
						return nil, false
					}
				} else {
					b[c.VarName] = val
				}
			} else {
				if !has {
					continue
				}
				if cur, ok := b[c.VarName]; ok && cur == val {
					return nil, false
				}
			}
			continue
		}

		if !has {
			continue // blank CSV cell is a wildcard
		}
		if c.Op == "=" {
			if !containsString(c.Allowed, val) {
				return nil, false
			}
		} else if containsString(c.Allowed, val) {
			return nil, false
		}
	}
	return b, true
}

func containsString(list []string, val string) bool {
	for _, v := range list {
		if v == val {
			return true
		}
	}
	return false
}

type FeatureDomain struct {
	Allowed  map[string]bool
	Excluded map[string]bool
}

func addAllowed(d *FeatureDomain, vals ...string) {
	if d.Allowed == nil {
		d.Allowed = make(map[string]bool, len(vals))
		for _, v := range vals {
			d.Allowed[v] = true
		}
		return
	}
	incoming := make(map[string]bool, len(vals))
	for _, v := range vals {
		incoming[v] = true
	}
	for v := range d.Allowed {
		if !incoming[v] {
			delete(d.Allowed, v)
		}
	}
}

func addExcluded(d *FeatureDomain, vals ...string) {
	if d.Excluded == nil {
		d.Excluded = make(map[string]bool, len(vals))
	}
	for _, v := range vals {
		d.Excluded[v] = true
	}
}

func completedDomains(st *State) (map[string]*FeatureDomain, bool) {
	domains := make(map[string]*FeatureDomain)
	for _, c := range st.Rule.LHS.Constraints {
		if c.IsVar {
			if v, ok := st.Bindings[c.VarName]; ok {
				d := domains[c.Key]
				if d == nil {
					d = &FeatureDomain{}
					domains[c.Key] = d
				}
				if c.Op == "=" {
					addAllowed(d, v)
				} else {
					addExcluded(d, v)
				}
			}
			continue
		}
		if len(c.Allowed) == 0 {
			continue
		}
		d := domains[c.Key]
		if d == nil {
			d = &FeatureDomain{}
			domains[c.Key] = d
		}
		if c.Op == "=" {
			addAllowed(d, c.Allowed...)
		} else {
			addExcluded(d, c.Allowed...)
		}
	}
	for _, d := range domains {
		if d.Allowed != nil {
			any := false
			for v := range d.Allowed {
				if !d.Excluded[v] {
					any = true
					break
				}
			}
			if !any {
				return nil, false
			}
		}
	}
	return domains, true
}

func sortedDomainValues(d *FeatureDomain) []string {
	if d == nil || d.Allowed == nil {
		return nil
	}
	vals := make([]string, 0, len(d.Allowed))
	for v := range d.Allowed {
		if !d.Excluded[v] {
			vals = append(vals, v)
		}
	}
	sort.Strings(vals)
	return vals
}

func domainAllows(d *FeatureDomain, value string) bool {
	if d == nil {
		return true
	}
	if d.Excluded[value] {
		return false
	}
	if d.Allowed == nil {
		return true
	}
	return d.Allowed[value]
}

func domainIntersectsAllowed(d *FeatureDomain, allowed []string) bool {
	if d == nil {
		return true
	}
	if d.Allowed == nil {
		// Only negative information is known; the parent's positive constraint
		// fails if every allowed value has been explicitly excluded.
		for _, v := range allowed {
			if !d.Excluded[v] {
				return true
			}
		}
		return false
	}
	for v := range d.Allowed {
		if d.Excluded[v] {
			continue
		}
		if containsString(allowed, v) {
			return true
		}
	}
	return false
}

func domainHasNotIn(d *FeatureDomain, disallowed []string) bool {
	if d == nil || d.Allowed == nil {
		return true
	}
	for v := range d.Allowed {
		if d.Excluded[v] {
			continue
		}
		if !containsString(disallowed, v) {
			return true
		}
	}
	return false
}

func unifyCompletion(sym SymbolSpec, domains map[string]*FeatureDomain, parentBindings map[string]string) ([]map[string]string, bool) {
	sets := []map[string]string{copyBindings(parentBindings)}

	for _, c := range sym.Constraints {
		var next []map[string]string
		d := domains[c.Key]

		for _, b := range sets {
			if c.IsVar {
				bound, hasBound := b[c.VarName]
				if c.Op == "=" {
					if hasBound {
						if domainAllows(d, bound) {
							next = append(next, b)
						}
						continue
					}
					vals := sortedDomainValues(d)
					if len(vals) == 0 {
						// The completed constituent says nothing about this key; wildcard.
						next = append(next, b)
						continue
					}
					for _, v := range vals {
						nb := copyBindings(b)
						nb[c.VarName] = v
						next = append(next, nb)
					}
					continue
				}

				// key!=?var
				if hasBound {
					if d != nil && d.Allowed != nil && !domainHasNotIn(d, []string{bound}) {
						continue
					}
					next = append(next, b)
				} else {
					next = append(next, b)
				}
				continue
			}

			if c.Op == "=" {
				if domainIntersectsAllowed(d, c.Allowed) {
					next = append(next, b)
				}
			} else {
				if domainHasNotIn(d, c.Allowed) {
					next = append(next, b)
				}
			}
		}
		sets = next
		if len(sets) == 0 {
			return nil, false
		}
	}
	return sets, true
}

func formatSpec(spec SymbolSpec, bindings map[string]string) string {
	if spec.IsLiteral {
		return fmt.Sprintf("%q", spec.Name)
	}
	if len(spec.Constraints) == 0 {
		return spec.Name
	}
	parts := make([]string, 0, len(spec.Constraints))
	for _, c := range spec.Constraints {
		if c.IsVar {
			if v, ok := bindings[c.VarName]; ok {
				parts = append(parts, c.Key+"="+v)
			} else {
				parts = append(parts, c.Key+"="+c.VarName)
			}
			continue
		}
		op := "="
		if c.Op == "!=" {
			op = "!="
		}
		parts = append(parts, c.Key+op+strings.Join(c.Allowed, "|"))
	}
	return spec.Name + "[" + strings.Join(parts, ", ") + "]"
}

func formatEntry(e *LexEntry) string {
	if e == nil {
		return ""
	}
	if e.FeatureKey == "" {
		return "no features"
	}
	return e.FeatureKey
}

func formatCompleted(st *State) string {
	return formatSpec(st.Rule.LHS, st.Bindings)
}

func stateScore(st *State) (int, int) {
	sc := st.SentenceCount
	if st.Rule.LHS.Name == "Sentence" {
		sc++
	}
	return sc, st.VirtualDotCount
}

func treeFromState(st *State) *ParseNode {
	return &ParseNode{
		Symbol:   st.Rule.LHS.Name,
		Children: copyChildren(st.Children),
	}
}

func (c *Chart) outcome() *ParseOutcome {
	out := &ParseOutcome{}
	bestSC, bestVD := 0, 0
	var best *State
	for _, st := range c.Finals {
		sc, vd := stateScore(st)
		if best == nil || sc < bestSC || (sc == bestSC && vd < bestVD) {
			best = st
			bestSC = sc
			bestVD = vd
		}
	}
	if best != nil {
		out.OK = true
		out.Tree = treeFromState(best)
		out.SentenceCount = bestSC
		out.VirtualDotCount = bestVD
	}
	out.Progress = c.progress()
	out.Diagnostics = c.Diagnostics
	out.StallPoints = c.stallPoints(out.Progress)
	return out
}

func (c *Chart) progress() int {
	progress := 0
	for v := len(c.States) - 1; v >= 0; v-- {
		if len(c.States[v]) > 0 {
			progress = v
			break
		}
	}
	return progress
}

func (c *Chart) stallPoints(progress int) []string {
	if len(c.States) == 0 {
		return []string{"no lattice states were created"}
	}
	if progress < 0 || progress >= len(c.States) {
		progress = 0
	}

	expected := make(map[string]bool)
	for _, st := range c.States[progress] {
		if st.Dot >= len(st.Rule.RHS) {
			continue
		}
		expected[formatSpec(st.Rule.RHS[st.Dot], st.Bindings)] = true
	}
	expectedList := make([]string, 0, len(expected))
	for s := range expected {
		expectedList = append(expectedList, s)
	}
	sort.Strings(expectedList)
	if len(expectedList) > 8 {
		expectedList = expectedList[:8]
	}

	where := c.surfaceAt(progress)
	var lines []string
	switch {
	case len(expectedList) > 0:
		lines = append(lines, fmt.Sprintf("grammar stalled at %s (vertex %d); expected: %s",
			where, progress, strings.Join(expectedList, ", ")))
	case progress == c.Lattice.Final:
		lines = append(lines, "grammar reached the end of the sentence but no start rule completed")
	default:
		lines = append(lines, fmt.Sprintf("grammar has no viable continuation at %s (vertex %d)", where, progress))
	}

	diagVertex := -1
	for _, d := range c.Diagnostics {
		if d.Vertex <= progress && d.Vertex > diagVertex {
			diagVertex = d.Vertex
		}
	}
	if diagVertex >= 0 {
		seen := make(map[string]bool)
		added := 0
		for _, d := range c.Diagnostics {
			if d.Vertex != diagVertex || seen[d.Message] {
				continue
			}
			seen[d.Message] = true
			lines = append(lines, "note: "+d.Message)
			added++
			if added >= 5 {
				break
			}
		}
	}
	return lines
}

func (c *Chart) surfaceAt(vertex int) string {
	if vertex == c.Lattice.Final {
		return "end of input"
	}
	seen := make(map[string]bool)
	for _, e := range c.Lattice.Edges[vertex] {
		seen[e.Token.Surface] = true
	}
	if len(seen) == 0 {
		return fmt.Sprintf("vertex %d", vertex)
	}
	vals := make([]string, 0, len(seen))
	for s := range seen {
		vals = append(vals, fmt.Sprintf("%q", s))
	}
	sort.Strings(vals)
	return strings.Join(vals, "/")
}

func ParseChunk(chunk SentenceChunk, g *Grammar, lex *Lexicon, startSymbol string) *ParseOutcome {
	lat := chunk.BuildLattice()
	c := newChart(lat, g, lex)
	c.run(startSymbol)
	out := c.outcome()
	out.StartSymbol = startSymbol
	out.UnknownWords = chunk.UnknownWords()
	return out
}

func ChooseStart(chunk SentenceChunk, g *Grammar) string {
	if chunk.HasTermPunct {
		return g.StartSymbol
	}
	if chunk.AllowFrag {
		return g.FragmentSymbol
	}
	return g.StartSymbol
}

func ParseChunkWithFallback(chunk SentenceChunk, g *Grammar, lex *Lexicon) *ParseOutcome {
	primary := ChooseStart(chunk, g)
	out := ParseChunk(chunk, g, lex, primary)
	if out.OK {
		return out
	}

	other := g.FragmentSymbol
	if primary == g.FragmentSymbol {
		other = g.StartSymbol
	}
	if !chunk.AllowFrag || other == primary {
		return out
	}

	alt := ParseChunk(chunk, g, lex, other)
	if alt.OK {
		return alt
	}
	if alt.Progress > out.Progress {
		return alt
	}
	if alt.Progress == out.Progress && len(out.StallPoints) == 0 && len(alt.StallPoints) > 0 {
		return alt
	}
	return out
}

type ChunkParse struct {
	Chunk     SentenceChunk
	Outcome   *ParseOutcome
	Recovered bool
}

func ParseChunkWithRecovery(chunk SentenceChunk, g *Grammar, lex *Lexicon) []ChunkParse {
	return parseChunkRecursive(chunk, g, lex, false)
}

func parseChunkRecursive(chunk SentenceChunk, g *Grammar, lex *Lexicon, partOfRecovery bool) []ChunkParse {
	out := ParseChunkWithFallback(chunk, g, lex)
	if out.OK {
		return []ChunkParse{{Chunk: chunk, Outcome: out, Recovered: partOfRecovery}}
	}

	var splits []int
	for i, u := range chunk.Units {
		if u.HasPeriod {
			splits = append(splits, i+1)
		}
	}

	// Prefer a valid prefix. This keeps an abbreviation-containing valid sentence
	// intact while isolating a broken sentence that follows it.
	for _, end := range splits {
		if end <= 0 || end >= len(chunk.Units) {
			continue
		}
		prefix := makeSubChunk(chunk, chunk.Units[:end])
		prefix.AllowFrag = false // a recovered prefix must be a real sentence
		pout := ParseChunkWithFallback(prefix, g, lex)
		if !pout.OK {
			continue
		}
		remainder := makeSubChunk(chunk, chunk.Units[end:])
		rest := parseChunkRecursive(remainder, g, lex, true)
		results := []ChunkParse{{Chunk: prefix, Outcome: pout, Recovered: true}}
		results = append(results, rest...)
		return results
	}

	// Otherwise prefer a valid suffix, isolating the broken prefix.
	for i := len(splits) - 1; i >= 0; i-- {
		end := splits[i]
		if end <= 0 || end >= len(chunk.Units) {
			continue
		}
		suffix := makeSubChunk(chunk, chunk.Units[end:])
		sout := ParseChunkWithFallback(suffix, g, lex)
		if !sout.OK {
			continue
		}
		prefix := makeSubChunk(chunk, chunk.Units[:end])
		prefix.AllowFrag = false
		pre := parseChunkRecursive(prefix, g, lex, true)
		results := append(pre, ChunkParse{Chunk: suffix, Outcome: sout, Recovered: true})
		return results
	}

	return []ChunkParse{{Chunk: chunk, Outcome: out, Recovered: partOfRecovery}}
}

func makeSubChunk(original SentenceChunk, units []lexUnit) SentenceChunk {
	unitsCopy := append([]lexUnit(nil), units...)
	hasTerm := chunkUnitsHaveTerminal(unitsCopy)
	return SentenceChunk{
		BlockKind:    original.BlockKind,
		BlockLine:    original.BlockLine,
		Units:        unitsCopy,
		AllowFrag:    original.AllowFrag || !hasTerm,
		HasTermPunct: hasTerm,
	}
}

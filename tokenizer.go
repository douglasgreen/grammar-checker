package main

import (
	"strings"
	"unicode"
)

type TokenKind int

const (
	TokenWord TokenKind = iota
	TokenPunct
)

type Token struct {
	Surface    string
	Norm       string
	Kind       TokenKind
	VirtualDot bool
	Entries    []LexEntry
	Unknown    bool
}

type LatticeEdge struct {
	From  int
	To    int
	Token Token
}

type Lattice struct {
	NumVertices int
	Final       int
	Edges       [][]LatticeEdge
}

// lexUnit represents one logical surface item before lattice expansion.
// A unit may be a single Token, or an ambiguous period-ending core with multiple interpretations.
type lexUnit struct {
	Surface            string
	IsPunct            bool
	HasPeriod          bool
	AmbiguousPeriod    bool
	NextStartsLower    bool
	Paths              [][]Token // 1..3 alternative token sequences for this unit
	SimpleToken        Token     // set when len(Paths) == 1 && len(Paths[0]) == 1
	UnambigSentenceEnd bool
}

type SentenceChunk struct {
	BlockKind    BlockKind
	BlockLine    int
	Units        []lexUnit
	AllowFrag    bool
	HasTermPunct bool
}

func (c SentenceChunk) SurfaceText() string {
	var b strings.Builder
	for i, u := range c.Units {
		if i > 0 {
			prev := c.Units[i-1]
			if !u.IsPunct && !isOpeningPunct(prev.Surface) {
				b.WriteByte(' ')
			} else if isOpeningPunct(u.Surface) && !isOpeningPunct(prev.Surface) {
				b.WriteByte(' ')
			}
		}
		b.WriteString(u.Surface)
	}
	return b.String()
}

func (c SentenceChunk) UnknownWords() []string {
	var unknown []string
	seen := make(map[string]bool)
	for _, u := range c.Units {
		for _, path := range u.Paths {
			for _, tok := range path {
				if tok.Kind == TokenWord && tok.Unknown && !seen[tok.Surface] {
					seen[tok.Surface] = true
					unknown = append(unknown, tok.Surface)
				}
			}
		}
	}
	return unknown
}

// BuildLattice expands the per-unit token alternatives into a DAG. Intermediate
// vertices are allocated before each unit's final boundary vertex so that every
// edge points from a lower vertex index to a higher one. This invariant lets the
// Earley chart be processed in simple vertex-index order.
func (c SentenceChunk) BuildLattice() *Lattice {
	lat := &Lattice{
		NumVertices: 1,
	}
	ensureEdges := func(n int) {
		for len(lat.Edges) < n {
			lat.Edges = append(lat.Edges, nil)
		}
	}

	cur := 0
	for _, u := range c.Units {
		type pathPlan struct {
			tokens        []Token
			intermediates []int
		}
		plans := make([]pathPlan, 0, len(u.Paths))
		for _, path := range u.Paths {
			if len(path) == 0 {
				continue
			}
			p := pathPlan{tokens: path}
			if len(path) > 1 {
				p.intermediates = make([]int, len(path)-1)
				for k := 0; k < len(path)-1; k++ {
					p.intermediates[k] = lat.NumVertices
					lat.NumVertices++
				}
			}
			plans = append(plans, p)
		}

		next := lat.NumVertices
		lat.NumVertices++
		ensureEdges(lat.NumVertices)

		for _, p := range plans {
			from := cur
			for k, tok := range p.tokens {
				to := next
				if k < len(p.tokens)-1 {
					to = p.intermediates[k]
				}
				lat.Edges[from] = append(lat.Edges[from], LatticeEdge{
					From:  from,
					To:    to,
					Token: tok,
				})
				from = to
			}
		}
		cur = next
	}
	ensureEdges(lat.NumVertices)
	lat.Final = cur
	return lat
}

func ChunkBlock(block Block, lex *Lexicon) []SentenceChunk {
	units := tokenizeBlockUnits(block.Text, lex)
	if len(units) == 0 {
		return nil
	}

	// Determine whether block as a whole is eligible for fragment parsing.
	blockIsFragEligible := block.Kind != BlockParagraph

	// Check if paragraph itself lacks any sentence-ending punctuation (e.g. standalone caption/title).
	hasAnyEndPunct := false
	for _, u := range units {
		if u.HasPeriod || u.Surface == "?" || u.Surface == "!" {
			hasAnyEndPunct = true
			break
		}
	}
	if !hasAnyEndPunct {
		blockIsFragEligible = true
	}

	var chunks []SentenceChunk
	start := 0
	i := 0
	for i < len(units) {
		u := units[i]
		if u.UnambigSentenceEnd || u.Surface == "?" || u.Surface == "!" {
			end := i + 1
			// Attach immediately following closing quotes/brackets to this sentence.
			for end < len(units) && isClosingWrapper(units[end].Surface) {
				end++
			}
			chunkUnits := units[start:end]
			chunks = append(chunks, SentenceChunk{
				BlockKind:    block.Kind,
				BlockLine:    block.Line,
				Units:        chunkUnits,
				AllowFrag:    blockIsFragEligible,
				HasTermPunct: true,
			})
			start = end
			i = end
			continue
		}
		i++
	}
	if start < len(units) {
		rem := units[start:]
		remHasTerm := chunkUnitsHaveTerminal(rem)
		chunks = append(chunks, SentenceChunk{
			BlockKind:    block.Kind,
			BlockLine:    block.Line,
			Units:        rem,
			AllowFrag:    blockIsFragEligible || !remHasTerm,
			HasTermPunct: remHasTerm,
		})
	}
	return chunks
}

func chunkUnitsHaveTerminal(units []lexUnit) bool {
	if len(units) == 0 {
		return false
	}
	last := units[len(units)-1]
	if last.HasPeriod || last.Surface == "?" || last.Surface == "!" {
		return true
	}
	if isClosingWrapper(last.Surface) && len(units) >= 2 {
		prev := units[len(units)-2]
		if prev.HasPeriod || prev.Surface == "?" || prev.Surface == "!" {
			return true
		}
	}
	return false
}

func tokenizeBlockUnits(text string, lex *Lexicon) []lexUnit {
	fields := strings.Fields(text)
	// First split any internal em-dashes, en-dashes, ellipses into separate raw pieces.
	var pieces []string
	for _, f := range fields {
		pieces = append(pieces, splitSpecialDelimiters(f)...)
	}

	// Build flat preliminary raw items (before period lattice expansion so we know NextStartsLower).
	type rawPiece struct {
		text    string
		isPunct bool
		isCore  bool
	}
	var prelim []rawPiece

	for _, p := range pieces {
		if p == "" {
			continue
		}
		if isStandaloneSpecialDelim(p) {
			prelim = append(prelim, rawPiece{text: p, isPunct: true})
			continue
		}

		// Peel leading wrapper punctuation.
		var leading []string
		for len(p) > 0 {
			if lex.HasExact(NormalizeText(p)) {
				break
			}
			runes := []rune(p)
			if len(runes) > 1 && isOpeningPunct(string(runes[0])) {
				leading = append(leading, string(runes[0]))
				p = string(runes[1:])
			} else {
				break
			}
		}

		// Peel trailing non-period punctuation (plus trailing '.' if it follows a closing wrapper like "(5 p.m.).").
		var trailingRev []string
		for len(p) > 0 {
			if lex.HasExact(NormalizeText(p)) {
				break
			}
			if strings.HasSuffix(p, "...") && len(p) > 3 {
				trailingRev = append(trailingRev, "...")
				p = p[:len(p)-3]
				continue
			}
			runes := []rune(p)
			if len(runes) <= 1 {
				break
			}
			last := runes[len(runes)-1]
			prev := runes[len(runes)-2]
			if last == '.' && isClosingWrapper(string(prev)) {
				trailingRev = append(trailingRev, ".")
				p = string(runes[:len(runes)-1])
				continue
			}
			if isTrailingPunctNoPeriod(string(last)) {
				trailingRev = append(trailingRev, string(last))
				p = string(runes[:len(runes)-1])
				continue
			}
			break
		}

		for _, lp := range leading {
			prelim = append(prelim, rawPiece{text: lp, isPunct: true})
		}
		if p != "" {
			if isSinglePunctToken(p) {
				prelim = append(prelim, rawPiece{text: p, isPunct: true})
			} else {
				prelim = append(prelim, rawPiece{text: p, isCore: true})
			}
		}
		for i := len(trailingRev) - 1; i >= 0; i-- {
			prelim = append(prelim, rawPiece{text: trailingRev[i], isPunct: true})
		}
	}

	units := make([]lexUnit, 0, len(prelim))
	for i, item := range prelim {
		if item.isPunct {
			tok := makePunctToken(item.text, lex)
			units = append(units, lexUnit{
				Surface:            item.text,
				IsPunct:            true,
				HasPeriod:          item.text == ".",
				Paths:              [][]Token{{tok}},
				SimpleToken:        tok,
				UnambigSentenceEnd: item.text == ".",
			})
			continue
		}

		nextStartsLower := false
		for j := i + 1; j < len(prelim); j++ {
			if prelim[j].isPunct {
				continue
			}
			r := []rune(prelim[j].text)
			if len(r) > 0 && unicode.IsLower(r[0]) {
				nextStartsLower = true
			}
			break
		}

		if strings.HasSuffix(item.text, ".") && len(item.text) > 1 {
			units = append(units, buildPeriodUnit(item.text, nextStartsLower, lex))
			continue
		}

		toks, _ := resolveWordTokens(item.text, lex)
		u := lexUnit{
			Surface: item.text,
			Paths:   [][]Token{toks},
		}
		if len(toks) == 1 {
			u.SimpleToken = toks[0]
		}
		units = append(units, u)
	}
	return units
}

func buildPeriodUnit(raw string, nextStartsLower bool, lex *Lexicon) lexUnit {
	normCore := NormalizeText(raw)
	stemRaw := raw[:len(raw)-1]
	abbrEntries, isAbbr := lex.Lookup(normCore)
	stemToks, stemKnown := resolveWordTokens(stemRaw, lex)

	u := lexUnit{
		Surface:         raw,
		HasPeriod:       true,
		NextStartsLower: nextStartsLower,
	}

	dotTok := makePunctToken(".", lex)
	virtDotTok := dotTok
	virtDotTok.VirtualDot = true

	if isAbbr {
		u.AmbiguousPeriod = true
		abbrTok := Token{
			Surface: raw,
			Norm:    normCore,
			Kind:    TokenWord,
			Entries: abbrEntries,
		}
		// Path 1: mid-sentence abbreviation
		u.Paths = append(u.Paths, []Token{abbrTok})
		// Path 2: sentence-final abbreviation sharing the dot (skip if next word is lowercase alphabetic)
		if !nextStartsLower {
			u.Paths = append(u.Paths, []Token{abbrTok, virtDotTok})
		}
		// Path 3: if stem is also a known regular word (e.g., "no." vs "no" + ".")
		if stemKnown {
			path3 := append([]Token{}, stemToks...)
			path3 = append(path3, dotTok)
			u.Paths = append(u.Paths, path3)
		}
		return u
	}

	if stemKnown {
		path := append([]Token{}, stemToks...)
		path = append(path, dotTok)
		u.Paths = [][]Token{path}
		u.UnambigSentenceEnd = true
		return u
	}

	// Unknown word ending in '.'
	// If stem contains an internal dot (e.g. "x.y."), report whole token as unknown abbreviation.
	if strings.ContainsRune(stemRaw, '.') {
		u.AmbiguousPeriod = true
		unkAbbr := Token{
			Surface: raw,
			Norm:    normCore,
			Kind:    TokenWord,
			Unknown: true,
		}
		u.Paths = append(u.Paths, []Token{unkAbbr})
		if !nextStartsLower {
			u.Paths = append(u.Paths, []Token{unkAbbr, virtDotTok})
		}
		return u
	}

	path := append([]Token{}, stemToks...)
	path = append(path, dotTok)
	u.Paths = [][]Token{path}
	u.UnambigSentenceEnd = true
	return u
}

func resolveWordTokens(raw string, lex *Lexicon) ([]Token, bool) {
	norm := NormalizeText(raw)
	if entries, ok := lex.Lookup(norm); ok {
		return []Token{{
			Surface: raw,
			Norm:    norm,
			Kind:    TokenWord,
			Entries: entries,
		}}, true
	}

	// Check apostrophe clitics/contractions using rune indexing (UTF-8 safe).
	cleanRaw := strings.ReplaceAll(raw, "’", "'")
	cleanRaw = strings.ReplaceAll(cleanRaw, "‘", "'")
	runes := []rune(cleanRaw)
	for idx, r := range runes {
		if r != '\'' {
			continue
		}
		// Pattern 1: French/Italian prefix elision: l' + homme
		if idx+1 < len(runes) {
			p1Raw := string(runes[:idx+1])
			p2Raw := string(runes[idx+1:])
			p1Norm := NormalizeText(p1Raw)
			p2Norm := NormalizeText(p2Raw)
			if e1, ok1 := lex.Lookup(p1Norm); ok1 {
				if e2, ok2 := lex.Lookup(p2Norm); ok2 {
					return []Token{
						{Surface: p1Raw, Norm: p1Norm, Kind: TokenWord, Entries: e1},
						{Surface: p2Raw, Norm: p2Norm, Kind: TokenWord, Entries: e2},
					}, true
				}
			}
		}
		// Pattern 2: English possessive/contraction: john + 's, we + 're
		if idx > 0 {
			s1Raw := string(runes[:idx])
			s2Raw := string(runes[idx:])
			s1Norm := NormalizeText(s1Raw)
			s2Norm := NormalizeText(s2Raw)
			if e1, ok1 := lex.Lookup(s1Norm); ok1 {
				if e2, ok2 := lex.Lookup(s2Norm); ok2 {
					return []Token{
						{Surface: s1Raw, Norm: s1Norm, Kind: TokenWord, Entries: e1},
						{Surface: s2Raw, Norm: s2Norm, Kind: TokenWord, Entries: e2},
					}, true
				}
			}
		}
		// Pattern 3: English n't contraction: do + n't
		if idx > 1 && strings.HasSuffix(cleanRaw, "n't") {
			p1Raw := string(runes[:idx-1])
			p2Raw := string(runes[idx-1:])
			p1Norm := NormalizeText(p1Raw)
			p2Norm := NormalizeText(p2Raw)
			if e1, ok1 := lex.Lookup(p1Norm); ok1 {
				if e2, ok2 := lex.Lookup(p2Norm); ok2 {
					return []Token{
						{Surface: p1Raw, Norm: p1Norm, Kind: TokenWord, Entries: e1},
						{Surface: p2Raw, Norm: p2Norm, Kind: TokenWord, Entries: e2},
					}, true
				}
			}
		}
	}

	return []Token{{
		Surface: raw,
		Norm:    norm,
		Kind:    TokenWord,
		Unknown: true,
	}}, false
}

func isOpeningPunct(s string) bool {
	if s == "" {
		return false
	}
	r := []rune(s)[0]
	switch r {
	case '(', '[', '{', '<', '«', '‹', '“', '‘', '¡', '¿', '"', '\'':
		return true
	}
	return false
}

func isClosingWrapper(s string) bool {
	if s == "" {
		return false
	}
	runes := []rune(s)
	if len(runes) != 1 {
		return false
	}
	switch runes[0] {
	case ')', ']', '}', '>', '»', '›', '”', '’', '"', '\'':
		return true
	}
	return false
}

func isTrailingPunctNoPeriod(s string) bool {
	if s == "" {
		return false
	}
	r := []rune(s)[0]
	switch r {
	case ',', ';', ':', '!', '?', ')', ']', '}', '>', '»', '›', '”', '’', '"', '\'', '%', '…', '–', '—':
		return true
	}
	return false
}

func isSinglePunctToken(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !unicode.IsPunct(r) && !unicode.IsSymbol(r) {
			return false
		}
	}
	return true
}

func splitSpecialDelimiters(s string) []string {
	var pieces []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			pieces = append(pieces, cur.String())
			cur.Reset()
		}
	}
	for _, r := range s {
		switch r {
		case '—', '–', '…':
			flush()
			pieces = append(pieces, string(r))
		default:
			cur.WriteRune(r)
		}
	}
	flush()
	return pieces
}

func isStandaloneSpecialDelim(s string) bool {
	switch s {
	case "—", "–", "…", "...":
		return true
	}
	return false
}

func makePunctToken(text string, lex *Lexicon) Token {
	norm := NormalizeText(text)
	tok := Token{
		Surface: text,
		Norm:    norm,
		Kind:    TokenPunct,
	}
	if entries, ok := lex.Lookup(norm); ok {
		tok.Entries = entries
	}
	return tok
}

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTemp(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return path
}

func mustLoadExamples(t *testing.T, lang string) (*Grammar, *Lexicon) {
	t.Helper()
	lex, err := LoadLexicon(filepath.Join("examples", lang+".csv"))
	if err != nil {
		t.Fatalf("load lexicon: %v", err)
	}
	g, err := LoadGrammar(filepath.Join("examples", lang+".grammar"))
	if err != nil {
		t.Fatalf("load grammar: %v", err)
	}
	return g, lex
}

func parseTextResults(t *testing.T, g *Grammar, lex *Lexicon, text string) []ChunkParse {
	t.Helper()
	blocks := ExtractMarkdownBlocksFromString(text)
	var results []ChunkParse
	for _, block := range blocks {
		for _, chunk := range ChunkBlock(block, lex) {
			results = append(results, ParseChunkWithRecovery(chunk, g, lex)...)
		}
	}
	return results
}

func requireParsed(t *testing.T, g *Grammar, lex *Lexicon, text string) *ParseOutcome {
	t.Helper()
	results := parseTextResults(t, g, lex, text)
	if len(results) != 1 {
		t.Fatalf("expected 1 parse result for %q, got %d (%s)", text, len(results), describeResults(results))
	}
	if !results[0].Outcome.OK {
		t.Fatalf("expected %q to parse, got failure: %v", text, results[0].Outcome.StallPoints)
	}
	return results[0].Outcome
}

func requireFailure(t *testing.T, g *Grammar, lex *Lexicon, text string) *ParseOutcome {
	t.Helper()
	results := parseTextResults(t, g, lex, text)
	if len(results) != 1 {
		t.Fatalf("expected 1 parse result for %q, got %d (%s)", text, len(results), describeResults(results))
	}
	if results[0].Outcome.OK {
		t.Fatalf("expected %q to fail, but it parsed", text)
	}
	return results[0].Outcome
}

func describeResults(results []ChunkParse) string {
	var parts []string
	for _, r := range results {
		status := "FAIL"
		if r.Outcome.OK {
			status = "OK"
		}
		parts = append(parts, status+":"+r.Chunk.SurfaceText())
	}
	return strings.Join(parts, " | ")
}

func findLeaf(node *ParseNode, surface string) *ParseNode {
	if node == nil {
		return nil
	}
	if node.Token != nil {
		if NormalizeText(node.Token.Surface) == NormalizeText(surface) ||
			node.Token.Norm == NormalizeText(surface) {
			return node
		}
	}
	for _, child := range node.Children {
		if found := findLeaf(child, surface); found != nil {
			return found
		}
	}
	return nil
}

func TestLexiconFeaturesHomographsAndNumbers(t *testing.T) {
	csv := "word,pos,number,type\n" +
		"casa,NOUN,sg,\n" +
		"casa,VERB,,\n" +
		"__NUMBER__,NUM,,\n" +
		"Dr.,PROPN,sg,title\n"
	path := writeTemp(t, "lex.csv", csv)
	lex, err := LoadLexicon(path)
	if err != nil {
		t.Fatal(err)
	}
	entries, ok := lex.Lookup("casa")
	if !ok || len(entries) != 2 {
		t.Fatalf("expected two homographs for casa, got %#v", entries)
	}
	if entries[0].POS == entries[1].POS {
		t.Fatalf("expected distinct POS values, got %s and %s", entries[0].POS, entries[1].POS)
	}
	nums, ok := lex.Lookup("42")
	if !ok || len(nums) != 1 || nums[0].POS != "NUM" {
		t.Fatalf("numeric fallback failed: %#v", nums)
	}
	if _, ok := lex.Lookup("12."); ok {
		t.Fatal("tokens ending in a period must not use the numeric fallback")
	}
	if !lex.HasExact("dr.") {
		t.Fatal("case-insensitive lookup of Dr. failed")
	}
	if NormalizeText("L’HOMME") != "l'homme" {
		t.Fatalf("apostrophe/case normalization failed: %q", NormalizeText("L’HOMME"))
	}
	if got := CanonicalFeatures(map[string]string{"number": "pl", "case": "nom"}); got != "case=nom, number=pl" {
		t.Fatalf("canonical features not sorted: %q", got)
	}
}

func TestGrammarDirectivesAlternativesAndConstraints(t *testing.T) {
	grammar := `
%language Testish
%start S
%fragment F

# comment after a rule
S -> NP[case=nom|acc, number=?n] V[number=?n]
S -> "?" "!"
F -> NP
NP[case=?c, number=?n] -> NOUN[case=?c, number=?n]
V[number=?n] -> W[number=?n]
W[number=?n] -> "walks" | "walk"
`
	path := writeTemp(t, "test.grammar", grammar)
	g, err := LoadGrammar(path)
	if err != nil {
		t.Fatal(err)
	}
	if g.Language != "Testish" || g.StartSymbol != "S" || g.FragmentSymbol != "F" {
		t.Fatalf("directives not loaded: %+v", g)
	}
	if len(g.Rules) != 7 {
		t.Fatalf("expected 7 alternatives, got %d", len(g.Rules))
	}
	var sRule *Rule
	for _, r := range g.Rules {
		if r.LHS.Name == "S" && len(r.RHS) == 2 && !r.RHS[0].IsLiteral {
			sRule = r
			break
		}
	}
	if sRule == nil {
		t.Fatal("S rule not found")
	}
	np := sRule.RHS[0]
	if len(np.Constraints) != 2 {
		t.Fatalf("expected 2 constraints, got %#v", np.Constraints)
	}
	if np.Constraints[0].Key != "case" || np.Constraints[0].Op != "=" || len(np.Constraints[0].Allowed) != 2 {
		t.Fatalf("disjunction constraint not parsed: %#v", np.Constraints[0])
	}
	if !np.Constraints[1].IsVar || np.Constraints[1].VarName != "?n" {
		t.Fatalf("variable constraint not parsed: %#v", np.Constraints[1])
	}
	litRule := g.RulesByLHS["S"][1]
	if !litRule.RHS[0].IsLiteral || litRule.RHS[0].Name != "?" {
		t.Fatalf("quoted literal not parsed: %#v", litRule.RHS)
	}
}

func TestMarkdownExtraction(t *testing.T) {
	src := `---
title: ignored
---

# Heading *one*

Paragraph with **bold**, ~~old~~, [link](https://example.com), <span>HTML</span>, &amp; and \*.

Setext Heading
===

` + "`inline code only`" + `

![image](image.png)

- item one
- item [two](https://example.com)

| A | B |
| --- | --- |
| c | d |

<!-- a comment -->
` + "```go\ncode\n```" + `
    indented code line
***
`
	blocks := ExtractMarkdownBlocksFromString(src)
	var headings, listItems, cells []string
	var paragraphs []string
	for _, b := range blocks {
		switch b.Kind {
		case BlockHeading:
			headings = append(headings, b.Text)
		case BlockListItem:
			listItems = append(listItems, b.Text)
		case BlockTableCell:
			cells = append(cells, b.Text)
		default:
			paragraphs = append(paragraphs, b.Text)
		}
	}
	if len(headings) != 2 || headings[0] != "Heading one" || headings[1] != "Setext Heading" {
		t.Fatalf("headings: %#v", headings)
	}
	if len(paragraphs) != 1 {
		t.Fatalf("expected one paragraph, got %#v", paragraphs)
	}
	if paragraphs[0] != "Paragraph with bold, old, link, HTML, & and *." {
		t.Fatalf("inline markdown not stripped: %q", paragraphs[0])
	}
	if len(listItems) != 2 || listItems[0] != "item one" || listItems[1] != "item two" {
		t.Fatalf("list items: %#v", listItems)
	}
	wantCells := []string{"A", "B", "c", "d"}
	if len(cells) != len(wantCells) {
		t.Fatalf("table cells: %#v", cells)
	}
	for i := range wantCells {
		if cells[i] != wantCells[i] {
			t.Fatalf("table cells: %#v", cells)
		}
	}
}

func TestTokenizerAbbreviationLatticeAndClitics(t *testing.T) {
	_, lex := mustLoadExamples(t, "en")

	blocks := ExtractMarkdownBlocksFromString("Dr. Smith arrived at 5 p.m. She had finished her work.")
	chunks := ChunkBlock(blocks[0], lex)
	if len(chunks) != 1 {
		t.Fatalf("abbreviation periods should not split the block; got %d chunks", len(chunks))
	}
	chunk := chunks[0]
	var dr, pm *lexUnit
	for i := range chunk.Units {
		switch chunk.Units[i].Surface {
		case "Dr.":
			dr = &chunk.Units[i]
		case "p.m.":
			pm = &chunk.Units[i]
		}
	}
	if dr == nil || pm == nil {
		t.Fatalf("expected Dr. and p.m. units, got %v", chunk.SurfaceText())
	}
	if dr.UnambigSentenceEnd || len(dr.Paths) != 2 {
		t.Fatalf("Dr. should be ambiguous with two paths: %#v", dr.Paths)
	}
	if len(dr.Paths[1]) != 2 || !dr.Paths[1][1].VirtualDot {
		t.Fatalf("Dr. sentence-final path should include a virtual dot")
	}
	if len(pm.Paths) != 2 || !pm.Paths[1][1].VirtualDot {
		t.Fatalf("p.m. should have a virtual-dot path")
	}

	// A lowercase continuation removes the sentence-final abbreviation path.
	blocks = ExtractMarkdownBlocksFromString("We left at 5 p.m. for Rome.")
	chunk = ChunkBlock(blocks[0], lex)[0]
	for _, u := range chunk.Units {
		if u.Surface == "p.m." {
			if len(u.Paths) != 1 {
				t.Fatalf("p.m. before lowercase should have only the mid-sentence path: %#v", u.Paths)
			}
			if u.Paths[0][0].VirtualDot {
				t.Fatal("mid-sentence abbreviation path must not carry a virtual dot")
			}
		}
	}

	// Path 3: no. as abbreviation, no. + virtual dot, or no + real period.
	blocks = ExtractMarkdownBlocksFromString("The answer is no.")
	chunk = ChunkBlock(blocks[0], lex)[0]
	var noUnit *lexUnit
	for i := range chunk.Units {
		if chunk.Units[i].Surface == "no." {
			noUnit = &chunk.Units[i]
		}
	}
	if noUnit == nil || len(noUnit.Paths) != 3 {
		t.Fatalf("expected three no. paths, got %#v", noUnit)
	}
	last := noUnit.Paths[2]
	if len(last) != 2 || last[0].Norm != "no" || last[1].VirtualDot || last[1].Norm != "." {
		t.Fatalf("third no. path should be no + real period: %#v", last)
	}

	// Apostrophe clitic splitting.
	blocks = ExtractMarkdownBlocksFromString("John's book is new.")
	chunk = ChunkBlock(blocks[0], lex)[0]
	var possessive *lexUnit
	for i := range chunk.Units {
		if chunk.Units[i].Surface == "John's" {
			possessive = &chunk.Units[i]
		}
	}
	if possessive == nil || len(possessive.Paths) != 1 || len(possessive.Paths[0]) != 2 {
		t.Fatalf("John's should split into two tokens: %#v", possessive)
	}
	if possessive.Paths[0][0].Norm != "john" || possessive.Paths[0][1].Norm != "'s" {
		t.Fatalf("unexpected John's split: %#v", possessive.Paths[0])
	}

	blocks = ExtractMarkdownBlocksFromString("They don't walk.")
	chunk = ChunkBlock(blocks[0], lex)[0]
	var negative *lexUnit
	for i := range chunk.Units {
		if chunk.Units[i].Surface == "don't" {
			negative = &chunk.Units[i]
		}
	}
	if negative == nil || len(negative.Paths) != 1 || len(negative.Paths[0]) != 2 {
		t.Fatalf("don't should split into do + n't: %#v", negative)
	}
	if negative.Paths[0][0].Norm != "do" || negative.Paths[0][1].Norm != "n't" {
		t.Fatalf("unexpected don't split: %#v", negative.Paths[0])
	}

	// The lattice must be topologically ordered even for multi-token paths.
	lat := chunk.BuildLattice()
	for from, edges := range lat.Edges {
		for _, edge := range edges {
			if from >= edge.To {
				t.Fatalf("edge not topologically ordered: %d -> %d", from, edge.To)
			}
		}
	}
	if lat.Final != lat.NumVertices-1 {
		t.Fatalf("final vertex = %d, NumVertices = %d", lat.Final, lat.NumVertices)
	}
}

func TestTokenizerFrenchElision(t *testing.T) {
	csv := "word,pos\nl',PART\nhomme,NOUN\n"
	path := writeTemp(t, "fr.csv", csv)
	lex, err := LoadLexicon(path)
	if err != nil {
		t.Fatal(err)
	}
	toks, ok := resolveWordTokens("l'homme", lex)
	if !ok || len(toks) != 2 {
		t.Fatalf("expected l' + homme split, got %#v (ok=%v)", toks, ok)
	}
	if toks[0].Norm != "l'" || toks[1].Norm != "homme" {
		t.Fatalf("unexpected split: %#v", toks)
	}
}

func TestEnglishExample(t *testing.T) {
	g, lex := mustLoadExamples(t, "en")

	for _, sentence := range []string{
		"The quick brown fox jumps over the lazy dog.",
		"It handles abbreviations such as Dr. Smith and p.m.",
		"The lexicon supports homographs such as books and runs.",
		"The parser recognized 42 tokens in 3 sentences.",
		"The parser ignores comments and code blocks.",
		"John's book is new.",
		"They don't walk.",
		"Can the parser handle abbreviations such as Dr. Smith and p.m.?",
		"Links are ignored.",
	} {
		requireParsed(t, g, lex, sentence)
	}

	out := requireParsed(t, g, lex, "Dr. Smith arrived at 5 p.m. She had finished her work.")
	if out.SentenceCount != 2 || out.VirtualDotCount != 1 {
		t.Fatalf("expected 2 sentences and 1 virtual period, got %d/%d", out.SentenceCount, out.VirtualDotCount)
	}

	out = requireParsed(t, g, lex, "The answer is no.")
	no := findLeaf(out.Tree, "no")
	if no == nil || no.Entry == nil || no.Entry.POS != "ADV" || no.Entry.Features["type"] != "answer" {
		t.Fatalf("no. should be disambiguated as ADV, got %#v", no)
	}
	if findLeaf(out.Tree, "no.") != nil {
		t.Fatal("the abbreviation interpretation must not win for 'no.'")
	}

	out = requireParsed(t, g, lex, "John's book is new.")
	if findLeaf(out.Tree, "john") == nil || findLeaf(out.Tree, "'s") == nil {
		t.Fatal("possessive clitic was not preserved in the parse tree")
	}

	out = requireFailure(t, g, lex, "The cats is sleeping.")
	if len(out.UnknownWords) != 0 {
		t.Fatalf("agreement error should not create unknown words: %#v", out.UnknownWords)
	}
	if len(out.StallPoints) == 0 {
		t.Fatal("expected grammar stall information")
	}
	if !strings.Contains(strings.Join(out.StallPoints, "\n"), "cannot satisfy") {
		t.Fatalf("expected a feature-conflict note, got %v", out.StallPoints)
	}

	out = requireFailure(t, g, lex, "The florp sleeps.")
	if len(out.UnknownWords) != 1 || out.UnknownWords[0] != "florp" {
		t.Fatalf("expected florp as an unknown word, got %#v", out.UnknownWords)
	}
}

func TestEsperantoExample(t *testing.T) {
	g, lex := mustLoadExamples(t, "eo")

	for _, sentence := range []string{
		"La rapida bruna vulpo saltas super la mallaborema hundo.",
		"Doktoro Zamenhof alvenis hieraŭ.",
		"La gramatiko uzas akordigon de numero kaj kazo.",
		"Ĝi komprenas frazojn kun multaj adjektivoj.",
		"La biblioteko enhavas 250 librojn.",
		"Ni legos la novan gramatikon morgaŭ.",
		"La gramatiko kaj la vortaro estas utilaj.",
		"La listo enhavas domon, libron kaj k.t.p.",
		"La domoj estas belaj.",
		"La granda domo estas bela.",
		"Mi ne legas la libron.",
		"Citaĵo estas analizata.",
		"Ligiloj estas ignorataj.",
		"Ĉu la parsero komprenas la anglan lingvon?",
		"Kiu legis la libron?",
		"Se mi havus tempon, mi legus la libron.",
		"Legu la libron!",
	} {
		requireParsed(t, g, lex, sentence)
	}

	out := requireParsed(t, g, lex, "La listo enhavas domon, libron kaj k.t.p.")
	if out.VirtualDotCount != 1 {
		t.Fatalf("expected one virtual period for sentence-final k.t.p., got %d", out.VirtualDotCount)
	}
	if findLeaf(out.Tree, "k.t.p.") == nil {
		t.Fatal("k.t.p. leaf missing from parse tree")
	}

	out = requireParsed(t, g, lex, "La biblioteko enhavas 250 librojn.")
	num := findLeaf(out.Tree, "250")
	if num == nil || num.Entry == nil || num.Entry.POS != "NUM" {
		t.Fatalf("numeric fallback did not produce a NUM leaf: %#v", num)
	}

	out = requireFailure(t, g, lex, "La granda domoj estas belaj.")
	if len(out.UnknownWords) != 0 {
		t.Fatalf("agreement error should not create unknown words: %#v", out.UnknownWords)
	}
	if !strings.Contains(strings.Join(out.StallPoints, "\n"), "cannot satisfy") {
		t.Fatalf("expected an agreement note, got %v", out.StallPoints)
	}

	// Accusative case is required in object position.
	requireFailure(t, g, lex, "La gramatiko uzas la granda domo.")
}

func TestChunkRecovery(t *testing.T) {
	g, lex := mustLoadExamples(t, "en")

	results := parseTextResults(t, g, lex, "Dr. Smith arrived at 5 p.m. The cats is sleeping.")
	if len(results) != 2 {
		t.Fatalf("expected prefix recovery into 2 segments, got %d: %s", len(results), describeResults(results))
	}
	if !results[0].Outcome.OK || !results[0].Recovered {
		t.Fatalf("expected recovered valid prefix, got %+v", results[0].Outcome)
	}
	if !strings.HasPrefix(results[0].Chunk.SurfaceText(), "Dr. Smith") {
		t.Fatalf("prefix recovery split at Dr. unexpectedly: %q", results[0].Chunk.SurfaceText())
	}
	if results[1].Outcome.OK {
		t.Fatalf("expected broken remainder to fail, got %q", results[1].Chunk.SurfaceText())
	}

	results = parseTextResults(t, g, lex, "The cats is sleeping at 5 p.m. She left.")
	if len(results) != 2 {
		t.Fatalf("expected suffix recovery into 2 segments, got %d: %s", len(results), describeResults(results))
	}
	if results[0].Outcome.OK {
		t.Fatalf("expected broken prefix to fail, got %q", results[0].Chunk.SurfaceText())
	}
	if !results[1].Outcome.OK || !results[1].Recovered {
		t.Fatalf("expected recovered valid suffix, got %+v", results[1].Outcome)
	}
}

func TestNullableRules(t *testing.T) {
	grammar := `
%start S
S -> A "b"
A -> ε
A -> "a"
`
	grammarPath := writeTemp(t, "nullable.grammar", grammar)
	g, err := LoadGrammar(grammarPath)
	if err != nil {
		t.Fatal(err)
	}
	lexPath := writeTemp(t, "nullable.csv", "word,pos\na,X\nb,X\n")
	lex, err := LoadLexicon(lexPath)
	if err != nil {
		t.Fatal(err)
	}

	requireParsed(t, g, lex, "b")
	requireParsed(t, g, lex, "a b")
	requireFailure(t, g, lex, "a a b")
}

func TestFeatureDisjunctionAndNegation(t *testing.T) {
	grammar := `
%start S
S -> NP[case=nom|acc, number=?n] V[number=?n]
S -> VERB[form!=inf]
NP[case=?c, number=?n] -> NOUN[case=?c, number=?n]
V[number=?n] -> VERB[number=?n]
`
	grammarPath := writeTemp(t, "features.grammar", grammar)
	g, err := LoadGrammar(grammarPath)
	if err != nil {
		t.Fatal(err)
	}
	lexPath := writeTemp(t, "features.csv", "word,pos,case,number,form\nn,NOUN,nom,sg,\nx,NOUN,dat,sg,\nv,VERB,,sg,\nw,VERB,,,inf\n")
	lex, err := LoadLexicon(lexPath)
	if err != nil {
		t.Fatal(err)
	}

	requireParsed(t, g, lex, "n v")
	requireParsed(t, g, lex, "v") // form is blank, so the negative constraint is a wildcard
	requireFailure(t, g, lex, "x v")
	requireFailure(t, g, lex, "w") // form=inf is explicitly excluded
}

func TestAbbreviationRankingPrefersRealPeriod(t *testing.T) {
	// Both the abbreviation path (no. + virtual period) and the stem path
	// (no + real period) can parse; the real period must win.
	grammar := `
%start S
S -> W "."
W -> ADV
W -> ABBR
`
	grammarPath := writeTemp(t, "rank-virtual.grammar", grammar)
	g, err := LoadGrammar(grammarPath)
	if err != nil {
		t.Fatal(err)
	}
	lexPath := writeTemp(t, "rank-virtual.csv", "word,pos\nno,ADV\nno.,ABBR\n")
	lex, err := LoadLexicon(lexPath)
	if err != nil {
		t.Fatal(err)
	}
	out := requireParsed(t, g, lex, "no.")
	if out.VirtualDotCount != 0 {
		t.Fatalf("expected the real period path, got %d virtual periods", out.VirtualDotCount)
	}
	leaf := findLeaf(out.Tree, "no")
	if leaf == nil || leaf.Entry == nil || leaf.Entry.POS != "ADV" {
		t.Fatalf("expected no as ADV, got %#v", leaf)
	}
}

func TestAbbreviationRankingPrefersFewerSentences(t *testing.T) {
	// "Dr. Smith left." can parse as one sentence or as "Dr." + "Smith left.".
	// The one-sentence parse must win.
	grammar := `
%start Text
Text -> Sentence
Text -> Sentence Text
Sentence -> W "."
Sentence -> W W "."
Sentence -> W W W "."
W -> ABBR
W -> NOUN
`
	grammarPath := writeTemp(t, "rank-sentences.grammar", grammar)
	g, err := LoadGrammar(grammarPath)
	if err != nil {
		t.Fatal(err)
	}
	lexPath := writeTemp(t, "rank-sentences.csv", "word,pos\ndr.,ABBR\nsmith,NOUN\nleft,NOUN\n")
	lex, err := LoadLexicon(lexPath)
	if err != nil {
		t.Fatal(err)
	}
	out := requireParsed(t, g, lex, "Dr. Smith left.")
	if out.SentenceCount != 1 || out.VirtualDotCount != 0 {
		t.Fatalf("expected one sentence and no virtual period, got %d/%d", out.SentenceCount, out.VirtualDotCount)
	}
}

func TestWordStatisticsDisambiguation(t *testing.T) {
	g, lex := mustLoadExamples(t, "en")
	stats := make(map[string]*WordStat)

	for _, sentence := range []string{
		"The lexicon supports homographs such as books and runs.",
		"The answer is no.",
		"The parser recognized 42 tokens.",
		"John's book is new.",
	} {
		out := requireParsed(t, g, lex, sentence)
		collectWordStats(out.Tree, stats)
	}

	find := func(word, pos string) *WordStat {
		for _, s := range stats {
			if s.Word == word && s.POS == pos {
				return s
			}
		}
		return nil
	}
	if find("books", "NOUN") == nil {
		t.Fatal("books should be disambiguated as NOUN in the sample")
	}
	if find("books", "VERB") != nil {
		t.Fatal("books should not also be counted as VERB")
	}
	if s := find("no", "ADV"); s == nil || s.Features != "type=answer" {
		t.Fatalf("no should be ADV type=answer, got %#v", s)
	}
	if find("42", "NUM") == nil {
		t.Fatal("numeric fallback should be reported with its surface form")
	}
	if find("john", "PROPN") == nil || find("'s", "PART") == nil {
		t.Fatalf("possessive clitic split missing from word statistics: %#v", stats)
	}
}

func TestSampleDocuments(t *testing.T) {
	cases := []struct {
		lang      string
		file      string
		wantOK    int
		wantFail  int
		failTexts []string
	}{
		{
			lang: "en", file: "examples/sample_en.md",
			wantOK: 23, wantFail: 1,
			failTexts: []string{"The cats is sleeping."},
		},
		{
			lang: "eo", file: "examples/sample_eo.md",
			wantOK: 21, wantFail: 1,
			failTexts: []string{"La granda domoj estas belaj."},
		},
	}

	for _, tc := range cases {
		g, lex := mustLoadExamples(t, tc.lang)
		blocks, err := ExtractMarkdownBlocks(tc.file)
		if err != nil {
			t.Fatalf("%s: %v", tc.file, err)
		}
		var okCount, failCount int
		var failed []string
		for _, block := range blocks {
			for _, chunk := range ChunkBlock(block, lex) {
				for _, result := range ParseChunkWithRecovery(chunk, g, lex) {
					if result.Outcome.OK {
						okCount++
					} else {
						failCount++
						failed = append(failed, result.Chunk.SurfaceText())
					}
				}
			}
		}
		if okCount != tc.wantOK || failCount != tc.wantFail {
			t.Fatalf("%s: got %d ok / %d failed, want %d ok / %d failed (%v)",
				tc.file, okCount, failCount, tc.wantOK, tc.wantFail, failed)
		}
		for _, want := range tc.failTexts {
			found := false
			for _, got := range failed {
				if got == want {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("%s: expected intentional failure %q, got %v", tc.file, want, failed)
			}
		}
	}
}

func TestFoundExamplesFiles(t *testing.T) {
	for _, name := range []string{
		"examples/en.csv", "examples/en.grammar", "examples/sample_en.md",
		"examples/eo.csv", "examples/eo.grammar", "examples/sample_eo.md",
	} {
		if _, err := os.Stat(name); err != nil {
			t.Fatalf("missing example file %s: %v", name, err)
		}
	}
}

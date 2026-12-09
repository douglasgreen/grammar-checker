package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"text/tabwriter"
)

type WordStat struct {
	Word     string
	POS      string
	Features string
	Count    int
}

type runStats struct {
	chunks    int
	ok        int
	failed    int
	recovered int
}

func main() {
	lexPath := flag.String("lexicon", "", "CSV lexicon file (required)")
	grammarPath := flag.String("grammar", "", "grammar file (required)")
	showTree := flag.Bool("tree", false, "print the best parse tree for each successful chunk")
	strict := flag.Bool("strict", false, "exit with status 1 if any chunk fails to parse")
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "Usage: %s -lexicon <file.csv> -grammar <file.grammar> [flags] [document.md ...]\n\n", os.Args[0])
		fmt.Fprintln(flag.CommandLine.Output(), "Parses Markdown prose with a multilingual feature-augmented Earley parser.")
		fmt.Fprintln(flag.CommandLine.Output(), "If no document files are given, Markdown is read from standard input.")
		fmt.Fprintln(flag.CommandLine.Output())
		flag.PrintDefaults()
	}
	flag.Parse()

	if *lexPath == "" || *grammarPath == "" {
		flag.Usage()
		os.Exit(2)
	}

	lex, err := LoadLexicon(*lexPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	grammar, err := LoadGrammar(*grammarPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	entryCount := 0
	for _, entries := range lex.Entries {
		entryCount += len(entries)
	}
	language := grammar.Language
	if language == "" {
		language = "unknown"
	}
	fmt.Printf("Language: %s\n", language)
	fmt.Printf("Grammar:  %s (%d rules, start %s, fragment %s)\n",
		*grammarPath, len(grammar.Rules), grammar.StartSymbol, grammar.FragmentSymbol)
	fmt.Printf("Lexicon:  %s (%d word forms, %d entries)\n", *lexPath, len(lex.Entries), entryCount)
	fmt.Println()

	stats := make(map[string]*WordStat)
	run := &runStats{}
	var allUnknown []string
	seenUnknown := make(map[string]bool)

	processBlocks := func(label string, blocks []Block) {
		fmt.Printf("=== %s ===\n", label)
		for _, block := range blocks {
			chunks := ChunkBlock(block, lex)
			if len(chunks) == 0 {
				continue
			}
			fmt.Printf("[line %d] %s\n", block.Line, block.Kind.String())
			for _, chunk := range chunks {
				results := ParseChunkWithRecovery(chunk, grammar, lex)
				for _, result := range results {
					run.chunks++
					if result.Recovered {
						run.recovered++
					}
					printChunkResult(result, grammar, *showTree)
					if result.Outcome.OK {
						run.ok++
						collectWordStats(result.Outcome.Tree, stats)
					} else {
						run.failed++
					}
					for _, w := range result.Outcome.UnknownWords {
						if !seenUnknown[w] {
							seenUnknown[w] = true
							allUnknown = append(allUnknown, w)
						}
					}
				}
			}
			fmt.Println()
		}
	}

	if flag.NArg() == 0 {
		data, err := io.ReadAll(os.Stdin)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: read stdin: %v\n", err)
			os.Exit(1)
		}
		processBlocks("<stdin>", ExtractMarkdownBlocksFromString(string(data)))
	} else {
		for _, path := range flag.Args() {
			blocks, err := ExtractMarkdownBlocks(path)
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				os.Exit(1)
			}
			processBlocks(path, blocks)
		}
	}

	fmt.Printf("Summary: %d of %d chunks parsed", run.ok, run.chunks)
	if run.failed > 0 {
		fmt.Printf(" (%d failed)", run.failed)
	}
	if run.recovered > 0 {
		fmt.Printf(", %d recovered segment(s)", run.recovered)
	}
	fmt.Println(".")

	if len(allUnknown) > 0 {
		sort.Strings(allUnknown)
		fmt.Printf("Unrecognized words (%d): %s\n", len(allUnknown), strings.Join(allUnknown, ", "))
	} else {
		printWordTable(stats)
	}

	if *strict && run.failed > 0 {
		os.Exit(1)
	}
}

func printChunkResult(result ChunkParse, grammar *Grammar, showTree bool) {
	label := "OK"
	if !result.Outcome.OK {
		label = "FAILED"
	}
	if result.Recovered {
		label += " (recovered)"
	}
	kind := result.Outcome.StartSymbol
	switch kind {
	case grammar.StartSymbol:
		kind = "text"
	case grammar.FragmentSymbol:
		kind = "fragment"
	case "Sentence":
		kind = "sentence"
	}
	detail := ""
	if result.Outcome.OK {
		isFragment := result.Outcome.StartSymbol == grammar.FragmentSymbol && grammar.FragmentSymbol != grammar.StartSymbol
		if isFragment {
			detail = "fragment"
			if result.Outcome.SentenceCount > 0 {
				detail += fmt.Sprintf(", %d sentence", result.Outcome.SentenceCount)
				if result.Outcome.SentenceCount != 1 {
					detail += "s"
				}
			}
		} else {
			detail = fmt.Sprintf("%s, %d sentence", kind, result.Outcome.SentenceCount)
			if result.Outcome.SentenceCount != 1 {
				detail += "s"
			}
		}
		if result.Outcome.VirtualDotCount == 1 {
			detail += ", 1 virtual period"
		} else if result.Outcome.VirtualDotCount > 1 {
			detail += fmt.Sprintf(", %d virtual periods", result.Outcome.VirtualDotCount)
		}
	}
	fmt.Printf("  %-18s %s\n", label, quoteText(result.Chunk.SurfaceText()))
	if result.Outcome.OK {
		if detail != "" {
			fmt.Printf("    %s\n", detail)
		}
		if showTree {
			printTree(result.Outcome.Tree, "    ")
		}
		return
	}
	if len(result.Outcome.UnknownWords) > 0 {
		fmt.Printf("    unrecognized words: %s\n", strings.Join(result.Outcome.UnknownWords, ", "))
	}
	for _, line := range result.Outcome.StallPoints {
		fmt.Printf("    %s\n", line)
	}
}

func quoteText(s string) string {
	const max = 160
	runes := []rune(s)
	if len(runes) > max {
		return fmt.Sprintf("%q...", string(runes[:max]))
	}
	return fmt.Sprintf("%q", s)
}

func printTree(node *ParseNode, indent string) {
	if node == nil {
		return
	}
	if node.Token != nil {
		if node.Entry != nil {
			feats := node.Entry.FeatureKey
			if feats == "" {
				feats = "no features"
			}
			fmt.Printf("%s%s %q [%s; %s]\n", indent, node.Symbol, node.Token.Surface, node.Entry.POS, feats)
		} else {
			virtual := ""
			if node.Token.VirtualDot {
				virtual = " (virtual period)"
			}
			fmt.Printf("%s%s %q%s\n", indent, node.Symbol, node.Token.Surface, virtual)
		}
		return
	}
	fmt.Printf("%s%s\n", indent, node.Symbol)
	for _, child := range node.Children {
		printTree(child, indent+"  ")
	}
}

func collectWordStats(node *ParseNode, stats map[string]*WordStat) {
	if node == nil {
		return
	}
	if node.Token != nil && node.Entry != nil && node.Token.Kind == TokenWord {
		word := node.Entry.Word
		if word == "" || word == "__number__" {
			word = node.Token.Norm
		}
		key := word + "\x00" + node.Entry.POS + "\x00" + node.Entry.FeatureKey
		stat := stats[key]
		if stat == nil {
			stat = &WordStat{
				Word:     word,
				POS:      node.Entry.POS,
				Features: node.Entry.FeatureKey,
			}
			stats[key] = stat
		}
		stat.Count++
	}
	for _, child := range node.Children {
		collectWordStats(child, stats)
	}
}

func printWordTable(stats map[string]*WordStat) {
	if len(stats) == 0 {
		fmt.Println("Word analysis: no words were available from successful parses.")
		return
	}
	list := make([]*WordStat, 0, len(stats))
	for _, s := range stats {
		list = append(list, s)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Word != list[j].Word {
			return list[i].Word < list[j].Word
		}
		if list[i].POS != list[j].POS {
			return list[i].POS < list[j].POS
		}
		return list[i].Features < list[j].Features
	})

	total := 0
	for _, s := range list {
		total += s.Count
	}
	fmt.Printf("Disambiguated word analysis (all words recognized; %d tokens in successful parses):\n", total)
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "WORD\tPOS\tFEATURES\tCOUNT")
	for _, s := range list {
		feats := s.Features
		if feats == "" {
			feats = "-"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%d\n", s.Word, s.POS, feats, s.Count)
	}
	w.Flush()
}

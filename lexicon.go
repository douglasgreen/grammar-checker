package main

import (
	"encoding/csv"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"unicode"
)

type LexEntry struct {
	Word       string
	POS        string
	Features   map[string]string
	FeatureKey string
}

type Lexicon struct {
	Entries map[string][]LexEntry
	POSList map[string]bool
}

func NormalizeText(s string) string {
	s = strings.ReplaceAll(s, "’", "'")
	s = strings.ReplaceAll(s, "‘", "'")
	s = strings.ReplaceAll(s, "“", "\"")
	s = strings.ReplaceAll(s, "”", "\"")
	return strings.ToLower(strings.TrimSpace(s))
}

func CanonicalFeatures(feats map[string]string) string {
	if len(feats) == 0 {
		return ""
	}
	keys := make([]string, 0, len(feats))
	for k, v := range feats {
		if v != "" {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return ""
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+feats[k])
	}
	return strings.Join(parts, ", ")
}

func LoadLexicon(path string) (*Lexicon, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open csv %q: %w", path, err)
	}
	defer f.Close()

	r := csv.NewReader(f)
	r.FieldsPerRecord = -1 // allow variable trailing commas if needed
	r.TrimLeadingSpace = true

	header, err := r.Read()
	if err != nil {
		return nil, fmt.Errorf("read csv header %q: %w", path, err)
	}
	if len(header) > 0 {
		header[0] = strings.TrimPrefix(header[0], "\ufeff") // strip UTF-8 BOM
	}

	wordIdx := -1
	posIdx := -1
	colNames := make([]string, len(header))
	for i, h := range header {
		col := strings.TrimSpace(strings.ToLower(h))
		colNames[i] = col
		switch col {
		case "word":
			wordIdx = i
		case "pos":
			posIdx = i
		}
	}
	if wordIdx == -1 || posIdx == -1 {
		return nil, fmt.Errorf("csv %q must contain 'word' and 'pos' header columns", path)
	}

	lex := &Lexicon{
		Entries: make(map[string][]LexEntry),
		POSList: make(map[string]bool),
	}
	seen := make(map[string]bool)

	lineNum := 1
	for {
		row, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read csv %q line %d: %w", path, lineNum+1, err)
		}
		lineNum++

		if len(row) == 0 {
			continue
		}
		var rawWord, rawPOS string
		if wordIdx < len(row) {
			rawWord = row[wordIdx]
		}
		if posIdx < len(row) {
			rawPOS = row[posIdx]
		}

		wordNorm := NormalizeText(rawWord)
		pos := strings.TrimSpace(rawPOS)
		if wordNorm == "" && pos == "" {
			continue
		}
		if wordNorm == "" || pos == "" {
			return nil, fmt.Errorf("csv %q line %d: missing word or pos", path, lineNum)
		}

		feats := make(map[string]string)
		for i, val := range row {
			if i == wordIdx || i == posIdx || i >= len(colNames) {
				continue
			}
			col := colNames[i]
			if col == "" {
				continue
			}
			v := NormalizeText(val)
			if v != "" {
				feats[col] = v
			}
		}

		fkey := CanonicalFeatures(feats)
		dedupKey := wordNorm + "\x00" + strings.ToUpper(pos) + "\x00" + fkey
		if seen[dedupKey] {
			continue
		}
		seen[dedupKey] = true

		entry := LexEntry{
			Word:       wordNorm,
			POS:        pos,
			Features:   feats,
			FeatureKey: fkey,
		}
		lex.Entries[wordNorm] = append(lex.Entries[wordNorm], entry)
		lex.POSList[strings.ToUpper(pos)] = true
	}

	return lex, nil
}

func (l *Lexicon) Lookup(wordNorm string) ([]LexEntry, bool) {
	if entries, ok := l.Entries[wordNorm]; ok && len(entries) > 0 {
		return entries, true
	}
	if isNumericToken(wordNorm) {
		if entries, ok := l.Entries["__number__"]; ok && len(entries) > 0 {
			return entries, true
		}
	}
	return nil, false
}

func (l *Lexicon) HasExact(wordNorm string) bool {
	entries, ok := l.Entries[wordNorm]
	return ok && len(entries) > 0
}

func (l *Lexicon) HasPOS(pos string) bool {
	return l.POSList[strings.ToUpper(pos)]
}

func isNumericToken(s string) bool {
	if s == "" || strings.HasSuffix(s, ".") {
		return false
	}
	hasDigit := false
	for i, r := range s {
		if unicode.IsDigit(r) {
			hasDigit = true
			continue
		}
		if (r == '-' || r == '+') && i == 0 {
			continue
		}
		if r == '.' || r == ',' {
			continue
		}
		return false
	}
	return hasDigit
}

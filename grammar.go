package main

import (
	"bufio"
	"fmt"
	"os"
	"strings"
	"unicode"
)

type Constraint struct {
	Key     string
	Op      string // "=" or "!="
	IsVar   bool
	VarName string
	Allowed []string
}

type SymbolSpec struct {
	Name        string
	IsLiteral   bool
	Constraints []Constraint
}

type Rule struct {
	ID  int
	LHS SymbolSpec
	RHS []SymbolSpec
}

type Grammar struct {
	Language       string
	StartSymbol    string
	FragmentSymbol string
	Rules          []*Rule
	RulesByLHS     map[string][]*Rule
	NonTerminals   map[string]bool
}

func LoadGrammar(path string) (*Grammar, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open grammar %q: %w", path, err)
	}
	defer f.Close()

	g := &Grammar{
		RulesByLHS:   make(map[string][]*Rule),
		NonTerminals: make(map[string]bool),
	}

	scanner := bufio.NewScanner(f)
	lineNum := 0
	for scanner.Scan() {
		lineNum++
		line := strings.TrimSpace(stripGrammarComment(scanner.Text()))
		if line == "" {
			continue
		}

		if strings.HasPrefix(line, "%") {
			fields := strings.Fields(line)
			switch strings.ToLower(fields[0]) {
			case "%start":
				if len(fields) != 2 {
					return nil, fmt.Errorf("grammar %q line %d: expected %%start <Symbol>", path, lineNum)
				}
				g.StartSymbol = fields[1]
			case "%fragment":
				if len(fields) != 2 {
					return nil, fmt.Errorf("grammar %q line %d: expected %%fragment <Symbol>", path, lineNum)
				}
				g.FragmentSymbol = fields[1]
			case "%language":
				if len(fields) < 2 {
					return nil, fmt.Errorf("grammar %q line %d: expected %%language <Name>", path, lineNum)
				}
				g.Language = strings.Join(fields[1:], " ")
			default:
				return nil, fmt.Errorf("grammar %q line %d: unknown directive %q", path, lineNum, fields[0])
			}
			continue
		}

		arrowIdx := strings.Index(line, "->")
		if arrowIdx == -1 {
			return nil, fmt.Errorf("grammar %q line %d: missing '->'", path, lineNum)
		}
		lhsStr := strings.TrimSpace(line[:arrowIdx])
		rhsAllStr := strings.TrimSpace(line[arrowIdx+2:])

		lhsSpec, err := parseSymbolSpec(lhsStr)
		if err != nil {
			return nil, fmt.Errorf("grammar %q line %d LHS: %w", path, lineNum, err)
		}
		if lhsSpec.IsLiteral {
			return nil, fmt.Errorf("grammar %q line %d: LHS cannot be literal %q", path, lineNum, lhsStr)
		}

		alts := splitTopLevelAlts(rhsAllStr)
		for _, alt := range alts {
			tokens, err := tokenizeRuleRHS(alt)
			if err != nil {
				return nil, fmt.Errorf("grammar %q line %d RHS: %w", path, lineNum, err)
			}
			rhsSpecs := make([]SymbolSpec, 0, len(tokens))
			for _, tok := range tokens {
				if tok == "ε" || tok == "epsilon" {
					continue
				}
				spec, err := parseSymbolSpec(tok)
				if err != nil {
					return nil, fmt.Errorf("grammar %q line %d symbol %q: %w", path, lineNum, tok, err)
				}
				rhsSpecs = append(rhsSpecs, spec)
			}
			rule := &Rule{
				ID:  len(g.Rules),
				LHS: lhsSpec,
				RHS: rhsSpecs,
			}
			g.Rules = append(g.Rules, rule)
			g.RulesByLHS[lhsSpec.Name] = append(g.RulesByLHS[lhsSpec.Name], rule)
			g.NonTerminals[lhsSpec.Name] = true
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read grammar %q: %w", path, err)
	}
	if len(g.Rules) == 0 {
		return nil, fmt.Errorf("grammar %q contains no rules", path)
	}

	if g.StartSymbol == "" {
		if g.NonTerminals["Sentence"] {
			g.StartSymbol = "Sentence"
		} else if g.NonTerminals["S"] {
			g.StartSymbol = "S"
		} else {
			g.StartSymbol = g.Rules[0].LHS.Name
		}
	}
	if !g.NonTerminals[g.StartSymbol] {
		return nil, fmt.Errorf("grammar %q: start symbol %q has no rules", path, g.StartSymbol)
	}
	if g.FragmentSymbol == "" {
		if g.NonTerminals["Fragment"] {
			g.FragmentSymbol = "Fragment"
		} else {
			g.FragmentSymbol = g.StartSymbol
		}
	} else if !g.NonTerminals[g.FragmentSymbol] {
		return nil, fmt.Errorf("grammar %q: fragment symbol %q has no rules", path, g.FragmentSymbol)
	}

	return g, nil
}

func stripGrammarComment(line string) string {
	inQuotes := false
	escaped := false
	for i, r := range line {
		if escaped {
			escaped = false
			continue
		}
		if r == '\\' && inQuotes {
			escaped = true
			continue
		}
		if r == '"' {
			inQuotes = !inQuotes
			continue
		}
		if r == '#' && !inQuotes {
			return line[:i]
		}
	}
	return line
}

func splitTopLevelAlts(s string) []string {
	var alts []string
	var cur strings.Builder
	inQuotes := false
	escaped := false
	bracketDepth := 0

	for _, r := range s {
		if escaped {
			cur.WriteRune(r)
			escaped = false
			continue
		}
		if r == '\\' && inQuotes {
			cur.WriteRune(r)
			escaped = true
			continue
		}
		if r == '"' {
			inQuotes = !inQuotes
			cur.WriteRune(r)
			continue
		}
		if !inQuotes {
			if r == '[' {
				bracketDepth++
			} else if r == ']' && bracketDepth > 0 {
				bracketDepth--
			} else if r == '|' && bracketDepth == 0 {
				alts = append(alts, strings.TrimSpace(cur.String()))
				cur.Reset()
				continue
			}
		}
		cur.WriteRune(r)
	}
	alts = append(alts, strings.TrimSpace(cur.String()))
	return alts
}

func tokenizeRuleRHS(s string) ([]string, error) {
	var tokens []string
	var cur strings.Builder
	inQuotes := false
	escaped := false
	bracketDepth := 0

	flush := func() {
		if cur.Len() > 0 {
			tokens = append(tokens, cur.String())
			cur.Reset()
		}
	}

	for _, r := range s {
		if escaped {
			cur.WriteRune(r)
			escaped = false
			continue
		}
		if r == '\\' && inQuotes {
			cur.WriteRune(r)
			escaped = true
			continue
		}
		if r == '"' {
			inQuotes = !inQuotes
			cur.WriteRune(r)
			continue
		}
		if !inQuotes {
			if r == '[' {
				bracketDepth++
				cur.WriteRune(r)
				continue
			}
			if r == ']' {
				if bracketDepth == 0 {
					return nil, fmt.Errorf("unexpected ']'")
				}
				bracketDepth--
				cur.WriteRune(r)
				continue
			}
			if unicode.IsSpace(r) && bracketDepth == 0 {
				flush()
				continue
			}
		}
		cur.WriteRune(r)
	}
	if inQuotes {
		return nil, fmt.Errorf("unterminated quote")
	}
	if bracketDepth != 0 {
		return nil, fmt.Errorf("unterminated '['")
	}
	flush()
	return tokens, nil
}

func parseSymbolSpec(raw string) (SymbolSpec, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return SymbolSpec{}, fmt.Errorf("empty symbol")
	}
	if strings.HasPrefix(raw, "\"") {
		if !strings.HasSuffix(raw, "\"") || len(raw) < 2 {
			return SymbolSpec{}, fmt.Errorf("invalid literal %q", raw)
		}
		lit := unescapeQuoted(raw[1 : len(raw)-1])
		return SymbolSpec{
			Name:      NormalizeText(lit),
			IsLiteral: true,
		}, nil
	}

	bracketIdx := strings.IndexByte(raw, '[')
	if bracketIdx == -1 {
		return SymbolSpec{Name: raw}, nil
	}
	if !strings.HasSuffix(raw, "]") {
		return SymbolSpec{}, fmt.Errorf("expected closing ']' in %q", raw)
	}
	name := strings.TrimSpace(raw[:bracketIdx])
	if name == "" {
		return SymbolSpec{}, fmt.Errorf("missing symbol name in %q", raw)
	}
	featBody := strings.TrimSpace(raw[bracketIdx+1 : len(raw)-1])
	var constraints []Constraint
	if featBody != "" {
		parts := strings.Split(featBody, ",")
		for _, p := range parts {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			var key, op, val string
			if idx := strings.Index(p, "!="); idx != -1 {
				key = strings.TrimSpace(p[:idx])
				op = "!="
				val = strings.TrimSpace(p[idx+2:])
			} else if idx := strings.IndexByte(p, '='); idx != -1 {
				key = strings.TrimSpace(p[:idx])
				op = "="
				val = strings.TrimSpace(p[idx+1:])
			} else {
				return SymbolSpec{}, fmt.Errorf("invalid constraint %q (expected key=val or key!=val)", p)
			}
			key = strings.ToLower(key)
			if key == "" || val == "" {
				return SymbolSpec{}, fmt.Errorf("empty key or value in constraint %q", p)
			}
			if strings.HasPrefix(val, "?") {
				constraints = append(constraints, Constraint{
					Key:     key,
					Op:      op,
					IsVar:   true,
					VarName: strings.ToLower(val),
				})
			} else {
				vals := strings.Split(val, "|")
				allowed := make([]string, 0, len(vals))
				for _, v := range vals {
					nv := NormalizeText(v)
					if nv == "" {
						return SymbolSpec{}, fmt.Errorf("empty disjunction item in %q", p)
					}
					allowed = append(allowed, nv)
				}
				constraints = append(constraints, Constraint{
					Key:     key,
					Op:      op,
					Allowed: allowed,
				})
			}
		}
	}
	return SymbolSpec{
		Name:        name,
		Constraints: constraints,
	}, nil
}

func unescapeQuoted(s string) string {
	var b strings.Builder
	escaped := false
	for _, r := range s {
		if escaped {
			b.WriteRune(r)
			escaped = false
			continue
		}
		if r == '\\' {
			escaped = true
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

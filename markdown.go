package main

import (
	"os"
	"strings"
	"unicode"
)

type BlockKind int

const (
	BlockParagraph BlockKind = iota
	BlockHeading
	BlockListItem
	BlockTableCell
)

func (k BlockKind) String() string {
	switch k {
	case BlockHeading:
		return "title/heading"
	case BlockListItem:
		return "list item"
	case BlockTableCell:
		return "table cell"
	default:
		return "paragraph"
	}
}

type Block struct {
	Kind BlockKind
	Text string
	Line int
}

func ExtractMarkdownBlocks(path string) ([]Block, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ExtractMarkdownBlocksFromString(string(data)), nil
}

func ExtractMarkdownBlocksFromString(src string) []Block {
	src = strings.ReplaceAll(src, "\r\n", "\n")
	src = strings.ReplaceAll(src, "\r", "\n")
	src = strings.TrimPrefix(src, "\ufeff")
	lines := strings.Split(src, "\n")

	start := 0
	if len(lines) > 0 && strings.TrimSpace(lines[0]) == "---" {
		for j := 1; j < len(lines); j++ {
			t := strings.TrimSpace(lines[j])
			if t == "---" || t == "..." {
				start = j + 1
				break
			}
		}
	}

	return parseMarkdownLines(lines[start:], start+1)
}

func parseMarkdownLines(lines []string, baseLine int) []Block {
	var blocks []Block
	i := 0
	for i < len(lines) {
		line := lines[i]
		trimmed := strings.TrimSpace(line)

		if trimmed == "" {
			i++
			continue
		}

		// Multi-line HTML comment
		if strings.HasPrefix(trimmed, "<!--") {
			for i < len(lines) && !strings.Contains(lines[i], "-->") {
				i++
			}
			i++
			continue
		}

		// Fenced code block (``` or ~~~)
		if fenceChar, fenceLen, ok := parseFenceStart(trimmed); ok {
			i++
			for i < len(lines) {
				if isFenceEnd(strings.TrimSpace(lines[i]), fenceChar, fenceLen) {
					i++
					break
				}
				i++
			}
			continue
		}

		// Indented code block (4+ spaces or leading tab)
		if hasCodeIndent(line) {
			for i < len(lines) && (strings.TrimSpace(lines[i]) == "" || hasCodeIndent(lines[i])) {
				i++
			}
			continue
		}

		// Thematic break
		if isThematicBreak(trimmed) {
			i++
			continue
		}

		// Reference link definition: [id]: url
		if isRefLinkDef(trimmed) {
			i++
			continue
		}

		// ATX Heading
		if headingText, ok := parseATXHeading(trimmed); ok {
			cleaned := stripInlineMarkdown(headingText)
			if cleaned != "" {
				blocks = append(blocks, Block{
					Kind: BlockHeading,
					Text: cleaned,
					Line: baseLine + i,
				})
			}
			i++
			continue
		}

		// Blockquote
		if strings.HasPrefix(trimmed, ">") && countLeadingSpaces(line) <= 3 {
			startLine := baseLine + i
			var inner []string
			for i < len(lines) {
				t := strings.TrimSpace(lines[i])
				if !strings.HasPrefix(t, ">") || countLeadingSpaces(lines[i]) > 3 {
					break
				}
				inner = append(inner, stripOneBlockquoteMarker(lines[i]))
				i++
			}
			blocks = append(blocks, parseMarkdownLines(inner, startLine)...)
			continue
		}

		// List item
		if itemText, indent, ok := parseListMarker(line); ok {
			startLine := baseLine + i
			parts := []string{itemText}
			i++
			for i < len(lines) {
				next := lines[i]
				nextTrim := strings.TrimSpace(next)
				if nextTrim == "" {
					break
				}
				if _, _, isNextItem := parseListMarker(next); isNextItem {
					break
				}
				if _, _, isFence := parseFenceStart(nextTrim); isFence {
					break
				}
				if _, isHeading := parseATXHeading(nextTrim); isHeading {
					break
				}
				if isThematicBreak(nextTrim) || strings.HasPrefix(nextTrim, ">") {
					break
				}
				if countLeadingSpaces(next) > indent || countLeadingSpaces(next) >= 2 {
					parts = append(parts, nextTrim)
					i++
					continue
				}
				// Lazy continuation line inside list item
				parts = append(parts, nextTrim)
				i++
			}
			cleaned := stripInlineMarkdown(strings.Join(parts, " "))
			if cleaned != "" {
				blocks = append(blocks, Block{
					Kind: BlockListItem,
					Text: cleaned,
					Line: startLine,
				})
			}
			continue
		}

		// GFM Pipe table
		if isPipeTableStart(lines, i) {
			for i < len(lines) && strings.Contains(lines[i], "|") && strings.TrimSpace(lines[i]) != "" {
				rowLine := strings.TrimSpace(lines[i])
				if !isTableSeparatorRow(rowLine) {
					cells := splitTableRow(rowLine)
					for _, cell := range cells {
						cleaned := stripInlineMarkdown(cell)
						if cleaned != "" {
							blocks = append(blocks, Block{
								Kind: BlockTableCell,
								Text: cleaned,
								Line: baseLine + i,
							})
						}
					}
				}
				i++
			}
			continue
		}

		// Paragraph or Setext Heading
		startLine := baseLine + i
		var paraLines []string
		isSetext := false
		for i < len(lines) {
			cur := lines[i]
			curTrim := strings.TrimSpace(cur)
			if curTrim == "" {
				break
			}
			if len(paraLines) > 0 && isSetextUnderline(curTrim) && countLeadingSpaces(cur) <= 3 {
				isSetext = true
				i++
				break
			}
			if len(paraLines) > 0 {
				if _, _, ok := parseFenceStart(curTrim); ok {
					break
				}
				if _, ok := parseATXHeading(curTrim); ok {
					break
				}
				if isThematicBreak(curTrim) || strings.HasPrefix(curTrim, ">") {
					break
				}
				if _, _, ok := parseListMarker(cur); ok {
					break
				}
			}
			lineVal := strings.TrimRight(curTrim, "\\")
			paraLines = append(paraLines, strings.TrimSpace(lineVal))
			i++
		}
		cleaned := stripInlineMarkdown(strings.Join(paraLines, " "))
		if cleaned != "" {
			kind := BlockParagraph
			if isSetext {
				kind = BlockHeading
			}
			blocks = append(blocks, Block{
				Kind: kind,
				Text: cleaned,
				Line: startLine,
			})
		}
	}
	return blocks
}

func countLeadingSpaces(s string) int {
	n := 0
	for _, r := range s {
		if r == ' ' {
			n++
		} else if r == '\t' {
			n += 4
		} else {
			break
		}
	}
	return n
}

func hasCodeIndent(s string) bool {
	return countLeadingSpaces(s) >= 4
}

func parseFenceStart(trimmed string) (rune, int, bool) {
	if strings.HasPrefix(trimmed, "```") {
		n := 0
		for _, r := range trimmed {
			if r == '`' {
				n++
			} else {
				break
			}
		}
		// Inline backticks on same line shouldn't be treated as block fence if closed,
		// per CommonMark ``` fences cannot contain backticks in info string.
		if !strings.ContainsRune(trimmed[n:], '`') {
			return '`', n, true
		}
	}
	if strings.HasPrefix(trimmed, "~~~") {
		n := 0
		for _, r := range trimmed {
			if r == '~' {
				n++
			} else {
				break
			}
		}
		return '~', n, true
	}
	return 0, 0, false
}

func isFenceEnd(trimmed string, ch rune, minLen int) bool {
	n := 0
	for _, r := range trimmed {
		if r == ch {
			n++
		} else if !unicode.IsSpace(r) {
			return false
		}
	}
	return n >= minLen
}

func isThematicBreak(trimmed string) bool {
	if len(trimmed) < 3 {
		return false
	}
	var marker rune
	count := 0
	for _, r := range trimmed {
		if r == ' ' || r == '\t' {
			continue
		}
		if r != '-' && r != '*' && r != '_' {
			return false
		}
		if marker == 0 {
			marker = r
		} else if marker != r {
			return false
		}
		count++
	}
	return count >= 3
}

func isSetextUnderline(trimmed string) bool {
	if trimmed == "" {
		return false
	}
	var ch rune
	for _, r := range trimmed {
		if r != '=' && r != '-' {
			return false
		}
		if ch == 0 {
			ch = r
		} else if ch != r {
			return false
		}
	}
	return true
}

func isRefLinkDef(trimmed string) bool {
	if !strings.HasPrefix(trimmed, "[") {
		return false
	}
	idx := strings.Index(trimmed, "]:")
	return idx > 1
}

func parseATXHeading(trimmed string) (string, bool) {
	if !strings.HasPrefix(trimmed, "#") {
		return "", false
	}
	n := 0
	for _, r := range trimmed {
		if r == '#' {
			n++
		} else {
			break
		}
	}
	if n == 0 || n > 6 {
		return "", false
	}
	rest := trimmed[n:]
	if rest != "" && rest[0] != ' ' && rest[0] != '\t' {
		return "", false
	}
	rest = strings.TrimSpace(rest)
	// Strip optional closing ### sequence preceded by space
	trimmedRight := strings.TrimRight(rest, "#")
	if len(trimmedRight) < len(rest) && (trimmedRight == "" || strings.HasSuffix(trimmedRight, " ") || strings.HasSuffix(trimmedRight, "\t")) {
		rest = strings.TrimSpace(trimmedRight)
	}
	return rest, true
}

func stripOneBlockquoteMarker(line string) string {
	idx := strings.IndexByte(line, '>')
	if idx == -1 {
		return line
	}
	rest := line[idx+1:]
	if strings.HasPrefix(rest, " ") {
		rest = rest[1:]
	}
	return rest
}

func parseListMarker(line string) (text string, indent int, ok bool) {
	indent = countLeadingSpaces(line)
	if indent > 3 {
		return "", 0, false
	}
	trimmed := strings.TrimLeft(line, " \t")
	if len(trimmed) >= 2 && (trimmed[0] == '-' || trimmed[0] == '*' || trimmed[0] == '+') && (trimmed[1] == ' ' || trimmed[1] == '\t') {
		rest := strings.TrimSpace(trimmed[2:])
		rest = stripTaskCheckbox(rest)
		return rest, indent, true
	}
	// Ordered list: 1. item or 1) item
	digits := 0
	for digits < len(trimmed) && digits < 9 && trimmed[digits] >= '0' && trimmed[digits] <= '9' {
		digits++
	}
	if digits > 0 && digits+1 < len(trimmed) && (trimmed[digits] == '.' || trimmed[digits] == ')') && (trimmed[digits+1] == ' ' || trimmed[digits+1] == '\t') {
		rest := strings.TrimSpace(trimmed[digits+2:])
		rest = stripTaskCheckbox(rest)
		return rest, indent, true
	}
	return "", 0, false
}

func stripTaskCheckbox(s string) string {
	if strings.HasPrefix(s, "[ ] ") || strings.HasPrefix(s, "[x] ") || strings.HasPrefix(s, "[X] ") {
		return strings.TrimSpace(s[4:])
	}
	return s
}

func isPipeTableStart(lines []string, idx int) bool {
	if !strings.Contains(lines[idx], "|") {
		return false
	}
	if idx+1 < len(lines) && isTableSeparatorRow(strings.TrimSpace(lines[idx+1])) {
		return true
	}
	return false
}

func isTableSeparatorRow(trimmed string) bool {
	if !strings.Contains(trimmed, "-") || !strings.Contains(trimmed, "|") {
		return false
	}
	for _, r := range trimmed {
		if r != '|' && r != '-' && r != ':' && r != ' ' && r != '\t' {
			return false
		}
	}
	return true
}

func splitTableRow(trimmed string) []string {
	trimmed = strings.TrimPrefix(trimmed, "|")
	trimmed = strings.TrimSuffix(trimmed, "|")
	var cells []string
	var cur strings.Builder
	escaped := false
	for _, r := range trimmed {
		if escaped {
			cur.WriteRune(r)
			escaped = false
			continue
		}
		if r == '\\' {
			escaped = true
			cur.WriteRune(r)
			continue
		}
		if r == '|' {
			cells = append(cells, cur.String())
			cur.Reset()
			continue
		}
		cur.WriteRune(r)
	}
	cells = append(cells, cur.String())
	return cells
}

func stripInlineMarkdown(s string) string {
	runes := []rune(s)
	n := len(runes)
	var out strings.Builder

	i := 0
	for i < n {
		r := runes[i]

		// Backslash escape of ASCII punctuation
		if r == '\\' && i+1 < n && isASCIIPunct(runes[i+1]) {
			out.WriteRune(runes[i+1])
			i += 2
			continue
		}

		// Inline code span: `...`
		if r == '`' {
			tickCount := 0
			for i+tickCount < n && runes[i+tickCount] == '`' {
				tickCount++
			}
			closeIdx := findMatchingBackticks(runes, i+tickCount, tickCount)
			if closeIdx != -1 {
				i = closeIdx + tickCount
				continue
			}
			out.WriteRune(r)
			i++
			continue
		}

		// HTML comment <!-- ... -->
		if r == '<' && matchRunesAt(runes, i, "<!--") {
			endIdx := findRunesAt(runes, i+4, "-->")
			if endIdx != -1 {
				i = endIdx + 3
				continue
			}
		}

		// Inline HTML tag or autolink <...>
		if r == '<' && i+1 < n && (runes[i+1] == '/' || runes[i+1] == '!' || unicode.IsLetter(runes[i+1])) {
			if closeIdx := findRune(runes, i+1, '>'); closeIdx != -1 {
				i = closeIdx + 1
				continue
			}
		}

		// Image: ![alt](url) or ![alt][ref] -> exclude
		if r == '!' && i+1 < n && runes[i+1] == '[' {
			if endBracket := findClosingBracket(runes, i+1); endBracket != -1 {
				if endBracket+1 < n && runes[endBracket+1] == '(' {
					if endParen := findClosingParen(runes, endBracket+1); endParen != -1 {
						i = endParen + 1
						continue
					}
				}
				if endBracket+1 < n && runes[endBracket+1] == '[' {
					if endRef := findClosingBracket(runes, endBracket+1); endRef != -1 {
						i = endRef + 1
						continue
					}
				}
			}
		}

		// Link: [anchor](url) or [anchor][ref]
		if r == '[' {
			if endBracket := findClosingBracket(runes, i); endBracket != -1 {
				anchor := string(runes[i+1 : endBracket])
				if endBracket+1 < n && runes[endBracket+1] == '(' {
					if endParen := findClosingParen(runes, endBracket+1); endParen != -1 {
						out.WriteString(stripInlineMarkdown(anchor))
						i = endParen + 1
						continue
					}
				}
				if endBracket+1 < n && runes[endBracket+1] == '[' {
					if endRef := findClosingBracket(runes, endBracket+1); endRef != -1 {
						out.WriteString(stripInlineMarkdown(anchor))
						i = endRef + 1
						continue
					}
				}
			}
		}

		// Strikethrough ~~
		if r == '~' && i+1 < n && runes[i+1] == '~' {
			i += 2
			continue
		}

		// Asterisk emphasis * / ** / ***
		if r == '*' {
			i++
			continue
		}

		// Underscore emphasis _ / __ (preserve snake_case intra-word underscores)
		if r == '_' {
			prevWord := i > 0 && isWordRune(runes[i-1])
			nextIdx := i
			for nextIdx < n && runes[nextIdx] == '_' {
				nextIdx++
			}
			nextWord := nextIdx < n && isWordRune(runes[nextIdx])
			if prevWord && nextWord {
				for j := i; j < nextIdx; j++ {
					out.WriteRune('_')
				}
			}
			i = nextIdx
			continue
		}

		// Basic HTML entities
		if r == '&' {
			if dec, advance, ok := decodeBasicEntity(runes, i); ok {
				out.WriteRune(dec)
				i += advance
				continue
			}
		}

		out.WriteRune(r)
		i++
	}

	return collapseSpaces(out.String())
}

func isASCIIPunct(r rune) bool {
	return r <= unicode.MaxASCII && unicode.IsPunct(r) || r == '~' || r == '`' || r == '<' || r == '>' || r == '|'
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

func findMatchingBackticks(runes []rune, start, count int) int {
	n := len(runes)
	i := start
	for i < n {
		if runes[i] == '`' {
			k := 0
			for i+k < n && runes[i+k] == '`' {
				k++
			}
			if k == count {
				return i
			}
			i += k
			continue
		}
		i++
	}
	return -1
}

func matchRunesAt(runes []rune, idx int, pat string) bool {
	pr := []rune(pat)
	if idx+len(pr) > len(runes) {
		return false
	}
	for j, r := range pr {
		if runes[idx+j] != r {
			return false
		}
	}
	return true
}

func findRunesAt(runes []rune, start int, pat string) int {
	pr := []rune(pat)
	for i := start; i+len(pr) <= len(runes); i++ {
		if matchRunesAt(runes, i, pat) {
			return i
		}
	}
	return -1
}

func findRune(runes []rune, start int, target rune) int {
	for i := start; i < len(runes); i++ {
		if runes[i] == target {
			return i
		}
	}
	return -1
}

func findClosingBracket(runes []rune, openIdx int) int {
	depth := 0
	for i := openIdx; i < len(runes); i++ {
		if runes[i] == '\\' {
			i++
			continue
		}
		if runes[i] == '[' {
			depth++
		} else if runes[i] == ']' {
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func findClosingParen(runes []rune, openIdx int) int {
	depth := 0
	for i := openIdx; i < len(runes); i++ {
		if runes[i] == '\\' {
			i++
			continue
		}
		if runes[i] == '(' {
			depth++
		} else if runes[i] == ')' {
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func decodeBasicEntity(runes []rune, start int) (rune, int, bool) {
	semi := -1
	for i := start + 1; i < len(runes) && i-start <= 10; i++ {
		if runes[i] == ';' {
			semi = i
			break
		}
	}
	if semi == -1 {
		return 0, 0, false
	}
	name := string(runes[start+1 : semi])
	adv := semi - start + 1
	switch name {
	case "amp":
		return '&', adv, true
	case "lt":
		return '<', adv, true
	case "gt":
		return '>', adv, true
	case "quot":
		return '"', adv, true
	case "apos":
		return '\'', adv, true
	case "nbsp":
		return ' ', adv, true
	case "mdash":
		return '—', adv, true
	case "ndash":
		return '–', adv, true
	case "hellip":
		return '…', adv, true
	default:
		return 0, 0, false
	}
}

func collapseSpaces(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

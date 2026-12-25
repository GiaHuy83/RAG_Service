package chunker

import (
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var codeDeclRe = regexp.MustCompile(`^(?:export\s+(?:default\s+)?(?:async\s+)?|pub\s+(?:async\s+)?|public\s+(?:static\s+|async\s+)?|private\s+|async\s+)?(?:func(?:\s*\([^)]+\))?\s+([A-Za-z_][A-Za-z0-9_]*)|type\s+([A-Za-z_][A-Za-z0-9_]*)\s+(?:struct|interface|=)|function\s+([A-Za-z_][A-Za-z0-9_]*)|class\s+([A-Za-z_][A-Za-z0-9_]*)|interface\s+([A-Za-z_][A-Za-z0-9_]*)|def\s+([A-Za-z_][A-Za-z0-9_]*)|fn\s+([A-Za-z_][A-Za-z0-9_]*)|impl(?:\s+<[^>]+>)?\s+([A-Za-z_][A-Za-z0-9_]*)|CREATE\s+(?:OR\s+REPLACE\s+)?(?:TABLE|FUNCTION|VIEW|INDEX)\s+(?:IF\s+NOT\s+EXISTS\s+)?([A-Za-z0-9_.]+))`)

func isCodeInput(filename, contentType string) bool {
	ct := strings.ToLower(strings.TrimSpace(contentType))
	if strings.HasPrefix(ct, "text/x-") || ct == "application/javascript" || ct == "application/typescript" {
		return true
	}
	base := strings.ToLower(filepath.Base(strings.TrimSpace(filename)))
	if base == "dockerfile" || base == "makefile" {
		return true
	}
	switch strings.ToLower(filepath.Ext(base)) {
	case ".go", ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs", ".py", ".cs", ".java", ".rs", ".sql", ".yaml", ".yml", ".sh", ".bash":
		return true
	default:
		return false
	}
}

func extractSymbolFromLine(line string) string {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "--") {
		return ""
	}
	m := codeDeclRe.FindStringSubmatch(trimmed)
	if len(m) == 0 {
		return ""
	}
	for _, g := range m[1:] {
		if strings.TrimSpace(g) != "" {
			return strings.TrimSpace(g)
		}
	}
	return ""
}

type codeBlock struct {
	symbol    string
	lineStart int
	lineEnd   int
	lines     []string
}

func splitSourceCode(text string, opts Options) []Segment {
	rawLines := strings.Split(text, "\n")
	var blocks []codeBlock
	cur := codeBlock{symbol: "module", lineStart: 1}

	flush := func(endLine int) {
		if len(cur.lines) == 0 {
			return
		}
		body := strings.TrimSpace(strings.Join(cur.lines, "\n"))
		if body != "" {
			if endLine < cur.lineStart {
				endLine = cur.lineStart
			}
			cur.lineEnd = endLine
			blocks = append(blocks, cur)
		}
		cur.lines = nil
	}

	for i, line := range rawLines {
		lineNo := i + 1
		if sym := extractSymbolFromLine(line); sym != "" && len(cur.lines) > 0 {
			flush(lineNo - 1)
			cur = codeBlock{symbol: sym, lineStart: lineNo, lines: []string{line}}
			continue
		} else if sym != "" && len(cur.lines) == 0 {
			cur.symbol = sym
			cur.lineStart = lineNo
		}
		cur.lines = append(cur.lines, line)
	}
	flush(len(rawLines))

	var segments []Segment
	idx := 0
	for _, b := range blocks {
		body := strings.TrimSpace(strings.Join(b.lines, "\n"))
		if body == "" {
			continue
		}
		if utf8.RuneCountInString(body) <= opts.ChunkSize {
			segments = append(segments, Segment{
				Index:         idx,
				Heading:       b.symbol,
				Symbol:        b.symbol,
				Content:       body,
				SearchTokens:  SplitCodeIdentifiers(opts.Filename + " " + b.symbol + " " + body),
				LineStart:     b.lineStart,
				LineEnd:       b.lineEnd,
				TokenEstimate: estimateTokens(body),
			})
			idx++
			continue
		}

		// Oversized function/class: split cleanly on line boundaries with context anchor
		var chunkLines []string
		chunkStart := b.lineStart
		curLen := 0
		for offset, ln := range b.lines {
			lnRunes := utf8.RuneCountInString(ln) + 1
			if len(chunkLines) > 0 && curLen+lnRunes > opts.ChunkSize {
				piece := strings.TrimSpace(strings.Join(chunkLines, "\n"))
				if opts.Filename != "" && chunkStart > b.lineStart {
					piece = "// File: " + opts.Filename + " | Symbol: " + b.symbol + "\n" + piece
				}
				segments = append(segments, Segment{
					Index:         idx,
					Heading:       b.symbol,
					Symbol:        b.symbol,
					Content:       piece,
					SearchTokens:  SplitCodeIdentifiers(opts.Filename + " " + b.symbol + " " + piece),
					LineStart:     chunkStart,
					LineEnd:       b.lineStart + offset - 1,
					TokenEstimate: estimateTokens(piece),
				})
				idx++
				chunkLines = nil
				chunkStart = b.lineStart + offset
				curLen = 0
			}
			chunkLines = append(chunkLines, ln)
			curLen += lnRunes
		}
		if len(chunkLines) > 0 {
			piece := strings.TrimSpace(strings.Join(chunkLines, "\n"))
			if opts.Filename != "" && chunkStart > b.lineStart {
				piece = "// File: " + opts.Filename + " | Symbol: " + b.symbol + "\n" + piece
			}
			segments = append(segments, Segment{
				Index:         idx,
				Heading:       b.symbol,
				Symbol:        b.symbol,
				Content:       piece,
				SearchTokens:  SplitCodeIdentifiers(opts.Filename + " " + b.symbol + " " + piece),
				LineStart:     chunkStart,
				LineEnd:       b.lineEnd,
				TokenEstimate: estimateTokens(piece),
			})
			idx++
		}
	}
	return segments
}

// SplitCodeIdentifiers expands camelCase, PascalCase, snake_case, and dot/slash identifiers
// into space-separated lowercase tokens so PostgreSQL 'simple' FTS matches code symbols reliably.
func SplitCodeIdentifiers(input string) string {
	if strings.TrimSpace(input) == "" {
		return ""
	}
	seen := make(map[string]struct{}, 64)
	var out []string
	var buf strings.Builder

	flush := func() {
		if buf.Len() < 2 {
			buf.Reset()
			return
		}
		w := strings.ToLower(buf.String())
		buf.Reset()
		if _, ok := seen[w]; ok {
			return
		}
		seen[w] = struct{}{}
		out = append(out, w)
	}

	var prev rune
	for _, r := range input {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			flush()
			prev = 0
			continue
		}
		if prev != 0 && unicode.IsLower(prev) && unicode.IsUpper(r) {
			flush()
		}
		buf.WriteRune(r)
		prev = r
		if len(out) >= 120 {
			break
		}
	}
	flush()
	return strings.Join(out, " ")
}

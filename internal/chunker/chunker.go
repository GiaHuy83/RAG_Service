package chunker

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// Options controls adaptive heading-aware & code-aware semantic chunking.
type Options struct {
	ChunkSize    int    // Target maximum characters (runes) per chunk (default 800)
	ChunkOverlap int    // Sliding-window overlap in characters (default 150)
	Filename     string // Optional source filename/path for code-aware mode
	ContentType  string // Optional MIME type
}

// Segment is one chunk produced by the chunker.
type Segment struct {
	Index         int
	Heading       string
	Symbol        string
	Content       string
	SearchTokens  string
	LineStart     int
	LineEnd       int
	TokenEstimate int
}

var headingLineRe = regexp.MustCompile(`^(#{1,6})\s+(.+?)\s*$`)
var tableSepRe = regexp.MustCompile(`^\s*\|?\s*:?-{2,}:?\s*(\|\s*:?-{2,}:?\s*)+\|?\s*$`)

// Split performs adaptive semantic chunking:
// - Code mode (.go, .ts, .py, .cs, .sql, etc.): splits along top-level symbol boundaries with line numbers.
// - Short prose/OCR mode (<= 1500 runes & <= 1 heading): keeps 1 intact chunk with 0 fragmentation.
// - Long Markdown/PDF OCR mode: splits by headings, preserves GFM table headers across splits, and applies overlap.
func Split(text string, opts Options) []Segment {
	if opts.ChunkSize <= 0 {
		opts.ChunkSize = 800
	}
	if opts.ChunkOverlap < 0 {
		opts.ChunkOverlap = 0
	}
	if opts.ChunkOverlap >= opts.ChunkSize {
		opts.ChunkOverlap = opts.ChunkSize / 4
	}

	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	normalized = strings.TrimSpace(normalized)
	if normalized == "" {
		return nil
	}

	if isCodeInput(opts.Filename, opts.ContentType) {
		return splitSourceCode(normalized, opts)
	}

	sections := splitByHeadings(normalized)
	totalRunes := utf8.RuneCountInString(normalized)
	if totalRunes <= 1500 && len(sections) == 1 && opts.ChunkSize >= 400 {
		sec := sections[0]
		return []Segment{{
			Index:         0,
			Heading:       sec.heading,
			Content:       sec.body,
			SearchTokens:  SplitCodeIdentifiers(sec.heading + " " + sec.body),
			LineStart:     sec.lineStart,
			LineEnd:       sec.lineEnd,
			TokenEstimate: estimateTokens(sec.body),
		}}
	}

	var segments []Segment
	idx := 0

	for _, sec := range sections {
		pieces := splitSectionTableAware(sec.body, opts.ChunkSize, opts.ChunkOverlap)
		secLines := strings.Count(sec.body, "\n") + 1
		cursorLine := sec.lineStart
		for pIdx, piece := range pieces {
			trimmed := strings.TrimSpace(piece)
			if trimmed == "" {
				continue
			}
			lineSpan := strings.Count(trimmed, "\n") + 1
			lStart := cursorLine
			lEnd := lStart + lineSpan - 1
			if lEnd > sec.lineEnd {
				lEnd = sec.lineEnd
			}
			if pIdx == len(pieces)-1 && sec.lineEnd > 0 {
				lEnd = sec.lineEnd
			}
			if secLines > 0 && lStart > sec.lineEnd {
				lStart = sec.lineEnd
			}
			segments = append(segments, Segment{
				Index:         idx,
				Heading:       sec.heading,
				Content:       trimmed,
				SearchTokens:  SplitCodeIdentifiers(sec.heading + " " + trimmed),
				LineStart:     lStart,
				LineEnd:       lEnd,
				TokenEstimate: estimateTokens(trimmed),
			})
			cursorLine = lEnd + 1
			idx++
		}
	}
	return segments
}

type section struct {
	heading   string
	body      string
	lineStart int
	lineEnd   int
}

func splitByHeadings(text string) []section {
	lines := strings.Split(text, "\n")
	var out []section
	var currentHeading string
	var buf []string
	secStart := 1

	flush := func(endLine int) {
		body := strings.TrimSpace(strings.Join(buf, "\n"))
		if body != "" {
			if endLine < secStart {
				endLine = secStart
			}
			out = append(out, section{heading: currentHeading, body: body, lineStart: secStart, lineEnd: endLine})
		}
		buf = nil
	}

	for i, line := range lines {
		lineNo := i + 1
		if m := headingLineRe.FindStringSubmatch(strings.TrimSpace(line)); len(m) == 3 {
			flush(lineNo - 1)
			currentHeading = strings.TrimSpace(m[2])
			secStart = lineNo
			continue
		}
		if len(buf) == 0 && strings.TrimSpace(line) == "" {
			secStart = lineNo + 1
			continue
		}
		buf = append(buf, line)
	}
	flush(len(lines))
	return out
}

// splitSectionTableAware preserves 2-line GFM Markdown table headers when a large table is split across chunks.
func splitSectionTableAware(body string, chunkSize, overlap int) []string {
	if utf8.RuneCountInString(body) <= chunkSize {
		return []string{body}
	}
	lines := strings.Split(body, "\n")
	hasTable := false
	for i := 0; i+1 < len(lines); i++ {
		if strings.Contains(lines[i], "|") && tableSepRe.MatchString(lines[i+1]) {
			hasTable = true
			break
		}
	}
	if !hasTable {
		return recursiveSplit(body, chunkSize, overlap)
	}

	var out []string
	var cur strings.Builder
	var activeTableHeader string

	flush := func() {
		if s := strings.TrimSpace(cur.String()); s != "" {
			out = append(out, s)
		}
		cur.Reset()
	}

	for i := 0; i < len(lines); i++ {
		ln := lines[i]
		if i+1 < len(lines) && strings.Contains(ln, "|") && tableSepRe.MatchString(lines[i+1]) {
			activeTableHeader = ln + "\n" + lines[i+1]
		} else if strings.TrimSpace(ln) == "" || !strings.Contains(ln, "|") {
			activeTableHeader = ""
		}

		addLen := utf8.RuneCountInString(ln) + 1
		if cur.Len() > 0 && utf8.RuneCountInString(cur.String())+addLen > chunkSize {
			flush()
			if activeTableHeader != "" && !strings.HasPrefix(ln, "|---") && !tableSepRe.MatchString(ln) && ln+"\n"+safeNext(lines, i+1) != activeTableHeader {
				cur.WriteString(activeTableHeader)
				cur.WriteString("\n")
			}
		}
		if cur.Len() > 0 {
			cur.WriteString("\n")
		}
		cur.WriteString(ln)
	}
	flush()
	if len(out) == 0 {
		return recursiveSplit(body, chunkSize, overlap)
	}
	return out
}

func safeNext(lines []string, idx int) string {
	if idx >= 0 && idx < len(lines) {
		return lines[idx]
	}
	return ""
}

func recursiveSplit(text string, chunkSize, overlap int) []string {
	if utf8.RuneCountInString(text) <= chunkSize {
		return []string{text}
	}

	// Try splitting hierarchically: paragraphs -> lines -> sentences -> words
	separators := []string{"\n\n", "\n", ". ", "! ", "? ", "; ", " "}
	units := splitWithHierarchy(text, separators, chunkSize)

	var chunks []string
	var current strings.Builder

	for _, unit := range units {
		unit = strings.TrimSpace(unit)
		if unit == "" {
			continue
		}
		if current.Len() == 0 {
			current.WriteString(unit)
			continue
		}
		candidateLen := utf8.RuneCountInString(current.String()) + 1 + utf8.RuneCountInString(unit)
		if candidateLen <= chunkSize {
			current.WriteString("\n")
			current.WriteString(unit)
		} else {
			done := strings.TrimSpace(current.String())
			chunks = append(chunks, done)
			current.Reset()

			if overlap > 0 {
				tail := tailOverlap(done, overlap)
				if tail != "" {
					current.WriteString(tail)
					current.WriteString("\n")
				}
			}
			current.WriteString(unit)
		}
	}

	if rem := strings.TrimSpace(current.String()); rem != "" {
		chunks = append(chunks, rem)
	}
	return chunks
}

func splitWithHierarchy(text string, seps []string, maxLen int) []string {
	if utf8.RuneCountInString(text) <= maxLen || len(seps) == 0 {
		return hardSplitRunes(text, maxLen)
	}

	sep := seps[0]
	rawParts := strings.Split(text, sep)
	if len(rawParts) == 1 {
		return splitWithHierarchy(text, seps[1:], maxLen)
	}

	var out []string
	for i, part := range rawParts {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		// Re-attach sentence punctuation when splitting on ". ", "! ", "? "
		if (sep == ". " || sep == "! " || sep == "? ") && i < len(rawParts)-1 {
			p += strings.TrimSpace(sep)
		}
		if utf8.RuneCountInString(p) > maxLen {
			out = append(out, splitWithHierarchy(p, seps[1:], maxLen)...)
		} else {
			out = append(out, p)
		}
	}
	return out
}

func hardSplitRunes(text string, maxLen int) []string {
	runes := []rune(text)
	if len(runes) <= maxLen {
		return []string{text}
	}
	var out []string
	for start := 0; start < len(runes); start += maxLen {
		end := start + maxLen
		if end > len(runes) {
			end = len(runes)
		}
		out = append(out, string(runes[start:end]))
	}
	return out
}

// tailOverlap extracts approximately the last `overlap` runes snapped to a clean word boundary.
func tailOverlap(text string, overlap int) string {
	runes := []rune(text)
	if len(runes) <= overlap {
		return text
	}
	slice := string(runes[len(runes)-overlap:])
	if idx := strings.IndexAny(slice, " \n\t"); idx >= 0 && idx < len(slice)-1 {
		return strings.TrimSpace(slice[idx+1:])
	}
	return strings.TrimSpace(slice)
}

func estimateTokens(text string) int {
	n := utf8.RuneCountInString(text)
	if n == 0 {
		return 0
	}
	est := (n + 3) / 4
	if est < 1 {
		return 1
	}
	return est
}

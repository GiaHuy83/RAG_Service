package chunker

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// Options controls recursive heading-aware chunking.
type Options struct {
	ChunkSize    int // Target maximum characters (runes) per chunk (default 800)
	ChunkOverlap int // Sliding-window overlap in characters (default 150)
}

// Segment is one chunk produced by the chunker.
type Segment struct {
	Index         int
	Heading       string
	Content       string
	TokenEstimate int
}

var headingLineRe = regexp.MustCompile(`^(#{1,6})\s+(.+?)\s*$`)

// Split performs heading-aware recursive semantic chunking with sliding-window overlap:
// 1. Splits Markdown by headings (#..######), tracking the active heading path for context.
// 2. Recursively splits oversized sections by paragraph (\n\n) -> line (\n) -> sentence (. ! ?) -> words.
// 3. Applies sliding-window overlap at word boundaries so meaning across boundaries is preserved.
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

	sections := splitByHeadings(normalized)
	var segments []Segment
	idx := 0

	for _, sec := range sections {
		pieces := recursiveSplit(sec.body, opts.ChunkSize, opts.ChunkOverlap)
		for _, piece := range pieces {
			trimmed := strings.TrimSpace(piece)
			if trimmed == "" {
				continue
			}
			segments = append(segments, Segment{
				Index:         idx,
				Heading:       sec.heading,
				Content:       trimmed,
				TokenEstimate: estimateTokens(trimmed),
			})
			idx++
		}
	}
	return segments
}

type section struct {
	heading string
	body    string
}

func splitByHeadings(text string) []section {
	lines := strings.Split(text, "\n")
	var out []section
	var currentHeading string
	var buf []string

	flush := func() {
		body := strings.TrimSpace(strings.Join(buf, "\n"))
		if body != "" {
			out = append(out, section{heading: currentHeading, body: body})
		}
		buf = nil
	}

	for _, line := range lines {
		if m := headingLineRe.FindStringSubmatch(strings.TrimSpace(line)); len(m) == 3 {
			flush()
			currentHeading = strings.TrimSpace(m[2])
			continue
		}
		buf = append(buf, line)
	}
	flush()
	return out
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

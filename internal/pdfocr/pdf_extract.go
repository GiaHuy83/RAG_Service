package pdfocr

import (
	"bytes"
	"compress/flate"
	"compress/zlib"
	"encoding/hex"
	"errors"
	"io"
	"math"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

const maxDecompressedStreamBytes = 16 << 20 // 16 MiB safety cap per stream

// PDFExtractResult holds Tier-1 pure-Go text extraction output and OCR necessity metrics.
type PDFExtractResult struct {
	Text          string
	Pages         int
	CharsPerPage  int
	ReadableRatio float64
	NeedsOCR      bool
}

// DetectMIME inspects magic bytes first, then filename extension, then declared MIME type.
func DetectMIME(filename, declared string, data []byte) string {
	if len(data) >= 5 && bytes.HasPrefix(data, []byte("%PDF-")) {
		return "application/pdf"
	}
	if len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}) {
		return "image/png"
	}
	if len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF {
		return "image/jpeg"
	}
	if len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")) {
		return "image/webp"
	}

	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(filename)))
	switch ext {
	case ".pdf":
		return "application/pdf"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".md", ".markdown":
		return "text/markdown"
	case ".csv":
		return "text/csv"
	case ".json":
		return "application/json"
	case ".txt", ".log":
		return "text/plain"
	}

	dec := strings.ToLower(strings.TrimSpace(strings.Split(declared, ";")[0]))
	if dec != "" && dec != "application/octet-stream" {
		return dec
	}
	if utf8.Valid(data) {
		return "text/plain"
	}
	return "application/octet-stream"
}

func IsImageMIME(mime string) bool {
	switch strings.ToLower(strings.TrimSpace(mime)) {
	case "image/png", "image/jpeg", "image/webp":
		return true
	default:
		return false
	}
}

func IsTextMIME(mime string) bool {
	m := strings.ToLower(strings.TrimSpace(mime))
	return strings.HasPrefix(m, "text/") || m == "application/json"
}

var (
	pageMarkerRe     = regexp.MustCompile(`/Type\s*/Page\b`)
	streamHeaderRe   = regexp.MustCompile(`(?s)<<(.*?)>>\s*stream\r?\n`)
	bfCharBlockRe    = regexp.MustCompile(`(?s)beginbfchar\s*(.*?)\s*endbfchar`)
	bfRangeBlockRe   = regexp.MustCompile(`(?s)beginbfrange\s*(.*?)\s*endbfrange`)
	hexPairRe        = regexp.MustCompile(`<([0-9A-Fa-f]+)>\s*<([0-9A-Fa-f]+)>`)
	bfRangeLineRe    = regexp.MustCompile(`<([0-9A-Fa-f]+)>\s*<([0-9A-Fa-f]+)>\s*<([0-9A-Fa-f]+)>`)
	numberedTitleRe  = regexp.MustCompile(`^(\d+(\.\d+)*|[IVXLCDM]+)\.\s+\S+`)
	vietHeadingRe    = regexp.MustCompile(`^(?i)(chương|điều|phần|mục)\s+[0-9IVXLCDM]+`)
	pageFooterRe     = regexp.MustCompile(`(?i)^(page|trang)\s+\d+(\s*(of|/)\s*\d+)?$|^-\s*\d+\s*-$`)
	bulletPrefixRe   = regexp.MustCompile(`^[•●▪■◦▪‣]\s*`)
	multiNewlineRe   = regexp.MustCompile(`\n{3,}`)
	multiSpaceLineRe = regexp.MustCompile(`[ \t]{2,}`)
)

// ExtractPDFText performs pure-Go Tier-1 text extraction (no CGO, no external PDF binary).
func ExtractPDFText(data []byte) (*PDFExtractResult, error) {
	if !bytes.HasPrefix(data, []byte("%PDF-")) {
		return nil, errors.New("not a valid PDF header")
	}

	pages := len(pageMarkerRe.FindAll(data, -1))
	if pages < 1 {
		pages = 1
	}

	// Collect all decompressed non-image, non-xref streams
	type pdfStream struct {
		dict string
		raw  []byte
	}
	var streams []pdfStream

	pos := 0
	for pos < len(data) {
		loc := streamHeaderRe.FindIndex(data[pos:])
		if loc == nil {
			break
		}
		matchStart := pos + loc[0]
		headerEnd := pos + loc[1]
		sub := streamHeaderRe.FindSubmatch(data[matchStart:headerEnd])
		dict := ""
		if len(sub) > 1 {
			dict = string(sub[1])
		}

		endIdx := bytes.Index(data[headerEnd:], []byte("endstream"))
		if endIdx < 0 {
			break
		}
		streamBytes := bytes.TrimRight(data[headerEnd:headerEnd+endIdx], "\r\n")
		pos = headerEnd + endIdx + len("endstream")

		if strings.Contains(dict, "/Subtype /Image") || strings.Contains(dict, "/Subtype/Image") ||
			strings.Contains(dict, "/Type /XRef") || strings.Contains(dict, "/Type/XRef") {
			continue
		}

		decoded := decodePDFStream(dict, streamBytes)
		if len(decoded) > 0 {
			streams = append(streams, pdfStream{dict: dict, raw: decoded})
		}
	}

	// Pass 1: Build ToUnicode CMap lookup across any CMap streams
	cmap := make(map[string]string)
	for _, st := range streams {
		if bytes.Contains(st.raw, []byte("begincmap")) {
			parseCMap(st.raw, cmap)
		}
	}

	// Pass 2: Extract text from content streams
	var out strings.Builder
	for _, st := range streams {
		if bytes.Contains(st.raw, []byte("begincmap")) {
			continue
		}
		if bytes.Contains(st.raw, []byte("BT")) || bytes.Contains(st.raw, []byte("Tj")) || bytes.Contains(st.raw, []byte("TJ")) {
			txt := extractContentStreamText(st.raw, cmap)
			if strings.TrimSpace(txt) != "" {
				out.WriteString(txt)
				out.WriteString("\n\n")
			}
		}
	}

	cleaned := PromoteHeadings(out.String())
	printable, ratio := measureReadability(cleaned)
	charsPerPage := printable / pages
	needsOCR := charsPerPage < 120 || ratio < 0.78

	return &PDFExtractResult{
		Text:          cleaned,
		Pages:         pages,
		CharsPerPage:  charsPerPage,
		ReadableRatio: ratio,
		NeedsOCR:      needsOCR,
	}, nil
}

func decodePDFStream(dict string, raw []byte) []byte {
	cur := raw
	if strings.Contains(dict, "/ASCIIHexDecode") {
		var hexOnly strings.Builder
		for _, b := range cur {
			if (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F') {
				hexOnly.WriteByte(b)
			}
		}
		if dec, err := hex.DecodeString(hexOnly.String()); err == nil {
			cur = dec
		}
	}
	if strings.Contains(dict, "/FlateDecode") {
		if zr, err := zlib.NewReader(bytes.NewReader(cur)); err == nil {
			dec, err2 := io.ReadAll(io.LimitReader(zr, maxDecompressedStreamBytes))
			_ = zr.Close()
			if err2 == nil || len(dec) > 0 {
				return dec
			}
		}
		// Fallback to raw deflate
		fr := flate.NewReader(bytes.NewReader(cur))
		dec, err := io.ReadAll(io.LimitReader(fr, maxDecompressedStreamBytes))
		_ = fr.Close()
		if err == nil || len(dec) > 0 {
			return dec
		}
		return nil
	}
	return cur
}

func parseCMap(raw []byte, cmap map[string]string) {
	s := string(raw)
	for _, blk := range bfCharBlockRe.FindAllStringSubmatch(s, -1) {
		for _, m := range hexPairRe.FindAllStringSubmatch(blk[1], -1) {
			src := strings.ToUpper(m[1])
			dst := decodeHexUTF16OrBytes(m[2])
			if dst != "" {
				cmap[src] = dst
			}
		}
	}
	for _, blk := range bfRangeBlockRe.FindAllStringSubmatch(s, -1) {
		for _, m := range bfRangeLineRe.FindAllStringSubmatch(blk[1], -1) {
			startVal, err1 := strconv.ParseUint(m[1], 16, 32)
			endVal, err2 := strconv.ParseUint(m[2], 16, 32)
			dstStart, err3 := strconv.ParseUint(m[3], 16, 32)
			if err1 != nil || err2 != nil || err3 != nil || endVal < startVal || endVal-startVal > 512 {
				continue
			}
			width := len(m[1])
			dstWidth := len(m[3])
			for code := startVal; code <= endVal; code++ {
				srcHex := strings.ToUpper(padHex(code, width))
				dstHex := padHex(dstStart+(code-startVal), dstWidth)
				if decoded := decodeHexUTF16OrBytes(dstHex); decoded != "" {
					cmap[srcHex] = decoded
				}
			}
		}
	}
}

func padHex(v uint64, width int) string {
	h := strconv.FormatUint(v, 16)
	for len(h) < width {
		h = "0" + h
	}
	return h
}

func decodeHexUTF16OrBytes(h string) string {
	if len(h)%2 != 0 {
		h = "0" + h
	}
	b, err := hex.DecodeString(h)
	if err != nil || len(b) == 0 {
		return ""
	}
	if len(b) >= 2 && len(b)%2 == 0 {
		if len(b) >= 2 && b[0] == 0xFE && b[1] == 0xFF {
			b = b[2:]
		}
		u16 := make([]uint16, 0, len(b)/2)
		for i := 0; i+1 < len(b); i += 2 {
			u16 = append(u16, uint16(b[i])<<8|uint16(b[i+1]))
		}
		return string(utf16.Decode(u16))
	}
	return string(b)
}

func extractContentStreamText(raw []byte, cmap map[string]string) string {
	s := string(raw)
	var out strings.Builder
	n := len(s)
	i := 0
	var lastLiteral string
	var lastArray []string
	var pendingNums []float64
	var lastTmX, lastTmY float64
	var lastEmittedLen int
	var fontSize float64 = 11
	hasLastTm := false

	writeSpaceIfNeeded := func() {
		if out.Len() == 0 {
			return
		}
		cur := out.String()
		last := cur[len(cur)-1]
		if last != ' ' && last != '\n' && last != '\t' && last != '(' && last != '[' && last != '/' && last != '-' {
			out.WriteByte(' ')
		}
	}

	skipWS := func() {
		for i < n && (s[i] == ' ' || s[i] == '\t' || s[i] == '\r' || s[i] == '\n') {
			i++
		}
	}

	for i < n {
		skipWS()
		if i >= n {
			break
		}
		ch := s[i]

		// PDF comment
		if ch == '%' {
			for i < n && s[i] != '\n' && s[i] != '\r' {
				i++
			}
			continue
		}

		// Literal string (...)
		if ch == '(' {
			txt, next := readPDFLiteral(s, i)
			lastLiteral = txt
			i = next
			continue
		}

		// Hex string <...> (skip << >>)
		if ch == '<' {
			if i+1 < n && s[i+1] == '<' {
				i += 2
				continue
			}
			end := strings.IndexByte(s[i+1:], '>')
			if end >= 0 {
				hexStr := s[i+1 : i+1+end]
				lastLiteral = decodePDFHexString(hexStr, cmap)
				i = i + 1 + end + 1
				continue
			}
			i++
			continue
		}

		// Array [...] for TJ
		if ch == '[' {
			items, next := readPDFArray(s, i, cmap)
			lastArray = items
			i = next
			continue
		}

		// Token / operator or number
		start := i
		for i < n && !isPDFDelimiter(s[i]) {
			i++
		}
		if start == i {
			i++
			continue
		}
		tok := s[start:i]
		if num, err := strconv.ParseFloat(tok, 64); err == nil {
			pendingNums = append(pendingNums, num)
			if len(pendingNums) > 8 {
				pendingNums = pendingNums[len(pendingNums)-8:]
			}
			continue
		}

		switch tok {
		case "Tf":
			if len(pendingNums) >= 1 && pendingNums[len(pendingNums)-1] > 2 && pendingNums[len(pendingNums)-1] < 72 {
				fontSize = pendingNums[len(pendingNums)-1]
			}
		case "Tj":
			if lastLiteral != "" {
				out.WriteString(lastLiteral)
				lastEmittedLen += utf8.RuneCountInString(lastLiteral)
				lastLiteral = ""
			}
		case "'", `"`:
			out.WriteByte('\n')
			if lastLiteral != "" {
				out.WriteString(lastLiteral)
				lastEmittedLen = utf8.RuneCountInString(lastLiteral)
				lastLiteral = ""
			}
		case "TJ":
			for _, part := range lastArray {
				out.WriteString(part)
				lastEmittedLen += utf8.RuneCountInString(part)
			}
			lastArray = nil
		case "T*":
			out.WriteByte('\n')
			lastEmittedLen = 0
		case "Td", "TD":
			if len(pendingNums) >= 2 {
				tx := pendingNums[len(pendingNums)-2]
				ty := pendingNums[len(pendingNums)-1]
				absY := math.Abs(ty)
				if absY > 20 {
					out.WriteString("\n\n")
					lastEmittedLen = 0
				} else if absY > 2.5 {
					out.WriteByte('\n')
					lastEmittedLen = 0
				} else if tx > fontSize*0.25 {
					writeSpaceIfNeeded()
				}
				lastTmX += tx
				lastTmY += ty
				hasLastTm = true
			}
		case "Tm":
			if len(pendingNums) >= 6 {
				x := pendingNums[len(pendingNums)-2]
				y := pendingNums[len(pendingNums)-1]
				if !hasLastTm {
					hasLastTm = true
				} else {
					dy := math.Abs(y - lastTmY)
					if dy > 22 {
						out.WriteString("\n\n")
					} else if dy > 2.5 {
						out.WriteByte('\n')
					} else {
						// Same horizontal line across BT/ET or Tm jumps: only insert space if X actually jumped past previous text
						estPrevEnd := lastTmX + float64(lastEmittedLen)*fontSize*0.48
						if x-estPrevEnd > fontSize*0.22 {
							writeSpaceIfNeeded()
						}
					}
				}
				lastTmX = x
				lastTmY = y
				lastEmittedLen = 0
			}
		case "ET":
			// Do NOT emit a newline or reset lastTmY on ET: Word/Acrobat emit separate BT...ET blocks
			// for individual words or letter fragments on the exact same horizontal line.
		}
		pendingNums = nil
	}

	return out.String()
}

func isPDFDelimiter(b byte) bool {
	switch b {
	case ' ', '\t', '\r', '\n', '(', ')', '<', '>', '[', ']', '{', '}', '/', '%':
		return true
	default:
		return false
	}
}

func readPDFLiteral(s string, start int) (string, int) {
	i := start + 1
	n := len(s)
	depth := 1
	var raw []byte
	for i < n && depth > 0 {
		ch := s[i]
		if ch == '\\' && i+1 < n {
			i++
			esc := s[i]
			switch esc {
			case 'n':
				raw = append(raw, '\n')
			case 'r':
				raw = append(raw, '\r')
			case 't':
				raw = append(raw, '\t')
			case 'b':
				raw = append(raw, '\b')
			case 'f':
				raw = append(raw, '\f')
			case '(', ')', '\\':
				raw = append(raw, esc)
			case '\r':
				if i+1 < n && s[i+1] == '\n' {
					i++
				}
			case '\n':
				// line continuation
			default:
				if esc >= '0' && esc <= '7' {
					oct := string(esc)
					for k := 0; k < 2 && i+1 < n && s[i+1] >= '0' && s[i+1] <= '7'; k++ {
						i++
						oct += string(s[i])
					}
					if v, err := strconv.ParseUint(oct, 8, 8); err == nil {
						raw = append(raw, byte(v))
					}
				} else {
					raw = append(raw, esc)
				}
			}
			i++
			continue
		}
		if ch == '(' {
			depth++
			raw = append(raw, ch)
			i++
			continue
		}
		if ch == ')' {
			depth--
			if depth == 0 {
				i++
				break
			}
			raw = append(raw, ch)
			i++
			continue
		}
		raw = append(raw, ch)
		i++
	}

	if len(raw) >= 2 && raw[0] == 0xFE && raw[1] == 0xFF {
		u16 := make([]uint16, 0, (len(raw)-2)/2)
		for j := 2; j+1 < len(raw); j += 2 {
			u16 = append(u16, uint16(raw[j])<<8|uint16(raw[j+1]))
		}
		return string(utf16.Decode(u16)), i
	}
	if utf8.Valid(raw) {
		return string(raw), i
	}
	return decodeWinAnsi(raw), i
}

// decodeWinAnsi maps single-byte Windows-1252 / PDF WinAnsiEncoding bytes into clean UTF-8.
func decodeWinAnsi(raw []byte) string {
	var b strings.Builder
	b.Grow(len(raw))
	for _, c := range raw {
		if c < 0x80 {
			b.WriteByte(c)
			continue
		}
		switch c {
		case 0x80:
			b.WriteRune('€')
		case 0x85:
			b.WriteString("...")
		case 0x91, 0x92:
			b.WriteByte('\'')
		case 0x93, 0x94:
			b.WriteByte('"')
		case 0x95:
			b.WriteRune('•')
		case 0x96:
			b.WriteRune('–')
		case 0x97:
			b.WriteRune('—')
		case 0x99:
			b.WriteString("™")
		default:
			if c >= 0xA0 {
				b.WriteRune(rune(c))
			}
		}
	}
	return b.String()
}

func decodePDFHexString(hexStr string, cmap map[string]string) string {
	var clean strings.Builder
	for i := 0; i < len(hexStr); i++ {
		c := hexStr[i]
		if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F') {
			if c >= 'a' && c <= 'f' {
				c -= 'a' - 'A'
			}
			clean.WriteByte(c)
		}
	}
	h := clean.String()
	if h == "" {
		return ""
	}
	if len(cmap) > 0 {
		// Try 4-hex-digit glyph codes first, then 2-hex-digit
		if len(h)%4 == 0 {
			var sb strings.Builder
			matched := false
			for i := 0; i < len(h); i += 4 {
				if val, ok := cmap[h[i:i+4]]; ok {
					sb.WriteString(val)
					matched = true
				} else if val2, ok2 := cmap[h[i:i+2]]; ok2 {
					sb.WriteString(val2)
					matched = true
				}
			}
			if matched {
				return sb.String()
			}
		}
		if len(h)%2 == 0 {
			var sb strings.Builder
			matched := false
			for i := 0; i < len(h); i += 2 {
				if val, ok := cmap[h[i:i+2]]; ok {
					sb.WriteString(val)
					matched = true
				}
			}
			if matched {
				return sb.String()
			}
		}
	}
	return decodeHexUTF16OrBytes(h)
}

func readPDFArray(s string, start int, cmap map[string]string) ([]string, int) {
	i := start + 1
	n := len(s)
	var parts []string
	for i < n {
		for i < n && (s[i] == ' ' || s[i] == '\t' || s[i] == '\r' || s[i] == '\n') {
			i++
		}
		if i >= n {
			break
		}
		if s[i] == ']' {
			i++
			break
		}
		if s[i] == '(' {
			lit, next := readPDFLiteral(s, i)
			parts = append(parts, lit)
			i = next
			continue
		}
		if s[i] == '<' {
			end := strings.IndexByte(s[i+1:], '>')
			if end >= 0 {
				parts = append(parts, decodePDFHexString(s[i+1:i+1+end], cmap))
				i = i + 1 + end + 1
				continue
			}
			i++
			continue
		}
		numStart := i
		for i < n && !isPDFDelimiter(s[i]) {
			i++
		}
		if numStart == i {
			i++
			continue
		}
		if num, err := strconv.ParseFloat(s[numStart:i], 64); err == nil && num < -120 {
			parts = append(parts, " ")
		}
	}
	return parts, i
}

// PromoteHeadings cleans mojibake, joins broken PDF soft-wraps, strips running page footers,
// normalizes bullet points, and converts standalone section titles into clean Markdown ## headings.
func PromoteHeadings(text string) string {
	text = cleanPDFMojibake(text)
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	// Repair hyphenated line wraps: "inter-\nface" -> "interface"
	text = regexp.MustCompile(`([A-Za-zÀ-ỹ])-\n([a-zà-ỹ])`).ReplaceAllString(text, "$1$2")

	rawLines := strings.Split(text, "\n")
	hasMarkdownHeadings := false
	for _, l := range rawLines {
		if strings.HasPrefix(strings.TrimSpace(l), "#") {
			hasMarkdownHeadings = true
			break
		}
	}

	// Pass 1: clean individual lines & drop standalone page numbers
	lines := make([]string, 0, len(rawLines))
	for _, raw := range rawLines {
		line := multiSpaceLineRe.ReplaceAllString(strings.TrimSpace(raw), " ")
		if line == "" {
			lines = append(lines, "")
			continue
		}
		if pageFooterRe.MatchString(line) {
			continue
		}
		if bulletPrefixRe.MatchString(line) {
			line = "- " + strings.TrimSpace(bulletPrefixRe.ReplaceAllString(line, ""))
		}
		lines = append(lines, line)
	}

	// Pass 2: reflow soft-wrapped lines inside paragraphs & promote headings
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if line == "" {
			out = append(out, "")
			continue
		}
		isHeading := strings.HasPrefix(line, "#")
		if !isHeading && !hasMarkdownHeadings && utf8.RuneCountInString(line) <= 90 &&
			!strings.HasSuffix(line, ".") && !strings.HasSuffix(line, ",") && !strings.HasSuffix(line, ";") {
			if vietHeadingRe.MatchString(line) || numberedTitleRe.MatchString(line) {
				line = "## " + line
				isHeading = true
			} else if isMostlyUppercase(line) && utf8.RuneCountInString(line) >= 5 {
				line = "## " + line
				isHeading = true
			}
		}

		isList := strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ") || numberedTitleRe.MatchString(line)
		isTable := strings.HasPrefix(line, "|")
		if isHeading {
			if len(out) > 0 && out[len(out)-1] != "" {
				out = append(out, "")
			}
			out = append(out, line, "")
			continue
		}
		if !isList && !isTable && len(out) > 0 {
			prev := out[len(out)-1]
			if prev != "" && !strings.HasPrefix(prev, "#") && !strings.HasPrefix(prev, "|") && shouldMergeWrappedLine(prev, line) {
				out[len(out)-1] = prev + " " + line
				continue
			}
		}
		out = append(out, line)
	}

	joined := strings.Join(out, "\n")
	return strings.TrimSpace(multiNewlineRe.ReplaceAllString(joined, "\n\n"))
}

func shouldMergeWrappedLine(prev, next string) bool {
	if strings.HasSuffix(prev, ".") || strings.HasSuffix(prev, "!") || strings.HasSuffix(prev, "?") || strings.HasSuffix(prev, ":") {
		return false
	}
	r, _ := utf8.DecodeRuneInString(next)
	if r == utf8.RuneError {
		return false
	}
	// Merge if next line starts with lowercase letter, punctuation, or prev is a short broken fragment
	if unicode.IsLower(r) || r == ',' || r == '.' || r == ')' || r == ';' {
		return true
	}
	return utf8.RuneCountInString(prev) < 40 && utf8.RuneCountInString(next) < 60
}

var mojibakeReplacer = strings.NewReplacer(
	"â€“", "–",
	"â€”", "—",
	"â€˜", "'",
	"â€™", "'",
	"â€œ", "\"",
	"â€\u009d", "\"",
	"â€¢", "- ",
	"Â©", "©",
	"Â®", "®",
	"Â ", " ",
	"\uFEFF", "",
	"\f", "\n\n",
	"\v", "\n",
	"\uFFFD", "",
	"ï¿½", "",
)

func cleanPDFMojibake(s string) string {
	return mojibakeReplacer.Replace(s)
}

func isMostlyUppercase(s string) bool {
	letters := 0
	uppers := 0
	for _, r := range s {
		if unicode.IsLetter(r) {
			letters++
			if unicode.IsUpper(r) {
				uppers++
			}
		}
	}
	return letters >= 4 && uppers*10 >= letters*8
}

func measureReadability(text string) (int, float64) {
	printable := 0
	nonSpace := 0
	for _, r := range text {
		if unicode.IsSpace(r) {
			continue
		}
		nonSpace++
		if r == unicode.ReplacementChar {
			continue
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) {
			printable++
		}
	}
	if nonSpace == 0 {
		return 0, 0
	}
	return printable, float64(printable) / float64(nonSpace)
}

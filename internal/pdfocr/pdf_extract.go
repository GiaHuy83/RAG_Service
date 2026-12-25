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

const (
	maxDecompressedStreamBytes = 16 << 20 // 16 MiB cap per individual stream
	maxTotalDecompressedBytes  = 48 << 20 // 48 MiB total decompressed cap per PDF (Render Free 512MB safety)
)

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
	pageMarkerRe        = regexp.MustCompile(`/Type\s*/Page\b`)
	streamKwRe          = regexp.MustCompile(`>>\s*stream(?:\r\n|\n|\r)`)
	objHeaderRe         = regexp.MustCompile(`\b(\d+)\s+\d+\s+obj\b`)
	objRefRe            = regexp.MustCompile(`\b(\d+)\s+0\s+R\b`)
	toUnicodeRefRe      = regexp.MustCompile(`/ToUnicode\s+(\d+)\s+0\s+R`)
	resourcesRefRe      = regexp.MustCompile(`/Resources\s+(\d+)\s+0\s+R`)
	fontDictRefRe       = regexp.MustCompile(`/Font\s+(\d+)\s+0\s+R`)
	contentsArrRe       = regexp.MustCompile(`(?s)/Contents\s*\[(.*?)\]`)
	contentsSingleRe    = regexp.MustCompile(`/Contents\s+(\d+)\s+0\s+R`)
	inlineFontToUniRe   = regexp.MustCompile(`(?s)/([A-Za-z0-9_.+-]+)\s*<<[^>]*?/ToUnicode\s+(\d+)\s+0\s+R`)
	fontResRefRe        = regexp.MustCompile(`/([A-Za-z0-9_.+-]+)\s+(\d+)\s+0\s+R`)
	bfCharBlockRe       = regexp.MustCompile(`(?s)beginbfchar\s*(.*?)\s*endbfchar`)
	bfRangeBlockRe      = regexp.MustCompile(`(?s)beginbfrange\s*(.*?)\s*endbfrange`)
	bfRangeArrRe        = regexp.MustCompile(`(?s)<([0-9A-Fa-f]+)>\s*<([0-9A-Fa-f]+)>\s*\[(.*?)\]`)
	bfRangeLineRe       = regexp.MustCompile(`<([0-9A-Fa-f]+)>\s*<([0-9A-Fa-f]+)>\s*<([0-9A-Fa-f]+)>`)
	hexTokenRe          = regexp.MustCompile(`<([0-9A-Fa-f]+)>`)
	hexPairRe           = regexp.MustCompile(`<([0-9A-Fa-f]+)>\s*<([0-9A-Fa-f]+)>`)
	numberedTitleRe     = regexp.MustCompile(`^(\d+(\.\d+)*|[IVXLCDM]+)\.\s+\S+`)
	structHeadingRe     = regexp.MustCompile(`^(?i)(chương|điều|phần|mục|chapter|part|section|appendix)\s+[0-9IVXLCDM]+(?:[.:\s-]|$)`)
	stepHeadingRe       = regexp.MustCompile(`^(?i)(step|bước|task)\s+\d+[.: -]+\S+`)
	knownSectionTitleRe = regexp.MustCompile(`^(?i)(topology|addressing table|objectives|background\s*/\s*scenario|background|scenario|instructions|requirements|prerequisites|overview|summary|reflection|reflection questions)$`)
	pageFooterRe        = regexp.MustCompile(`(?i)^(page|trang)\s+\d+(\s*(of|/)\s*\d+)?$|^\d+\s*/\s*\d+$|^-\s*\d+\s*-$`)
	trailingPageRe      = regexp.MustCompile(`(?i)(?:\s{2,}|\t)(page|trang)\s+\d+\s*(of|/)\s*\d+\s*$`)
	splitVerticalPageRe = regexp.MustCompile(`(?im)^[ \t]*(page|trang)[ \t]*\n+[ \t]*\d+[ \t]*\n+[ \t]*(of|/)[ \t]*\n+[ \t]*\d+[ \t]*$`)
	bulletPrefixRe      = regexp.MustCompile(`^[•●▪■◦‣]\s*`)
	hyphenWrapRe        = regexp.MustCompile(`([A-Za-zÀ-ỹ])-\n([a-zà-ỹ])`)
	multiNewlineRe      = regexp.MustCompile(`\n{3,}`)
	multiSpaceOnlyRe    = regexp.MustCompile(` {2,}`)
	tabSpaceRe          = regexp.MustCompile(` *\t *`)
)

// Full Windows-1252 / PDF WinAnsiEncoding mapping for 0x80..0x9F.
var win1252Table = [32]rune{
	'€', 0, '‚', 'ƒ', '„', '…', '†', '‡',
	'ˆ', '‰', 'Š', '‹', 'Œ', 0, 'Ž', 0,
	0, '\'', '\'', '"', '"', '•', '–', '—',
	'˜', '™', 'š', '›', 'œ', 0, 'ž', 'Ÿ',
}

type pdfCell struct {
	x    float64
	text string
}

type pdfLine struct {
	text            string
	cells           []pdfCell
	maxFont         float64
	paraBreakBefore bool
}

// ExtractPDFText performs pure-Go Tier-1 text extraction (no CGO, no external PDF binary).
func ExtractPDFText(data []byte) (*PDFExtractResult, error) {
	if !bytes.HasPrefix(data, []byte("%PDF-")) {
		return nil, errors.New("not a valid PDF header")
	}

	pages := len(pageMarkerRe.FindAll(data, -1))
	if pages < 1 {
		pages = 1
	}

	type contentStream struct {
		objID int
		raw   []byte
	}
	var contentStreams []contentStream
	cmapByObj := make(map[int]map[string]string)
	fallbackCMap := make(map[string]string)
	var metaBuf bytes.Buffer
	totalDecompressed := 0

	pos := 0
	for pos < len(data) {
		loc := streamKwRe.FindIndex(data[pos:])
		if loc == nil {
			metaBuf.Write(data[pos:])
			break
		}
		kwStart := pos + loc[0]
		headerEnd := pos + loc[1]
		metaBuf.Write(data[pos : kwStart+2])
		metaBuf.WriteByte('\n')

		lookStart := pos
		if kwStart-4096 > lookStart {
			lookStart = kwStart - 4096
		}
		window := data[lookStart : kwStart+2]
		objMatches := objHeaderRe.FindAllSubmatchIndex(window, -1)
		objID := 0
		dict := string(window)
		if len(objMatches) > 0 {
			last := objMatches[len(objMatches)-1]
			objID, _ = strconv.Atoi(string(window[last[2]:last[3]]))
			dict = string(window[last[1]:])
		}

		endIdx := bytes.Index(data[headerEnd:], []byte("endstream"))
		if endIdx < 0 {
			break
		}
		streamBytes := bytes.TrimRight(data[headerEnd:headerEnd+endIdx], "\r\n")
		pos = headerEnd + endIdx + len("endstream")

		// Skip images, cross-ref tables, and embedded binary TrueType/OpenType/CFF font programs
		if strings.Contains(dict, "/Subtype /Image") || strings.Contains(dict, "/Subtype/Image") ||
			strings.Contains(dict, "/Type /XRef") || strings.Contains(dict, "/Type/XRef") ||
			strings.Contains(dict, "/Length1") ||
			strings.Contains(dict, "/Subtype /Type1C") || strings.Contains(dict, "/Subtype/Type1C") ||
			strings.Contains(dict, "/Subtype /CIDFontType0C") || strings.Contains(dict, "/Subtype/CIDFontType0C") ||
			strings.Contains(dict, "/Subtype /OpenType") || strings.Contains(dict, "/Subtype/OpenType") {
			continue
		}

		remainingBudget := maxTotalDecompressedBytes - totalDecompressed
		if remainingBudget <= 0 {
			break
		}
		streamCap := maxDecompressedStreamBytes
		if remainingBudget < streamCap {
			streamCap = remainingBudget
		}

		decoded := decodePDFStream(dict, streamBytes, int64(streamCap))
		if len(decoded) == 0 {
			continue
		}
		totalDecompressed += len(decoded)

		// Parse ToUnicode CMaps immediately and release raw CMap stream bytes
		if bytes.Contains(decoded, []byte("begincmap")) {
			cm := make(map[string]string)
			parseCMap(decoded, cm)
			if objID > 0 {
				cmapByObj[objID] = cm
			}
			for k, v := range cm {
				if _, exists := fallbackCMap[k]; !exists {
					fallbackCMap[k] = v
				}
			}
			continue
		}

		// Retain only actual text content streams; discard graphics-only/metadata streams immediately
		if bytes.Contains(decoded, []byte("BT")) || bytes.Contains(decoded, []byte("Tj")) || bytes.Contains(decoded, []byte("TJ")) {
			contentStreams = append(contentStreams, contentStream{objID: objID, raw: decoded})
		}
	}

	streamFontCMaps, globalFontCMaps := buildFontCMapIndexes(metaBuf.String(), cmapByObj)

	var allLines []pdfLine
	for idx := range contentStreams {
		st := contentStreams[idx]
		fontCMaps := streamFontCMaps[st.objID]
		if len(fontCMaps) == 0 {
			fontCMaps = globalFontCMaps
		}
		lines := extractContentStreamLines(st.raw, fontCMaps, fallbackCMap)
		contentStreams[idx].raw = nil // allow GC as we go
		if len(lines) > 0 {
			lines[0].paraBreakBefore = true
			allLines = append(allLines, lines...)
		}
	}

	tagged := renderLinesWithFontHeadingsAndTables(allLines)
	cleaned := PromoteHeadings(tagged)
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

// buildFontCMapIndexes maps each page's content-stream object ID to that page's own /Font ToUnicode CMaps
// (preventing page-local /F1 names from colliding across pages), plus a global fallback map.
func buildFontCMapIndexes(metaStr string, cmapByObj map[int]map[string]string) (map[int]map[string]map[string]string, map[string]map[string]string) {
	streamFonts := make(map[int]map[string]map[string]string)
	globalFonts := make(map[string]map[string]string)
	if len(cmapByObj) == 0 {
		return streamFonts, globalFonts
	}

	objChunks := make(map[int]string)
	fontObjToCMap := make(map[int]int)

	for _, rawChunk := range strings.Split(metaStr, "endobj") {
		hm := objHeaderRe.FindStringSubmatch(rawChunk)
		objID := 0
		body := rawChunk
		if len(hm) == 2 {
			objID, _ = strconv.Atoi(hm[1])
			if loc := objHeaderRe.FindStringIndex(rawChunk); loc != nil {
				body = rawChunk[loc[1]:]
			}
			if objID > 0 {
				objChunks[objID] = body
			}
		}
		if tm := toUnicodeRefRe.FindStringSubmatch(body); len(tm) == 2 && objID > 0 {
			cID, _ := strconv.Atoi(tm[1])
			fontObjToCMap[objID] = cID
		}
	}

	extractFontsFromChunk := func(chunk string, dst map[string]map[string]string) {
		for _, im := range inlineFontToUniRe.FindAllStringSubmatch(chunk, -1) {
			cID, _ := strconv.Atoi(im[2])
			if cm, ok := cmapByObj[cID]; ok {
				dst[im[1]] = cm
			}
		}
		for _, rm := range fontResRefRe.FindAllStringSubmatch(chunk, -1) {
			fontName := rm[1]
			refID, _ := strconv.Atoi(rm[2])
			if cmapID, ok := fontObjToCMap[refID]; ok {
				if cm, ok2 := cmapByObj[cmapID]; ok2 {
					dst[fontName] = cm
				}
			}
		}
	}

	extractFontsFromChunk(metaStr, globalFonts)

	for _, body := range objChunks {
		if !pageMarkerRe.MatchString(body) {
			continue
		}
		pageFonts := make(map[string]map[string]string)
		extractFontsFromChunk(body, pageFonts)
		if rm := resourcesRefRe.FindStringSubmatch(body); len(rm) == 2 {
			resID, _ := strconv.Atoi(rm[1])
			if resBody, ok := objChunks[resID]; ok {
				extractFontsFromChunk(resBody, pageFonts)
				if fm := fontDictRefRe.FindStringSubmatch(resBody); len(fm) == 2 {
					fDictID, _ := strconv.Atoi(fm[1])
					if fBody, ok2 := objChunks[fDictID]; ok2 {
						extractFontsFromChunk(fBody, pageFonts)
					}
				}
			}
		}
		if fm := fontDictRefRe.FindStringSubmatch(body); len(fm) == 2 {
			fDictID, _ := strconv.Atoi(fm[1])
			if fBody, ok := objChunks[fDictID]; ok {
				extractFontsFromChunk(fBody, pageFonts)
			}
		}
		if len(pageFonts) == 0 {
			continue
		}

		if arr := contentsArrRe.FindStringSubmatch(body); len(arr) == 2 {
			for _, cm := range objRefRe.FindAllStringSubmatch(arr[1], -1) {
				cObjID, _ := strconv.Atoi(cm[1])
				if cObjID > 0 {
					streamFonts[cObjID] = pageFonts
				}
			}
		} else if sm := contentsSingleRe.FindStringSubmatch(body); len(sm) == 2 {
			cObjID, _ := strconv.Atoi(sm[1])
			if cObjID > 0 {
				streamFonts[cObjID] = pageFonts
			}
		}
	}

	return streamFonts, globalFonts
}

func renderLinesWithFontHeadingsAndTables(lines []pdfLine) string {
	if len(lines) == 0 {
		return ""
	}
	fontWeights := make(map[int]int)
	for _, ln := range lines {
		t := strings.TrimSpace(ln.text)
		rc := utf8.RuneCountInString(t)
		if rc < 8 || ln.maxFont <= 0 {
			continue
		}
		bucket := int(math.Round(ln.maxFont * 2))
		fontWeights[bucket] += rc
	}
	bodyFont := 11.0
	bestWeight := 0
	for bucket, w := range fontWeights {
		if w > bestWeight {
			bestWeight = w
			bodyFont = float64(bucket) / 2.0
		}
	}

	cleanLineFooter := func(ln *pdfLine) {
		if len(ln.cells) >= 2 && pageFooterRe.MatchString(ln.cells[len(ln.cells)-1].text) {
			ln.cells = ln.cells[:len(ln.cells)-1]
			ln.text = trailingPageRe.ReplaceAllString(ln.text, "")
		}
	}
	for i := range lines {
		cleanLineFooter(&lines[i])
	}

	isMultiColRow := func(ln pdfLine) bool {
		return len(ln.cells) >= 2
	}

	isFontHeading := func(ln pdfLine) int {
		if bestWeight == 0 || len(ln.cells) >= 2 || strings.Contains(ln.text, "\t") {
			return 0
		}
		t := strings.TrimSpace(ln.text)
		rc := utf8.RuneCountInString(t)
		if rc < 2 || rc > 95 || strings.HasPrefix(t, "#") || pageFooterRe.MatchString(t) {
			return 0
		}
		if strings.HasSuffix(t, ".") || strings.HasSuffix(t, ",") || strings.HasSuffix(t, ";") {
			return 0
		}
		if ln.maxFont >= bodyFont+4.0 && ln.maxFont >= 15.0 {
			return 1
		}
		if ln.maxFont >= bodyFont+1.8 && ln.maxFont >= 12.5 {
			return 2
		}
		return 0
	}

	var out strings.Builder
	for i := 0; i < len(lines); i++ {
		ln := lines[i]

		// X-coordinate aligned table block (preserves empty skipped columns!)
		if isMultiColRow(ln) {
			tableRows := []pdfLine{ln}
			j := i + 1
			for j < len(lines) && isMultiColRow(lines[j]) {
				tableRows = append(tableRows, lines[j])
				j++
			}
			if mdTable := renderAlignedMarkdownTable(tableRows); mdTable != "" {
				if out.Len() > 0 {
					out.WriteString("\n\n")
				}
				out.WriteString(mdTable)
				out.WriteString("\n\n")
				i = j - 1
				continue
			}
		}

		lvl := isFontHeading(ln)
		if lvl > 0 {
			title := strings.TrimSpace(ln.text)
			for i+1 < len(lines) && !lines[i+1].paraBreakBefore && isFontHeading(lines[i+1]) == lvl &&
				math.Abs(lines[i+1].maxFont-ln.maxFont) <= 0.6 {
				title += " " + strings.TrimSpace(lines[i+1].text)
				i++
			}
			if out.Len() > 0 {
				out.WriteString("\n\n")
			}
			if lvl == 1 {
				out.WriteString("# ")
			} else {
				out.WriteString("## ")
			}
			out.WriteString(title)
			out.WriteString("\n\n")
			continue
		}

		if out.Len() > 0 {
			if ln.paraBreakBefore {
				out.WriteString("\n\n")
			} else {
				out.WriteByte('\n')
			}
		}
		out.WriteString(ln.text)
	}
	return out.String()
}

// renderAlignedMarkdownTable clusters cell X coordinates across all rows in a table block
// so rows with blank intermediate columns (e.g. missing Subnet Mask) stay aligned under the right header.
func renderAlignedMarkdownTable(rows []pdfLine) string {
	if len(rows) < 2 {
		return ""
	}
	const colTolerance = 38.0
	var anchors []float64
	var anchorCounts []int

	for _, r := range rows {
		for _, c := range r.cells {
			if strings.TrimSpace(c.text) == "" {
				continue
			}
			bestIdx := -1
			bestDist := colTolerance + 1
			for idx, ax := range anchors {
				if d := math.Abs(c.x - ax); d <= colTolerance && d < bestDist {
					bestDist = d
					bestIdx = idx
				}
			}
			if bestIdx >= 0 {
				n := anchorCounts[bestIdx]
				anchors[bestIdx] = (anchors[bestIdx]*float64(n) + c.x) / float64(n+1)
				anchorCounts[bestIdx] = n + 1
			} else {
				anchors = append(anchors, c.x)
				anchorCounts = append(anchorCounts, 1)
			}
		}
	}

	// Sort column anchors left-to-right
	for i := 0; i < len(anchors); i++ {
		for j := i + 1; j < len(anchors); j++ {
			if anchors[j] < anchors[i] {
				anchors[i], anchors[j] = anchors[j], anchors[i]
			}
		}
	}
	numCols := len(anchors)
	if numCols < 2 || numCols > 12 {
		return ""
	}

	var sb strings.Builder
	for rIdx, r := range rows {
		cols := make([]string, numCols)
		for _, c := range r.cells {
			txt := strings.ReplaceAll(strings.TrimSpace(c.text), "|", "\\|")
			if txt == "" {
				continue
			}
			bestCol := 0
			bestDist := math.Abs(c.x - anchors[0])
			for k := 1; k < numCols; k++ {
				if d := math.Abs(c.x - anchors[k]); d < bestDist {
					bestDist = d
					bestCol = k
				}
			}
			if cols[bestCol] == "" {
				cols[bestCol] = txt
			} else {
				cols[bestCol] += " " + txt
			}
		}
		if rIdx > 0 {
			sb.WriteByte('\n')
		}
		sb.WriteString("| " + strings.Join(cols, " | ") + " |")
		if rIdx == 0 {
			seps := make([]string, numCols)
			for k := 0; k < numCols; k++ {
				seps[k] = "---"
			}
			sb.WriteString("\n| " + strings.Join(seps, " | ") + " |")
		}
	}
	return sb.String()
}

func decodePDFStream(dict string, raw []byte, limitBytes int64) []byte {
	if limitBytes <= 0 {
		limitBytes = maxDecompressedStreamBytes
	}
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
			dec, err2 := io.ReadAll(io.LimitReader(zr, limitBytes))
			_ = zr.Close()
			if err2 == nil || len(dec) > 0 {
				return dec
			}
		}
		fr := flate.NewReader(bytes.NewReader(cur))
		dec, err := io.ReadAll(io.LimitReader(fr, limitBytes))
		_ = fr.Close()
		if err == nil || len(dec) > 0 {
			return dec
		}
		return nil
	}
	if int64(len(cur)) > limitBytes {
		return cur[:limitBytes]
	}
	return cur
}

func parseCMap(raw []byte, cmap map[string]string) {
	s := string(raw)
	for _, blk := range bfCharBlockRe.FindAllStringSubmatch(s, -1) {
		for _, m := range hexPairRe.FindAllStringSubmatch(blk[1], -1) {
			src := strings.ToUpper(m[1])
			dst := decodeCMapUTF16Hex(m[2])
			if dst != "" {
				cmap[src] = dst
			}
		}
	}
	for _, blk := range bfRangeBlockRe.FindAllStringSubmatch(s, -1) {
		for _, am := range bfRangeArrRe.FindAllStringSubmatch(blk[1], -1) {
			startVal, err1 := strconv.ParseUint(am[1], 16, 32)
			endVal, err2 := strconv.ParseUint(am[2], 16, 32)
			if err1 != nil || err2 != nil || endVal < startVal || endVal-startVal > 512 {
				continue
			}
			width := len(am[1])
			items := hexTokenRe.FindAllStringSubmatch(am[3], -1)
			for idx, item := range items {
				code := startVal + uint64(idx)
				if code > endVal {
					break
				}
				srcHex := strings.ToUpper(padHex(code, width))
				if decoded := decodeCMapUTF16Hex(item[1]); decoded != "" {
					cmap[srcHex] = decoded
				}
			}
		}
		scalarOnly := bfRangeArrRe.ReplaceAllString(blk[1], "")
		for _, m := range bfRangeLineRe.FindAllStringSubmatch(scalarOnly, -1) {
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
				if decoded := decodeCMapUTF16Hex(dstHex); decoded != "" {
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

// decodeCMapUTF16Hex decodes ToUnicode CMap target values (big-endian UTF-16BE per PDF spec)
// and normalizes Microsoft Word / Adobe Symbol Private Use Area codepoints.
func decodeCMapUTF16Hex(h string) string {
	if len(h)%2 != 0 {
		h = "0" + h
	}
	b, err := hex.DecodeString(h)
	if err != nil || len(b) == 0 {
		return ""
	}
	if len(b) == 1 {
		return normalizePDFSymbolRunes(decodeWinAnsi(b))
	}
	if len(b) >= 2 && b[0] == 0xFE && b[1] == 0xFF {
		b = b[2:]
	}
	u16 := make([]uint16, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		u16 = append(u16, uint16(b[i])<<8|uint16(b[i+1]))
	}
	return normalizePDFSymbolRunes(string(utf16.Decode(u16)))
}

// normalizePDFSymbolRunes translates Microsoft Word / Symbol / Wingdings Private Use Area glyphs
// (U+F000..U+F0FF) into standard readable Unicode characters and drops unprintable replacement runes.
func normalizePDFSymbolRunes(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == unicode.ReplacementChar {
			continue
		}
		switch r {
		case 0x00A0, 0xF020:
			b.WriteByte(' ')
			continue
		case 0xFB00:
			b.WriteString("ff")
			continue
		case 0xFB01:
			b.WriteString("fi")
			continue
		case 0xFB02:
			b.WriteString("fl")
			continue
		case 0xFB03:
			b.WriteString("ffi")
			continue
		case 0xFB04:
			b.WriteString("ffl")
			continue
		case 0xF0A9, 0xF0E3, 0xF0D3:
			b.WriteRune('©')
			continue
		case 0xF0AE, 0xF0E2, 0xF0D2:
			b.WriteRune('®')
			continue
		case 0xF099, 0xF0E4, 0xF0D4:
			b.WriteString("™")
			continue
		case 0xF0B7, 0xF0A7, 0xF0A8, 0xF076, 0xF0D8, 0xF09F, 0xF06C, 0xF0FC:
			b.WriteRune('•')
			continue
		case 0xF02D, 0xF096:
			b.WriteRune('–')
			continue
		case 0xF097, 0xF0BE:
			b.WriteRune('—')
			continue
		case 0xF0E0:
			b.WriteRune('→')
			continue
		}
		if r >= 0xF021 && r <= 0xF0FF {
			b.WriteString(decodeWinAnsi([]byte{byte(r - 0xF000)}))
			continue
		}
		if (r >= 0xE000 && r <= 0xF8FF) || r >= 0xF0000 {
			continue
		}
		if r < 0x20 && r != '\n' && r != '\r' && r != '\t' {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

type tjItem struct {
	text   string
	kern   float64
	isKern bool
}

func extractContentStreamText(raw []byte, cmap map[string]string) string {
	lines := extractContentStreamLines(raw, nil, cmap)
	var out strings.Builder
	for i, ln := range lines {
		if i > 0 {
			if ln.paraBreakBefore {
				out.WriteString("\n\n")
			} else {
				out.WriteByte('\n')
			}
		}
		out.WriteString(ln.text)
	}
	return out.String()
}

func extractContentStreamLines(raw []byte, fontCMaps map[string]map[string]string, fallbackCMap map[string]string) []pdfLine {
	s := string(raw)
	n := len(s)
	i := 0

	var lines []pdfLine
	var curLine strings.Builder
	var lastLineByte byte
	var curCells []pdfCell
	var curCell strings.Builder
	var curCellX float64
	hasCellX := false
	var curLineMaxFont float64
	nextParaBreak := false

	var lastLiteral string
	var lastTJ []tjItem
	var lastName string
	var pendingNums []float64
	var activeCMap map[string]string

	// PDF text state inside BT..ET (BT resets text matrix & line matrix to (0, 0) per ISO 32000-1 9.4.1)
	var tmX, tmY, curX float64
	tmScaleX, tmScaleY := 1.0, 1.0
	tfSize := 11.0
	leading := 0.0
	charSpacing, wordSpacing := 0.0, 0.0

	// Page-level position across BT..ET blocks
	var prevY, prevEndX, prevLineStartX float64
	prevFontSize := 11.0
	hasPrev := false

	effFont := func() float64 {
		sz := tfSize * tmScaleY
		if sz < 4 {
			sz = 11
		}
		if sz > 72 {
			sz = 72
		}
		return sz
	}

	writeByteToLine := func(b byte) {
		curLine.WriteByte(b)
		lastLineByte = b
		if b != '\t' {
			curCell.WriteByte(b)
		}
	}

	writeStrToLine := func(part string) {
		if part == "" {
			return
		}
		curLine.WriteString(part)
		lastLineByte = part[len(part)-1]
		curCell.WriteString(part)
	}

	flushCell := func() {
		if t := strings.TrimSpace(curCell.String()); t != "" {
			curCells = append(curCells, pdfCell{x: curCellX, text: t})
		}
		curCell.Reset()
		hasCellX = false
	}

	flushLine := func(paraAfter bool) {
		flushCell()
		if curLine.Len() > 0 {
			lines = append(lines, pdfLine{
				text:            curLine.String(),
				cells:           curCells,
				maxFont:         curLineMaxFont,
				paraBreakBefore: nextParaBreak,
			})
			curLine.Reset()
			lastLineByte = 0
			curCells = nil
			curLineMaxFont = 0
			nextParaBreak = paraAfter
		} else {
			curCells = nil
			if paraAfter {
				nextParaBreak = true
			}
		}
	}

	writeSpaceIfNeeded := func() {
		if curLine.Len() == 0 {
			return
		}
		if lastLineByte != ' ' && lastLineByte != '\t' && lastLineByte != '(' && lastLineByte != '[' && lastLineByte != '/' && lastLineByte != '-' {
			writeByteToLine(' ')
		}
	}

	emitSpan := func(txt string) {
		if txt == "" {
			return
		}
		ef := effFont()
		if hasPrev {
			dy := math.Abs(tmY - prevY)
			refFont := math.Max(ef, prevFontSize)
			if dy > refFont*1.75 {
				flushLine(true)
				prevLineStartX = curX
			} else if dy > refFont*0.35 {
				flushLine(false)
				prevLineStartX = curX
			} else {
				gap := curX - prevEndX
				if gap > ef*2.6 {
					flushCell()
					if curLine.Len() > 0 && lastLineByte != '\t' {
						writeByteToLine('\t')
					}
				} else if (gap > ef*0.20 || curX < prevLineStartX-ef*1.5) && !startsWithClosingPunct(txt) {
					writeSpaceIfNeeded()
				}
			}
		} else {
			prevLineStartX = curX
			hasPrev = true
		}

		if !hasCellX && strings.TrimSpace(txt) != "" {
			curCellX = curX
			hasCellX = true
		}

		parts := strings.Split(strings.ReplaceAll(txt, "\r\n", "\n"), "\n")
		for pIdx, part := range parts {
			if pIdx > 0 {
				flushLine(false)
				prevLineStartX = tmX
				if strings.TrimSpace(part) != "" {
					curCellX = tmX
					hasCellX = true
				}
			}
			writeStrToLine(part)
			if strings.TrimSpace(part) != "" && ef > curLineMaxFont {
				curLineMaxFont = ef
			}
		}

		w := estimateTextWidth(txt, ef, charSpacing, wordSpacing)
		curX += w
		prevEndX = curX
		prevY = tmY
		prevFontSize = ef
	}

	useFallbackCMap := func() map[string]string {
		if len(fontCMaps) == 0 || lastName == "" {
			return fallbackCMap
		}
		return nil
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

		if ch == '%' {
			for i < n && s[i] != '\n' && s[i] != '\r' {
				i++
			}
			continue
		}

		if ch == '/' {
			i++
			nameStart := i
			for i < n && !isPDFDelimiter(s[i]) {
				i++
			}
			lastName = s[nameStart:i]
			continue
		}

		if ch == '(' {
			txt, next := readPDFLiteral(s, i)
			lastLiteral = txt
			i = next
			continue
		}

		if ch == '<' {
			if i+1 < n && s[i+1] == '<' {
				i += 2
				continue
			}
			end := strings.IndexByte(s[i+1:], '>')
			if end >= 0 {
				hexStr := s[i+1 : i+1+end]
				lastLiteral = decodePDFHexString(hexStr, activeCMap, useFallbackCMap())
				i = i + 1 + end + 1
				continue
			}
			i++
			continue
		}

		if ch == '>' && i+1 < n && s[i+1] == '>' {
			i += 2
			continue
		}

		if ch == '[' {
			items, next := readPDFTJArray(s, i, activeCMap, useFallbackCMap())
			lastTJ = items
			i = next
			continue
		}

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
		case "BT":
			tmX, tmY, curX = 0, 0, 0
			tmScaleX, tmScaleY = 1, 1
		case "Tf":
			if len(pendingNums) >= 1 && pendingNums[len(pendingNums)-1] > 0 && pendingNums[len(pendingNums)-1] < 120 {
				tfSize = pendingNums[len(pendingNums)-1]
			}
			if lastName != "" && fontCMaps != nil {
				activeCMap = fontCMaps[lastName]
			}
		case "Tc":
			if len(pendingNums) >= 1 {
				charSpacing = pendingNums[len(pendingNums)-1]
			}
		case "Tw":
			if len(pendingNums) >= 1 {
				wordSpacing = pendingNums[len(pendingNums)-1]
			}
		case "TL":
			if len(pendingNums) >= 1 {
				leading = pendingNums[len(pendingNums)-1]
			}
		case "Td", "TD":
			if len(pendingNums) >= 2 {
				tx := pendingNums[len(pendingNums)-2]
				ty := pendingNums[len(pendingNums)-1]
				if tok == "TD" {
					leading = -ty
				}
				tmX += tx * tmScaleX
				tmY += ty * tmScaleY
				curX = tmX
			}
		case "Tm":
			if len(pendingNums) >= 6 {
				nLen := len(pendingNums)
				a, b := pendingNums[nLen-6], pendingNums[nLen-5]
				c, d := pendingNums[nLen-4], pendingNums[nLen-3]
				e, f := pendingNums[nLen-2], pendingNums[nLen-1]
				if sx := math.Hypot(a, c); sx > 0.01 {
					tmScaleX = sx
				}
				if sy := math.Hypot(b, d); sy > 0.01 {
					tmScaleY = sy
				}
				tmX = e
				tmY = f
				curX = tmX
			}
		case "T*":
			step := leading
			if math.Abs(step) < 0.01 {
				step = effFont() * 1.2
			}
			tmY -= step * tmScaleY
			curX = tmX
		case "Tj":
			if lastLiteral != "" {
				emitSpan(lastLiteral)
				lastLiteral = ""
			}
		case "'", `"`:
			if tok == `"` && len(pendingNums) >= 2 {
				wordSpacing = pendingNums[len(pendingNums)-2]
				charSpacing = pendingNums[len(pendingNums)-1]
			}
			step := leading
			if math.Abs(step) < 0.01 {
				step = effFont() * 1.2
			}
			tmY -= step * tmScaleY
			curX = tmX
			if lastLiteral != "" {
				emitSpan(lastLiteral)
				lastLiteral = ""
			}
		case "TJ":
			ef := effFont()
			for _, item := range lastTJ {
				if item.isKern {
					curX += (-item.kern / 1000.0) * ef
					continue
				}
				if item.text != "" {
					emitSpan(item.text)
				}
			}
			lastTJ = nil
		case "ET":
			// Keep prevY / prevEndX intact across BT..ET blocks so same-line runs merge cleanly.
		}
		pendingNums = nil
	}

	flushLine(false)
	return lines
}

func startsWithClosingPunct(s string) bool {
	r, _ := utf8.DecodeRuneInString(s)
	switch r {
	case '.', ',', ';', ':', '!', '?', ')', ']':
		return true
	default:
		return false
	}
}

func estimateTextWidth(txt string, fontSize, charSpacing, wordSpacing float64) float64 {
	total := 0.0
	for _, r := range txt {
		var factor float64
		switch {
		case r == ' ':
			factor = 0.28
			total += wordSpacing
		case strings.ContainsRune("ilIjtfr.,:;'!/|()[]-", r):
			factor = 0.29
		case r == 'm' || r == 'w' || r == 'M' || r == 'W' || r == '@' || r == '%' || r == '©' || r == '®':
			factor = 0.72
		case unicode.IsUpper(r):
			factor = 0.60
		default:
			factor = 0.50
		}
		total += factor*fontSize + charSpacing
	}
	return total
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
		return normalizePDFSymbolRunes(string(utf16.Decode(u16))), i
	}
	if utf8.Valid(raw) {
		return normalizePDFSymbolRunes(string(raw)), i
	}
	return normalizePDFSymbolRunes(decodeWinAnsi(raw)), i
}

// decodeWinAnsi maps single-byte Windows-1252 / PDF WinAnsiEncoding bytes into clean UTF-8.
func decodeWinAnsi(raw []byte) string {
	var b strings.Builder
	b.Grow(len(raw))
	for _, c := range raw {
		if c < 0x80 {
			if c >= 0x20 || c == '\n' || c == '\r' || c == '\t' {
				b.WriteByte(c)
			}
			continue
		}
		if c < 0xA0 {
			if r := win1252Table[c-0x80]; r != 0 {
				b.WriteRune(r)
			}
			continue
		}
		b.WriteRune(rune(c))
	}
	return b.String()
}

func decodePDFHexString(hexStr string, activeCMap, fallbackCMap map[string]string) string {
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

	lookup := func(code string) (string, bool) {
		if activeCMap != nil {
			if v, ok := activeCMap[code]; ok {
				return v, true
			}
		}
		if fallbackCMap != nil {
			if v, ok := fallbackCMap[code]; ok {
				return v, true
			}
		}
		return "", false
	}

	if len(activeCMap) > 0 || len(fallbackCMap) > 0 {
		if len(h)%4 == 0 {
			var sb strings.Builder
			matched := 0
			for i := 0; i < len(h); i += 4 {
				code := h[i : i+4]
				if val, ok := lookup(code); ok {
					sb.WriteString(val)
					matched++
				} else if strings.HasPrefix(code, "00") {
					if b, err := hex.DecodeString(code[2:4]); err == nil && len(b) == 1 && b[0] >= 0x20 {
						sb.WriteString(decodeWinAnsi(b))
					}
				}
			}
			if matched > 0 {
				return normalizePDFSymbolRunes(sb.String())
			}
		}
		if len(h)%2 == 0 {
			var sb strings.Builder
			matched := 0
			for i := 0; i < len(h); i += 2 {
				code := h[i : i+2]
				if val, ok := lookup(code); ok {
					sb.WriteString(val)
					matched++
				} else if b, err := hex.DecodeString(code); err == nil {
					sb.WriteString(decodeWinAnsi(b))
				}
			}
			if matched > 0 {
				return normalizePDFSymbolRunes(sb.String())
			}
		}
	}
	return decodeContentHexFallback(h)
}

func decodeContentHexFallback(h string) string {
	if len(h)%2 != 0 {
		h += "0"
	}
	b, err := hex.DecodeString(h)
	if err != nil || len(b) == 0 {
		return ""
	}
	if len(b) >= 2 && b[0] == 0xFE && b[1] == 0xFF {
		u16 := make([]uint16, 0, (len(b)-2)/2)
		for i := 2; i+1 < len(b); i += 2 {
			u16 = append(u16, uint16(b[i])<<8|uint16(b[i+1]))
		}
		return normalizePDFSymbolRunes(string(utf16.Decode(u16)))
	}
	if len(b) >= 2 && len(b)%2 == 0 && looksLikeUTF16BE(b) {
		u16 := make([]uint16, 0, len(b)/2)
		for i := 0; i+1 < len(b); i += 2 {
			u16 = append(u16, uint16(b[i])<<8|uint16(b[i+1]))
		}
		return normalizePDFSymbolRunes(string(utf16.Decode(u16)))
	}
	if utf8.Valid(b) {
		return normalizePDFSymbolRunes(string(b))
	}
	return normalizePDFSymbolRunes(decodeWinAnsi(b))
}

func looksLikeUTF16BE(b []byte) bool {
	pairs := len(b) / 2
	if pairs == 0 {
		return false
	}
	asciiHighZero := 0
	for i := 0; i+1 < len(b); i += 2 {
		if b[i] == 0x00 && b[i+1] >= 0x20 {
			asciiHighZero++
		}
	}
	return asciiHighZero*2 >= pairs
}

func readPDFTJArray(s string, start int, activeCMap, fallbackCMap map[string]string) ([]tjItem, int) {
	i := start + 1
	n := len(s)
	var items []tjItem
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
			items = append(items, tjItem{text: lit})
			i = next
			continue
		}
		if s[i] == '<' {
			end := strings.IndexByte(s[i+1:], '>')
			if end >= 0 {
				items = append(items, tjItem{text: decodePDFHexString(s[i+1:i+1+end], activeCMap, fallbackCMap)})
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
		if num, err := strconv.ParseFloat(s[numStart:i], 64); err == nil {
			items = append(items, tjItem{kern: num, isKern: true})
		}
	}
	return items, i
}

// PromoteHeadings cleans mojibake, joins broken PDF soft-wraps, strips running page footers,
// converts tab-aligned blocks into Markdown tables, normalizes bullet points,
// and promotes standalone section titles into clean Markdown headings.
func PromoteHeadings(text string) string {
	text = strings.ToValidUTF8(text, "")
	text = normalizePDFSymbolRunes(cleanPDFMojibake(text))
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	text = hyphenWrapRe.ReplaceAllString(text, "$1$2")
	text = splitVerticalPageRe.ReplaceAllString(text, "")

	rawLines := strings.Split(text, "\n")

	lines := make([]string, 0, len(rawLines))
	for _, raw := range rawLines {
		line := strings.TrimSpace(raw)
		if line == "" {
			lines = append(lines, "")
			continue
		}
		line = trailingPageRe.ReplaceAllString(line, "")
		line = tabSpaceRe.ReplaceAllString(line, "\t")
		line = multiSpaceOnlyRe.ReplaceAllString(strings.TrimSpace(line), " ")
		if line == "" || pageFooterRe.MatchString(line) {
			continue
		}
		if !strings.Contains(line, "\t") && !strings.HasPrefix(line, "|") && bulletPrefixRe.MatchString(line) {
			line = "- " + strings.TrimSpace(bulletPrefixRe.ReplaceAllString(line, ""))
		}
		lines = append(lines, line)
	}

	lines = formatTabTables(lines)

	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if line == "" {
			out = append(out, "")
			continue
		}
		isHeading := strings.HasPrefix(line, "#")
		rc := utf8.RuneCountInString(line)
		if !isHeading && !strings.HasPrefix(line, "|") && rc <= 90 &&
			!strings.HasSuffix(line, ".") && !strings.HasSuffix(line, ",") && !strings.HasSuffix(line, ";") {
			if stepHeadingRe.MatchString(line) {
				line = "### " + line
				isHeading = true
			} else if structHeadingRe.MatchString(line) || knownSectionTitleRe.MatchString(line) || numberedTitleRe.MatchString(line) {
				line = "## " + line
				isHeading = true
			} else if isMostlyUppercase(line) && rc >= 5 {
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
				r, _ := utf8.DecodeRuneInString(line)
				if r == ',' || r == '.' || r == ';' || r == ')' || r == ':' {
					out[len(out)-1] = prev + line
				} else {
					out[len(out)-1] = prev + " " + line
				}
				continue
			}
		}
		out = append(out, line)
	}

	joined := strings.Join(out, "\n")
	return strings.TrimSpace(multiNewlineRe.ReplaceAllString(joined, "\n\n"))
}

func formatTabTables(lines []string) []string {
	out := make([]string, 0, len(lines))
	n := len(lines)
	for i := 0; i < n; i++ {
		if !strings.Contains(lines[i], "\t") {
			out = append(out, lines[i])
			continue
		}
		rows := [][]string{splitTabCells(lines[i])}
		lastConsumed := i
		j := i + 1
		for j < n {
			if lines[j] == "" {
				if j+1 < n && strings.Contains(lines[j+1], "\t") {
					j++
				} else {
					break
				}
			}
			if !strings.Contains(lines[j], "\t") {
				break
			}
			rows = append(rows, splitTabCells(lines[j]))
			lastConsumed = j
			j++
		}

		maxCols := 0
		for _, r := range rows {
			if len(r) > maxCols {
				maxCols = len(r)
			}
		}
		if len(rows) >= 2 && maxCols >= 2 && maxCols <= 12 {
			if len(out) > 0 && out[len(out)-1] != "" {
				out = append(out, "")
			}
			for rIdx, r := range rows {
				padded := make([]string, maxCols)
				for cIdx := 0; cIdx < maxCols; cIdx++ {
					if cIdx < len(r) {
						padded[cIdx] = strings.ReplaceAll(r[cIdx], "|", "\\|")
					}
				}
				out = append(out, "| "+strings.Join(padded, " | ")+" |")
				if rIdx == 0 {
					seps := make([]string, maxCols)
					for cIdx := 0; cIdx < maxCols; cIdx++ {
						seps[cIdx] = "---"
					}
					out = append(out, "| "+strings.Join(seps, " | ")+" |")
				}
			}
			out = append(out, "")
			i = lastConsumed
			continue
		}

		var nonEmpty []string
		for _, c := range rows[0] {
			if c != "" {
				nonEmpty = append(nonEmpty, c)
			}
		}
		out = append(out, strings.Join(nonEmpty, " "))
	}
	return out
}

func splitTabCells(line string) []string {
	raw := strings.Split(line, "\t")
	cells := make([]string, len(raw))
	for i, c := range raw {
		cells[i] = strings.TrimSpace(c)
	}
	return cells
}

func shouldMergeWrappedLine(prev, next string) bool {
	if strings.HasSuffix(prev, ".") || strings.HasSuffix(prev, "!") || strings.HasSuffix(prev, "?") || strings.HasSuffix(prev, ":") {
		return false
	}
	r, _ := utf8.DecodeRuneInString(next)
	if r == utf8.RuneError {
		return false
	}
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

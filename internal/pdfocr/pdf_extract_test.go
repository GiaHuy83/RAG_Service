package pdfocr_test

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"strings"
	"testing"

	"rag-service/internal/pdfocr"
)

func buildMinimalPDF(streams [][]byte, hasFlate bool) []byte {
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	buf.WriteString("1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n")
	buf.WriteString("2 0 obj\n<< /Type /Pages /Kids [3 0 R] /Count 1 >>\nendobj\n")
	buf.WriteString("3 0 obj\n<< /Type /Page /Parent 2 0 R >>\nendobj\n")

	objID := 4
	for _, st := range streams {
		payload := st
		filter := ""
		if hasFlate {
			var zbuf bytes.Buffer
			zw := zlib.NewWriter(&zbuf)
			_, _ = zw.Write(st)
			_ = zw.Close()
			payload = zbuf.Bytes()
			filter = " /Filter /FlateDecode"
		}
		buf.WriteString(fmt.Sprintf("%d 0 obj\n<< /Length %d%s >>\nstream\n", objID, len(payload), filter))
		buf.Write(payload)
		buf.WriteString("\nendstream\nendobj\n")
		objID++
	}
	buf.WriteString("%%EOF\n")
	return buf.Bytes()
}

func TestExtractPDFText_FlateDecodeAndHeadingPromotion(t *testing.T) {
	contentStream := []byte(`BT
/F1 14 Tf
72 720 Td
(CHUONG 1: QUY DINH DOI TRA) Tj
0 -24 Td
[(Khach hang duoc hoan tien trong )-220(30 ngay ke tu ngay mua hang neu san pham con nguyen tem mac va hoa don.)] TJ
0 -18 Td
(Thoi gian xu ly hoan tien qua PayOS toi da la 24 gio lam viec va ho tro 24/7 cho moi don hang.) Tj
ET`)

	pdfBytes := buildMinimalPDF([][]byte{contentStream}, true)
	if mime := pdfocr.DetectMIME("policy.bin", "", pdfBytes); mime != "application/pdf" {
		t.Fatalf("expected application/pdf magic detection, got %s", mime)
	}

	res, err := pdfocr.ExtractPDFText(pdfBytes)
	if err != nil {
		t.Fatalf("ExtractPDFText failed: %v", err)
	}
	if res.Pages != 1 {
		t.Fatalf("expected 1 page, got %d", res.Pages)
	}
	if res.NeedsOCR {
		t.Fatalf("expected NeedsOCR=false for text-rich PDF, got true (chars=%d ratio=%.2f)", res.CharsPerPage, res.ReadableRatio)
	}
	if !strings.Contains(res.Text, "## CHUONG 1: QUY DINH DOI TRA") {
		t.Fatalf("expected promoted heading, got:\n%s", res.Text)
	}
	if !strings.Contains(res.Text, "30 ngay") || !strings.Contains(res.Text, "PayOS") {
		t.Fatalf("expected extracted body text, got:\n%s", res.Text)
	}
}

func TestExtractPDFText_ToUnicodeCMapAndScannedFallback(t *testing.T) {
	cmapStream := []byte(`/CIDInit /ProcSet findresource begin
begincmap
2 beginbfchar
<0001> <0110>
<0002> <1ED5>
endbfchar
endcmap`)
	textStream := []byte(`BT <00010002> Tj (i tra) Tj ET`)

	pdfBytes := buildMinimalPDF([][]byte{cmapStream, textStream}, true)
	res, err := pdfocr.ExtractPDFText(pdfBytes)
	if err != nil {
		t.Fatalf("ExtractPDFText failed: %v", err)
	}
	if !strings.Contains(res.Text, "Đổi tra") {
		t.Fatalf("expected ToUnicode CMap Vietnamese decode 'Đổi tra', got: %q", res.Text)
	}

	// Empty / scanned PDF must trigger NeedsOCR=true
	scannedPDF := buildMinimalPDF(nil, false)
	scanRes, err := pdfocr.ExtractPDFText(scannedPDF)
	if err != nil {
		t.Fatalf("ExtractPDFText scanned failed: %v", err)
	}
	if !scanRes.NeedsOCR {
		t.Fatalf("expected NeedsOCR=true for scanned PDF")
	}
}

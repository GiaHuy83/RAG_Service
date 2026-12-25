package pdfocr

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestPromoteHeadings_CleansMojibakeAndReflowsLines(t *testing.T) {
	raw := "ï¿½ 2019 Cisco\nPage 1 of 15\nPacket Tracer â€“\nCreate a Simple Network\n• Install the wireless\nmodule in the slot.\n"
	got := PromoteHeadings(raw)
	if strings.Contains(got, "ï¿½") || strings.Contains(got, "â€“") {
		t.Fatalf("expected mojibake cleaned, got %q", got)
	}
	if strings.Contains(got, "Page 1 of 15") {
		t.Fatalf("expected page footer stripped, got %q", got)
	}
	if !strings.Contains(got, "Packet Tracer – Create a Simple Network") {
		t.Fatalf("expected wrapped title merged cleanly, got %q", got)
	}
	if !strings.Contains(got, "- Install the wireless module in the slot.") {
		t.Fatalf("expected bullet normalized & reflowed, got %q", got)
	}
}

func TestExtractContentStreamText_MergesSameLineBTBlocksAndWinAnsi(t *testing.T) {
	stream := []byte(
		"BT /F1 11 Tf 1 0 0 1 72 700 Tm (U) Tj ET\n" +
			"BT /F1 11 Tf 1 0 0 1 78 700 Tm (sing Packet Tracer) Tj ET\n" +
			"BT /F1 11 Tf 1 0 0 1 72 680 Tm (\xa9 2019 Cisco documen) Tj ET\n" +
			"BT /F1 11 Tf 1 0 0 1 170 680 Tm (t is Public.) Tj ET\n" +
			"BT /F1 11 Tf 1 0 0 1 72 640 Tm (Page 2 of 15) Tj ET\n",
	)
	raw := extractContentStreamText(stream, nil)
	got := PromoteHeadings(raw)
	if !strings.Contains(got, "Using Packet Tracer") {
		t.Fatalf("expected 'Using Packet Tracer' joined without newline/space break, got %q", got)
	}
	if !strings.Contains(got, "© 2019 Cisco document is Public.") {
		t.Fatalf("expected WinAnsi copyright & joined 'document', got %q", got)
	}
	if strings.Contains(got, "Page 2 of 15") {
		t.Fatalf("expected 'Page 2 of 15' stripped, got %q", got)
	}
}

func compressStreamObj(objID int, raw string) string {
	var zbuf bytes.Buffer
	zw := zlib.NewWriter(&zbuf)
	_, _ = zw.Write([]byte(raw))
	_ = zw.Close()
	payload := zbuf.Bytes()
	var out bytes.Buffer
	out.WriteString(fmt.Sprintf("%d 0 obj\n<< /Length %d /Filter /FlateDecode >>\nstream\n", objID, len(payload)))
	out.Write(payload)
	out.WriteString("\nendstream\nendobj\n")
	return out.String()
}

func TestExtractPDFText_WordBTTdLayout_BlankTableCells_And_MultiPageFonts(t *testing.T) {
	// Page 1: /F1 = Symbol PUA (<0001>=©, <0002>=–, <0003>=•, <0004>=" smart quote U+F093),
	//         /F2 = Calibri (<0001>=U, <0002>=fi), /F3 = WinAnsi Arial (<A9>, <96>).
	//         Addressing Table Row 2 ("PC") intentionally skips Subnet Mask at X=355 so X=465
	//         ("192.168.0.1") must stay under Default Gateway instead of shifting left!
	// Page 2: Reuses /F1 for a DIFFERENT subset font (<0001>=Z) to verify per-page /Font isolation.
	cmapPage1F1 := `/CIDInit /ProcSet findresource begin
begincmap
1 beginbfrange
<0001> <0004> [<F0E3> <F02D> <F0B7> <F093>]
endbfrange
endcmap`

	cmapPage1F2 := `/CIDInit /ProcSet findresource begin
begincmap
2 beginbfchar
<0001> <0055>
<0002> <FB01>
endbfchar
endcmap`

	cmapPage2F1 := `/CIDInit /ProcSet findresource begin
begincmap
1 beginbfchar
<0001> <005A>
endbfchar
endcmap`

	page1Content := strings.Join([]string{
		"BT /F1 9.5 Tf 54 752 Td <0001> Tj ET",
		"BT /F3 9.5 Tf 64 752 Td (2019 ) Tj ET",
		"BT /F3 9.5 Tf 88 752 Td (Cisco ) Tj ET",
		"BT /F2 9.5 Tf 116 752 Td (and/or its af) Tj <0002> Tj (liates) Tj ET",
		"BT /F3 9.5 Tf 205 752 Td (. All rights reserved. This document is Cisco Public.) Tj ET",
		"BT /F3 9.5 Tf 480 752 Td (Page ) Tj ET",
		"BT /F3 9.5 Tf 505 752 Td (1 ) Tj ET",
		"BT /F3 9.5 Tf 514 752 Td (of ) Tj ET",
		"BT /F3 9.5 Tf 526 752 Td (15) Tj ET",

		"BT /F3 16 Tf 54 710 Td (Packet Tracer ) Tj ET",
		"BT /F3 16 Tf 158 710 Td <96> Tj ET",
		"BT /F3 16 Tf 172 710 Td (Create a Simple Network) Tj ET",
		"BT /F2 16 Tf 54 690 Td <0001> Tj ET",
		"BT /F3 16 Tf 64 690 Td (sing Packet Tracer) Tj ET",

		"BT /F3 13.5 Tf 54 650 Td (Topology) Tj ET",
		"BT /F3 13.5 Tf 54 620 Td (Addressing Table) Tj ET",

		"BT /F3 10 Tf 54 596 Td (Device) Tj ET",
		"BT /F3 10 Tf 150 596 Td (Interface) Tj ET",
		"BT /F3 10 Tf 250 596 Td (IP Address) Tj ET",
		"BT /F3 10 Tf 355 596 Td (Subnet Mask) Tj ET",
		"BT /F3 10 Tf 465 596 Td (Default Gateway) Tj ET",

		// Row 2 intentionally omits Subnet Mask (X=355) — 192.168.0.1 at X=465 must align under Default Gateway!
		"BT /F3 10 Tf 54 576 Td (PC) Tj ET",
		"BT /F3 10 Tf 150 576 Td (Ethernet0) Tj ET",
		"BT /F3 10 Tf 250 576 Td (DHCP) Tj ET",
		"BT /F3 10 Tf 465 576 Td (192.168.0.1) Tj ET",

		"BT /F3 10 Tf 54 556 Td (Wireless Router) Tj ET",
		"BT /F3 10 Tf 150 556 Td (LAN) Tj ET",
		"BT /F3 10 Tf 250 556 Td (192.168.0.1) Tj ET",
		"BT /F3 10 Tf 355 556 Td (255.255.255.0) Tj ET",
		"BT /F3 10 Tf 465 556 Td (N/A) Tj ET",

		"BT /F3 13.5 Tf 54 520 Td (Part 1: Build a Simple Network) Tj ET",
		"BT /F3 11 Tf 54 498 Td (Step 1: Cable the network) Tj ET",
		"BT /F1 10.5 Tf 54 476 Td <0003> Tj ET",
		"BT /F3 10.5 Tf 66 476 Td (Connect ) Tj /F1 10.5 Tf <0004> Tj /F3 10.5 Tf (LAN\" port. ) Tj <A9> Tj ( Verified.) Tj ET",
	}, "\n")

	page2Content := "BT /F1 11 Tf 54 700 Td <0001> Tj ET\nBT /F3 11 Tf 62 700 Td (ero-touch provisioning enabled.) Tj ET"

	var pdf bytes.Buffer
	pdf.WriteString("%PDF-1.4\n")
	pdf.WriteString("1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n")
	pdf.WriteString("2 0 obj\n<< /Type /Pages /Kids [3 0 R 10 0 R] /Count 2 >>\nendobj\n")
	pdf.WriteString("3 0 obj\n<< /Type /Page /Parent 2 0 R /Resources << /Font << /F1 5 0 R /F2 7 0 R /F3 9 0 R >> >> /Contents 4 0 R >>\nendobj\n")
	pdf.WriteString(compressStreamObj(4, page1Content))
	pdf.WriteString("5 0 obj\n<< /Type /Font /Subtype /Type0 /BaseFont /Symbol /ToUnicode 6 0 R >>\nendobj\n")
	pdf.WriteString(compressStreamObj(6, cmapPage1F1))
	pdf.WriteString("7 0 obj\n<< /Type /Font /Subtype /Type0 /BaseFont /Calibri /ToUnicode 8 0 R >>\nendobj\n")
	pdf.WriteString(compressStreamObj(8, cmapPage1F2))
	pdf.WriteString("9 0 obj\n<< /Type /Font /Subtype /TrueType /BaseFont /Arial /Encoding /WinAnsiEncoding >>\nendobj\n")
	pdf.WriteString("10 0 obj\n<< /Type /Page /Parent 2 0 R /Resources << /Font << /F1 12 0 R /F3 9 0 R >> >> /Contents 11 0 R >>\nendobj\n")
	pdf.WriteString(compressStreamObj(11, page2Content))
	pdf.WriteString("12 0 obj\n<< /Type /Font /Subtype /Type0 /BaseFont /Courier /ToUnicode 13 0 R >>\nendobj\n")
	pdf.WriteString(compressStreamObj(13, cmapPage2F1))
	pdf.WriteString("%%EOF\n")

	res, err := ExtractPDFText(pdf.Bytes())
	if err != nil {
		t.Fatalf("ExtractPDFText failed: %v", err)
	}
	if res.Pages != 2 {
		t.Fatalf("expected 2 pages, got %d", res.Pages)
	}
	if !utf8.ValidString(res.Text) || strings.ContainsRune(res.Text, '\uFFFD') {
		t.Fatalf("expected valid UTF-8 with zero replacement chars, got:\n%s", res.Text)
	}
	if !strings.Contains(res.Text, "© 2019 Cisco and/or its affiliates. All rights reserved. This document is Cisco Public.") {
		t.Fatalf("expected clean copyright line with fi ligature, got:\n%s", res.Text)
	}
	if strings.Contains(res.Text, "Page 1 of 15") {
		t.Fatalf("expected split Page 1 of 15 stripped, got:\n%s", res.Text)
	}
	if !strings.Contains(res.Text, "# Packet Tracer – Create a Simple Network Using Packet Tracer") {
		t.Fatalf("expected merged H1 title with en-dash and 'Using Packet Tracer', got:\n%s", res.Text)
	}
	if !strings.Contains(res.Text, "| Device | Interface | IP Address | Subnet Mask | Default Gateway |") ||
		!strings.Contains(res.Text, "| PC | Ethernet0 | DHCP | | 192.168.0.1 |") {
		t.Fatalf("expected blank Subnet Mask column preserved under X-aligned table, got:\n%s", res.Text)
	}
	if !strings.Contains(res.Text, "### Step 1: Cable the network") {
		t.Fatalf("expected '### Step 1: Cable the network' subheading, got:\n%s", res.Text)
	}
	if !strings.Contains(res.Text, "- Connect \"LAN\" port. © Verified.") {
		t.Fatalf("expected PUA bullet, PUA 0xF093 smart quote, and <A9> © decoded, got:\n%s", res.Text)
	}
	if !strings.Contains(res.Text, "Zero-touch provisioning enabled.") {
		t.Fatalf("expected Page 2 /F1 <0001> to decode 'Z' via per-page font isolation, got:\n%s", res.Text)
	}
}

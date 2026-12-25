package pdfocr

import (
	"strings"
	"testing"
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
	// Simulates Microsoft Word PDF output: separate BT..ET blocks on the same Y=700 line
	// for mid-word fragments ("U" + "sing", "documen" + "t") and WinAnsi 0xA9 copyright byte.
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

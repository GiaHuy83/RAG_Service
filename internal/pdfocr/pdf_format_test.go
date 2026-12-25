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

package chunker_test

import (
	"strings"
	"testing"

	"rag-service/internal/chunker"
)

func TestSplit_AdaptiveShortFileBypass(t *testing.T) {
	shortDoc := "# Thông báo bảo trì\nHệ thống sẽ bảo trì từ 02:00 đến 03:00 sáng."
	segs := chunker.Split(shortDoc, chunker.Options{ChunkSize: 800, ChunkOverlap: 150})
	if len(segs) != 1 {
		t.Fatalf("expected 1 intact chunk for short doc, got %d", len(segs))
	}
	if segs[0].LineStart != 1 || segs[0].LineEnd < 1 {
		t.Fatalf("expected valid line numbers, got L%d-%d", segs[0].LineStart, segs[0].LineEnd)
	}
}

func TestSplit_GFMTableHeaderPreservation(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("# Bảng Giá\n\n| Khu Vực | Phí Ship |\n|---|---|\n")
	for i := 1; i <= 25; i++ {
		sb.WriteString("| Quận " + strings.Repeat("A", 12) + " | 25.000đ |\n")
	}
	segs := chunker.Split(sb.String(), chunker.Options{ChunkSize: 240, ChunkOverlap: 40})
	if len(segs) < 2 {
		t.Fatalf("expected large table to split into >=2 chunks, got %d", len(segs))
	}
	for i, seg := range segs {
		if !strings.Contains(seg.Content, "| Khu Vực | Phí Ship |") {
			t.Fatalf("chunk %d missing preserved GFM table header:\n%s", i, seg.Content)
		}
	}
}

func TestSplit_SourceCodePythonAndGo(t *testing.T) {
	pyCode := `# Top-level python comment should NOT be a markdown heading
def calculate_shipping(weight_kg: float) -> int:
    # Inner comment
    if weight_kg <= 1.0:
        return 15000
    return 30000

class OrderProcessor:
    def run(self):
        return True
`
	segs := chunker.Split(pyCode, chunker.Options{
		ChunkSize: 400,
		Filename:  "services/shipping.py",
	})
	if len(segs) < 3 {
		t.Fatalf("expected >=3 symbol chunks (module header + calculate_shipping + OrderProcessor), got %d", len(segs))
	}
	if segs[0].Symbol != "module" || segs[1].Symbol != "calculate_shipping" || !strings.Contains(segs[1].Content, "# Inner comment") {
		t.Fatalf("unexpected Python chunks: [0]=%+v [1]=%+v", segs[0], segs[1])
	}
	if segs[1].LineStart != 2 || segs[1].LineEnd < 6 {
		t.Fatalf("unexpected line numbers for calculate_shipping: L%d-%d", segs[1].LineStart, segs[1].LineEnd)
	}
	if !strings.Contains(segs[1].SearchTokens, "calculate") || !strings.Contains(segs[1].SearchTokens, "shipping") {
		t.Fatalf("expected split identifier tokens, got %q", segs[1].SearchTokens)
	}

	toks := chunker.SplitCodeIdentifiers("ExportOrchestrator.rebuildLocalArchive")
	if !strings.Contains(toks, "export") || !strings.Contains(toks, "rebuild") || !strings.Contains(toks, "archive") {
		t.Fatalf("unexpected SplitCodeIdentifiers output: %q", toks)
	}
}

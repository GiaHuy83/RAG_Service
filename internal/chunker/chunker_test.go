package chunker_test

import (
	"strings"
	"testing"

	"rag-service/internal/chunker"
)

func TestChunker_HeadingAwareAndOverlap(t *testing.T) {
	doc := `# Chính sách đổi trả
Khách hàng có thể đổi trả sản phẩm trong vòng 30 ngày kể từ ngày nhận hàng nếu sản phẩm còn nguyên tem mác và chưa qua sử dụng.
Phí vận chuyển đổi trả sẽ được miễn phí hoàn toàn cho đơn hàng trên 500.000 VND.

# Chính sách bảo hành
Tất cả sản phẩm điện tử được bảo hành chính hãng 12 tháng tại các trung tâm ủy quyền toàn quốc.`

	segs := chunker.Split(doc, chunker.Options{ChunkSize: 130, ChunkOverlap: 30})
	if len(segs) < 3 {
		t.Fatalf("expected at least 3 chunks, got %d", len(segs))
	}

	// Verify headings are preserved on chunks
	if segs[0].Heading != "Chính sách đổi trả" {
		t.Fatalf("chunk 0 heading = %q, want %q", segs[0].Heading, "Chính sách đổi trả")
	}
	last := segs[len(segs)-1]
	if last.Heading != "Chính sách bảo hành" {
		t.Fatalf("last chunk heading = %q, want %q", last.Heading, "Chính sách bảo hành")
	}

	// Verify overlap between chunk 0 and chunk 1 within same section
	if segs[1].Heading == segs[0].Heading {
		words0 := strings.Fields(segs[0].Content)
		lastWord := words0[len(words0)-1]
		if !strings.Contains(segs[1].Content, lastWord) {
			t.Fatalf("expected overlap word %q from chunk 0 in chunk 1 (%q)", lastWord, segs[1].Content)
		}
	}
}

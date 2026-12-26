package service_test

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"rag-service/internal/adapter/ai"
	"rag-service/internal/adapter/ai/gemini"
	"rag-service/internal/adapter/storage/memory"
	"rag-service/internal/adapter/websearch"
	"rag-service/internal/domain"
	"rag-service/internal/service"
)

func TestRAGService_IngestHybridSearchAndGroundedQuery(t *testing.T) {
	// Simulate real Gemini REST API (embedContent + generateContent)
	geminiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, ":embedContent") {
			var body struct {
				Content struct {
					Parts []struct{ Text string `json:"text"` } `json:"parts"`
				} `json:"content"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			text := ""
			if len(body.Content.Parts) > 0 {
				text = strings.ToLower(body.Content.Parts[0].Text)
			}
			vec := make([]float32, domain.EmbeddingDimension)
			if strings.Contains(text, "đổi trả") || strings.Contains(text, "30 ngày") {
				vec[0] = 0.98
				vec[1] = 0.1
			} else {
				vec[0] = 0.1
				vec[1] = 0.98
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"embedding": map[string]any{"values": vec}})
			return
		}
		if strings.Contains(r.URL.Path, ":generateContent") {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"candidates": []map[string]any{
					{
						"content": map[string]any{
							"parts": []map[string]string{{"text": "Bạn có thể đổi trả trong vòng 30 ngày [1]."}},
						},
					},
				},
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer geminiSrv.Close()

	repo := memory.New()
	reg := ai.NewRegistry()
	reg.Register(gemini.New(gemini.Config{
		BaseURL:    geminiSrv.URL,
		APIKey:     "test-gemini-key",
		ChatModel:  "gemini-2.5-flash",
		EmbedModel: "text-embedding-004",
	}, geminiSrv.Client()), true, true)

	svc := service.NewRAGService(repo, reg, 200, 40, 3, nil)
	ctx := context.Background()

	// 1. Ingest Markdown document
	doc, err := svc.IngestDocument(ctx, domain.IngestDocumentRequest{
		Title:     "FAQ Cửa hàng",
		Namespace: "shop",
		Content:   "# Đổi trả\nKhách hàng được đổi trả trong 30 ngày nếu còn tem.\n\n# Vận chuyển\nGiao hàng toàn quốc trong 2-4 ngày.",
	})
	if err != nil {
		t.Fatalf("IngestDocument failed: %v", err)
	}
	if doc.ChunkCount != 2 || doc.EmbedProvider != "gemini" {
		t.Fatalf("unexpected doc metadata: chunks=%d embed=%s", doc.ChunkCount, doc.EmbedProvider)
	}

	// 2. Full RAG Query -> must retrieve "Đổi trả" chunk #1 and return grounded answer with citations
	resp, err := svc.Query(ctx, domain.QueryRequest{
		Query:     "Chính sách đổi trả bao nhiêu ngày?",
		Namespace: "shop",
		Provider:  "gemini",
		TopK:      2,
	})
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if resp.RetrievalMode != "hybrid_rrf" {
		t.Fatalf("expected hybrid_rrf mode, got %s", resp.RetrievalMode)
	}
	if len(resp.Citations) == 0 || resp.Citations[0].Heading != "Đổi trả" {
		t.Fatalf("expected top citation to be 'Đổi trả', got %+v", resp.Citations)
	}
	if !strings.Contains(resp.Answer, "30 ngày") {
		t.Fatalf("unexpected answer: %s", resp.Answer)
	}
}

func TestRAGService_TreeIndexHierarchyCrossRefAndScale(t *testing.T) {
	// Mock Claude-like chat-only server (NO embedding endpoint!) to verify vectorless Tree-Index RAG
	var targetDocID string
	chatSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, ":generateContent") {
			var body struct {
				SystemInstruction struct {
					Parts []struct{ Text string `json:"text"` } `json:"parts"`
				} `json:"systemInstruction"`
				Contents []struct {
					Parts []struct{ Text string `json:"text"` } `json:"parts"`
				} `json:"contents"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			sys := ""
			if len(body.SystemInstruction.Parts) > 0 {
				sys = body.SystemInstruction.Parts[0].Text
			}
			userText := ""
			if len(body.Contents) > 0 && len(body.Contents[0].Parts) > 0 {
				userText = body.Contents[0].Parts[0].Text
			}

			// Step 1: Tree navigator hop
			if strings.Contains(sys, "hierarchical knowledge tree navigator") {
				var reply string
				if strings.Contains(userText, "— / (") {
					reply = `{"drill_path":"commerce","selected_docs":[]}`
				} else if strings.Contains(userText, "— /commerce (") {
					reply = `{"drill_path":"commerce/payments","selected_docs":[]}`
				} else {
					reply = fmt.Sprintf(`{"drill_path":"","selected_docs":[{"id":"%s","headings":["Quy trình hoàn tiền"]}]}`, targetDocID)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"candidates": []map[string]any{{"content": map[string]any{"parts": []map[string]string{{"text": reply}}}}},
				})
				return
			}

			// Step 2: Final grounded answer
			_ = json.NewEncoder(w).Encode(map[string]any{
				"candidates": []map[string]any{
					{"content": map[string]any{"parts": []map[string]string{{"text": "Hoàn tiền PayOS được xử lý trong 24 giờ [1]."}}}},
				},
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer chatSrv.Close()

	repo := memory.New()
	reg := ai.NewRegistry()
	// Register chat-only provider (EmbedModel empty -> no vector embeddings)
	reg.Register(gemini.New(gemini.Config{
		BaseURL:   chatSrv.URL,
		APIKey:    "test-chat-key",
		ChatModel: "gemini-2.5-flash",
	}, chatSrv.Client()), true, false)

	svc := service.NewRAGService(repo, reg, 120, 30, 3, nil)
	ctx := context.Background()

	// Ingest 45+ documents across multi-level branches to trigger multi-hop B-Tree walk (>35 docs)
	for i := 1; i <= 44; i++ {
		cat := "commerce/shipping"
		if i%2 == 0 {
			cat = "general/guides"
		}
		_, err := svc.IngestDocument(ctx, domain.IngestDocumentRequest{
			Title:         fmt.Sprintf("Tài liệu vận hành #%d", i),
			Namespace:     "shop",
			CategoryPath:  cat,
			EmbedProvider: "none",
			Summary:       fmt.Sprintf("Hướng dẫn quy trình nội bộ số %d.", i),
			Content:       fmt.Sprintf("# Tổng quan\nNội dung tài liệu số %d.", i),
		})
		if err != nil {
			t.Fatalf("ingest filler %d failed: %v", i, err)
		}
	}

	// Target document lives in policies/refunds with cross_path symlink in commerce/payments
	targetDoc, err := svc.IngestDocument(ctx, domain.IngestDocumentRequest{
		Title:         "Chính sách hoàn tiền PayOS",
		Namespace:     "shop",
		CategoryPath:  "policies/refunds",
		CrossPaths:    []string{"commerce/payments"},
		EmbedProvider: "none",
		Summary:       "Quy trình hoàn tiền tự động qua cổng PayOS trong 24h.",
		Content:       "# Điều kiện hoàn tiền\nĐơn hàng lỗi kỹ thuật được hoàn 100%.\n\n# Quy trình hoàn tiền\nHoàn tiền PayOS được xử lý trong 24 giờ sau khi xác nhận giao dịch.\n\n# Liên hệ\nGửi ticket về bộ phận CSKH.",
	})
	if err != nil {
		t.Fatalf("ingest target failed: %v", err)
	}
	targetDocID = targetDoc.ID

	// 1. Verify Root Entry-Point TOC
	rootTOC, err := svc.GetKnowledgeTOC(ctx, "shop", "", 50)
	if err != nil {
		t.Fatalf("GetKnowledgeTOC root failed: %v", err)
	}
	if rootTOC.TotalDocsInSubtree != 45 || len(rootTOC.Branches) < 3 || rootTOC.TOCMarkdown == "" {
		t.Fatalf("unexpected root TOC: total=%d branches=%d", rootTOC.TotalDocsInSubtree, len(rootTOC.Branches))
	}

	// 2. Verify cross-reference visibility inside commerce/payments
	payTOC, err := svc.GetKnowledgeTOC(ctx, "shop", "commerce/payments", 50)
	if err != nil {
		t.Fatalf("GetKnowledgeTOC commerce/payments failed: %v", err)
	}
	if len(payTOC.Documents) != 1 || payTOC.Documents[0].ID != targetDocID || !payTOC.Documents[0].IsCrossRef {
		t.Fatalf("expected cross-referenced target doc at commerce/payments, got %+v", payTOC.Documents)
	}

	// 3. Verify ReadDocumentSections de-overlaps and filters headings cleanly
	secResp, err := svc.ReadDocumentSections(ctx, targetDocID, "Quy trình hoàn tiền")
	if err != nil {
		t.Fatalf("ReadDocumentSections failed: %v", err)
	}
	if len(secResp.Sections) != 1 || !strings.Contains(secResp.Sections[0].Content, "24 giờ") {
		t.Fatalf("unexpected filtered sections: %+v", secResp.Sections)
	}

	// 4. Verify vectorless Tree-Index RAG Query with trace & token budget
	qResp, err := svc.Query(ctx, domain.QueryRequest{
		Query:             "Hoàn tiền PayOS mất bao lâu?",
		Namespace:         "shop",
		RetrievalStrategy: "tree_index",
		TopK:              2,
	})
	if err != nil {
		t.Fatalf("Tree-Index Query failed: %v", err)
	}
	if qResp.RetrievalMode != "tree_index" {
		t.Fatalf("expected tree_index mode, got %s", qResp.RetrievalMode)
	}
	if len(qResp.TreeTrace) < 2 || qResp.ContextTokensEst <= 0 {
		t.Fatalf("expected tree_trace and positive context_tokens_est, got trace=%v tokens=%d", qResp.TreeTrace, qResp.ContextTokensEst)
	}
	if !strings.Contains(qResp.Answer, "24 giờ") {
		t.Fatalf("unexpected answer: %s", qResp.Answer)
	}
}

func makeTestPDFBytes(streamText string) []byte {
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n")
	buf.WriteString("2 0 obj\n<< /Type /Pages /Kids [3 0 R] /Count 1 >>\nendobj\n")
	buf.WriteString("3 0 obj\n<< /Type /Page /Parent 2 0 R >>\nendobj\n")
	if streamText != "" {
		var zbuf bytes.Buffer
		zw := zlib.NewWriter(&zbuf)
		_, _ = zw.Write([]byte(streamText))
		_ = zw.Close()
		payload := zbuf.Bytes()
		buf.WriteString(fmt.Sprintf("4 0 obj\n<< /Length %d /Filter /FlateDecode >>\nstream\n", len(payload)))
		buf.Write(payload)
		buf.WriteString("\nendstream\nendobj\n")
	}
	buf.WriteString("%%EOF\n")
	return buf.Bytes()
}

func TestRAGService_PDFNativeAndVisionOCRPipeline(t *testing.T) {
	visionCalls := 0
	lastMIME := ""
	geminiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, ":generateContent") {
			var body struct {
				Contents []struct {
					Parts []struct {
						Text       string `json:"text"`
						InlineData *struct {
							MIMEType string `json:"mime_type"`
							Data     string `json:"data"`
						} `json:"inline_data"`
					} `json:"parts"`
				} `json:"contents"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if len(body.Contents) > 0 && len(body.Contents[0].Parts) > 0 && body.Contents[0].Parts[0].InlineData != nil {
				visionCalls++
				lastMIME = body.Contents[0].Parts[0].InlineData.MIMEType
				md := "# Bảng Giá Giao Hàng\n\n| Khu vực | Phí |\n|---|---|\n| Nội thành | 25.000đ |\n\n# Thời gian\nGiao trong ngày."
				_ = json.NewEncoder(w).Encode(map[string]any{
					"candidates": []map[string]any{{"content": map[string]any{"parts": []map[string]string{{"text": md}}}}},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"candidates": []map[string]any{{"content": map[string]any{"parts": []map[string]string{{"text": `{"selected_docs":[]}`}}}}},
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer geminiSrv.Close()

	repo := memory.New()
	reg := ai.NewRegistry()
	reg.Register(gemini.New(gemini.Config{
		BaseURL:   geminiSrv.URL,
		APIKey:    "test-gemini-key",
		ChatModel: "gemini-2.5-flash",
	}, geminiSrv.Client()), true, false)

	svc := service.NewRAGService(repo, reg, 800, 150, 3, nil)
	ctx := context.Background()

	// 1. Native text PDF in ocr_mode=auto -> MUST NOT call Vision AI (0 token OCR!)
	nativePDF := makeTestPDFBytes(`BT (DIEU 1: QUY DINH CHUNG) Tj 0 -20 Td (Tai lieu nay co day du van ban goc de he thong Go boc chu truc tiep ma khong can goi Vision AI OCR, tiet kiem 100% chi phi token va thoi gian xu ly cho nguoi dung.) Tj ET`)
	nativeResp, err := svc.IngestFile(ctx, domain.IngestFileRequest{
		Filename:      "native-policy.pdf",
		Data:          nativePDF,
		Namespace:     "docs",
		CategoryPath:  "policies/general",
		EmbedProvider: "none",
		OCRMode:       "auto",
	})
	if err != nil {
		t.Fatalf("native PDF IngestFile failed: %v", err)
	}
	if nativeResp.ExtractionMethod != "pdf_native_text" || visionCalls != 0 {
		t.Fatalf("expected pdf_native_text with 0 vision calls, got method=%s calls=%d", nativeResp.ExtractionMethod, visionCalls)
	}

	// 2. Scanned PDF (no text stream) in ocr_mode=auto -> MUST escalate to Vision AI OCR
	scannedPDF := makeTestPDFBytes("")
	scanResp, err := svc.IngestFile(ctx, domain.IngestFileRequest{
		Filename:      "scanned-pricing.pdf",
		Data:          scannedPDF,
		Namespace:     "docs",
		CategoryPath:  "commerce/shipping",
		EmbedProvider: "none",
		OCRMode:       "auto",
	})
	if err != nil {
		t.Fatalf("scanned PDF IngestFile failed: %v", err)
	}
	if scanResp.ExtractionMethod != "vision_ai_ocr" || visionCalls != 1 || lastMIME != "application/pdf" {
		t.Fatalf("expected vision_ai_ocr on application/pdf, got method=%s calls=%d mime=%s", scanResp.ExtractionMethod, visionCalls, lastMIME)
	}

	// 3. PNG Image upload -> MUST call Vision AI OCR with image/png
	pngBytes := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00}
	imgResp, err := svc.IngestFile(ctx, domain.IngestFileRequest{
		Filename:      "receipt.png",
		Data:          pngBytes,
		Namespace:     "docs",
		CategoryPath:  "commerce/orders",
		EmbedProvider: "none",
	})
	if err != nil {
		t.Fatalf("PNG IngestFile failed: %v", err)
	}
	if imgResp.ExtractionMethod != "vision_ai_ocr" || visionCalls != 2 || lastMIME != "image/png" {
		t.Fatalf("expected vision_ai_ocr on image/png, got method=%s calls=%d mime=%s", imgResp.ExtractionMethod, visionCalls, lastMIME)
	}

	// 4. UpsertBySource Pre-OCR Dedupe: repeat auto skips OCR, while force_ocr bypasses native cache
	upsertNative, err := svc.IngestFile(ctx, domain.IngestFileRequest{
		Filename:       "native-policy.pdf",
		Data:           nativePDF,
		Namespace:      "docs",
		Source:         "policies/native-policy.pdf",
		UpsertBySource: true,
		EmbedProvider:  "none",
		OCRMode:        "auto",
	})
	if err != nil || upsertNative.ExtractionMethod != "pdf_native_text" || visionCalls != 2 {
		t.Fatalf("initial upsert native failed: method=%v calls=%d err=%v", upsertNative, visionCalls, err)
	}
	repeatAuto, err := svc.IngestFile(ctx, domain.IngestFileRequest{
		Filename:       "native-policy.pdf",
		Data:           nativePDF,
		Namespace:      "docs",
		Source:         "policies/native-policy.pdf",
		UpsertBySource: true,
		EmbedProvider:  "none",
		OCRMode:        "auto",
	})
	if err != nil || repeatAuto.Document.ID != upsertNative.Document.ID || visionCalls != 2 {
		t.Fatalf("repeat auto upsert should hit pre-OCR dedupe cache: calls=%d err=%v", visionCalls, err)
	}
	forcedUpgrade, err := svc.IngestFile(ctx, domain.IngestFileRequest{
		Filename:       "native-policy.pdf",
		Data:           nativePDF,
		Namespace:      "docs",
		Source:         "policies/native-policy.pdf",
		UpsertBySource: true,
		EmbedProvider:  "none",
		OCRMode:        "force_ocr",
	})
	if err != nil || forcedUpgrade.ExtractionMethod != "vision_ai_ocr" || visionCalls != 3 {
		t.Fatalf("expected force_ocr upsert to bypass native cache and run Vision OCR: method=%s calls=%d err=%v",
			forcedUpgrade.ExtractionMethod, visionCalls, err)
	}
}

func TestRAGService_System1ZeroLLMRouter_Dedupe_CodeSync_RBAC_And_WebToggle(t *testing.T) {
	chatCalls := 0
	embedCalls := 0
	geminiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, ":batchEmbedContents") {
			embedCalls++
			var body struct {
				Requests []any `json:"requests"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			embs := make([]map[string]any, len(body.Requests))
			for i := range body.Requests {
				v := make([]float32, domain.EmbeddingDimension)
				v[0] = 0.9
				embs[i] = map[string]any{"values": v}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"embeddings": embs})
			return
		}
		if strings.Contains(r.URL.Path, ":embedContent") {
			embedCalls++
			v := make([]float32, domain.EmbeddingDimension)
			v[0] = 0.9
			_ = json.NewEncoder(w).Encode(map[string]any{"embedding": map[string]any{"values": v}})
			return
		}
		if strings.Contains(r.URL.Path, ":generateContent") {
			chatCalls++
			_ = json.NewEncoder(w).Encode(map[string]any{
				"candidates": []map[string]any{
					{"content": map[string]any{"parts": []map[string]string{{"text": "Kết quả tổng hợp [KB-1] [WEB-1]."}}}},
				},
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer geminiSrv.Close()

	webSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"results":[{"title":"Live Web Spec","url":"https://docs.example.com","content":"Latest external info"}]}`))
	}))
	defer webSrv.Close()

	repo := memory.New()
	reg := ai.NewRegistry()
	reg.Register(gemini.New(gemini.Config{
		BaseURL:    geminiSrv.URL,
		APIKey:     "test-key",
		ChatModel:  "gemini-2.5-flash",
		EmbedModel: "text-embedding-004",
	}, geminiSrv.Client()), true, true)

	wsMgr := websearch.NewManager(webSrv.Client())
	wsMgr.SetProvider(websearch.NewTavilyWithURL("tvly-test", webSrv.URL, webSrv.Client()))
	svc := service.NewRAGService(repo, reg, 400, 50, 3, nil).WithWebSearch(wsMgr)

	ctx := context.Background()

	// 1. SyncCodeFiles: ingest 2 code files, then re-sync unchanged -> skipped_unchanged=2 & 0 extra embed calls
	sync1, err := svc.SyncCodeFiles(ctx, domain.SyncCodeFilesRequest{
		Namespace: "proj",
		Files: []domain.SyncCodeFileItem{
			{Path: "internal/auth/token.go", Content: "package auth\nfunc VerifyToken(tok string) bool { return tok != \"\" }\n"},
			{Path: "internal/pay/refund.go", Content: "package pay\nfunc ProcessRefund(id string) error { return nil }\n"},
		},
	})
	if err != nil || sync1.Ingested != 2 {
		t.Fatalf("SyncCodeFiles initial failed: %+v err=%v", sync1, err)
	}
	embedsAfterSync1 := embedCalls
	sync2, err := svc.SyncCodeFiles(ctx, domain.SyncCodeFilesRequest{
		Namespace: "proj",
		Files: []domain.SyncCodeFileItem{
			{Path: "internal/auth/token.go", Content: "package auth\nfunc VerifyToken(tok string) bool { return tok != \"\" }\n"},
			{Path: "internal/pay/refund.go", Content: "package pay\nfunc ProcessRefund(id string) error { return nil }\n"},
		},
	})
	if err != nil || sync2.SkippedUnchanged != 2 || embedCalls != embedsAfterSync1 {
		t.Fatalf("expected 2 skipped unchanged with 0 extra embed calls: %+v embeds=%d/%d", sync2, embedCalls, embedsAfterSync1)
	}

	// 2. System-1 Zero-LLM Tree Router: clear match on "VerifyToken" -> ONLY 1 Chat() call (final answer), 0 router LLM calls!
	chatCalls = 0
	qRes, err := svc.Query(ctx, domain.QueryRequest{
		Query:             "VerifyToken in internal/auth/token.go",
		Namespace:         "proj",
		RetrievalStrategy: "tree_index",
		WebSearchMode:     "off",
	})
	if err != nil {
		t.Fatalf("System-1 query failed: %v", err)
	}
	if chatCalls != 1 {
		t.Fatalf("expected exactly 1 LLM Chat call (0 router calls), got %d", chatCalls)
	}
	if qRes.WebSearchUsed {
		t.Fatalf("expected web_search_used=false when mode=off")
	}

	// 3. RBAC 6-Point Enforcement: admin-only doc must NOT be visible to customer/guest, and cache must NOT leak
	adminDoc, err := svc.IngestDocument(ctx, domain.IngestDocumentRequest{
		Title:         "Báo cáo Lương Nội Bộ",
		Namespace:     "proj",
		CategoryPath:  "finance/payroll",
		AllowedRoles:  []string{"admin", "finance"},
		EmbedProvider: "none",
		Content:       "# Bảng lương\nTổng quỹ lương quý 4 là 2 tỷ.",
	})
	if err != nil {
		t.Fatalf("admin ingest failed: %v", err)
	}

	// TOC for guest must hide finance/payroll
	guestTOC, err := svc.GetKnowledgeTOCScoped(ctx, "proj", "", 50, domain.AccessScope{CallerRoles: []string{"guest"}})
	if err != nil {
		t.Fatalf("guest TOC failed: %v", err)
	}
	for _, b := range guestTOC.Branches {
		if b.Path == "finance" {
			t.Fatalf("RBAC leak: guest TOC exposed 'finance' branch!")
		}
	}

	// Direct section read by guest -> ErrForbiddenScope
	if _, err := svc.ReadDocumentSectionsScoped(ctx, adminDoc.ID, "", domain.AccessScope{CallerRoles: []string{"guest"}}); err != domain.ErrForbiddenScope {
		t.Fatalf("expected ErrForbiddenScope for guest reading admin doc, got %v", err)
	}

	// Admin query hits & caches; guest query MUST NOT get admin's cached response!
	adminAns, err := svc.Query(ctx, domain.QueryRequest{
		Query:             "Tổng quỹ lương quý 4",
		Namespace:         "proj",
		RetrievalStrategy: "hybrid",
		CallerRoles:       []string{"admin"},
	})
	if err != nil || len(adminAns.Citations) == 0 {
		t.Fatalf("admin query failed: %+v err=%v", adminAns, err)
	}
	guestAns, err := svc.Query(ctx, domain.QueryRequest{
		Query:             "Tổng quỹ lương quý 4",
		Namespace:         "proj",
		RetrievalStrategy: "hybrid",
		CallerRoles:       []string{"guest"},
	})
	if err != nil {
		t.Fatalf("guest query failed: %v", err)
	}
	if guestAns.CacheHit {
		t.Fatalf("RBAC cache leak: guest received admin cached response!")
	}
	for _, c := range guestAns.Citations {
		if c.DocumentID == adminDoc.ID {
			t.Fatalf("RBAC leak: guest received citation from admin-only doc!")
		}
	}

	// 4. Signed Scope Token round-trip
	tokResp, err := service.IssueScopeToken(domain.ScopeTokenRequest{
		Namespace: "proj",
		Roles:     []string{"customer"},
	}, "super-secret")
	if err != nil {
		t.Fatalf("IssueScopeToken failed: %v", err)
	}
	verifiedScope, lockedNS, err := service.VerifyScopeToken(tokResp.Token, "super-secret")
	if err != nil || lockedNS != "proj" || len(verifiedScope.CallerRoles) != 1 || verifiedScope.CallerRoles[0] != "customer" {
		t.Fatalf("VerifyScopeToken failed: scope=%+v ns=%s err=%v", verifiedScope, lockedNS, err)
	}
}

func TestRAGService_WebSearchModes(t *testing.T) {
	geminiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []map[string]any{
				{"content": map[string]any{"parts": []map[string]string{{"text": "Trả lời [KB-1] + [WEB-1]."}}}},
			},
		})
	}))
	defer geminiSrv.Close()

	webCalls := 0
	webSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		webCalls++
		_, _ = w.Write([]byte(`{"results":[{"title":"External Doc","url":"https://example.com","content":"Web context"}]}`))
	}))
	defer webSrv.Close()

	repo := memory.New()
	reg := ai.NewRegistry()
	reg.Register(gemini.New(gemini.Config{BaseURL: geminiSrv.URL, APIKey: "k"}, geminiSrv.Client()), true, false)

	wsMgr := websearch.NewManager(webSrv.Client())
	wsMgr.SetProvider(websearch.NewTavilyWithURL("tvly-test", webSrv.URL, webSrv.Client()))
	svc := service.NewRAGService(repo, reg, 400, 50, 3, nil).WithWebSearch(wsMgr)
	ctx := context.Background()

	// Fallback on empty KB -> MUST call web search
	resFB, err := svc.Query(ctx, domain.QueryRequest{
		Query:         "Tin tức mới nhất hôm nay",
		Namespace:     "empty-ns",
		WebSearchMode: "fallback",
	})
	if err != nil || !resFB.WebSearchUsed || len(resFB.WebCitations) != 1 || webCalls != 1 {
		t.Fatalf("expected fallback web search on empty KB: used=%v cites=%d calls=%d err=%v", resFB.WebSearchUsed, len(resFB.WebCitations), webCalls, err)
	}

	// Always mode -> MUST call web search in parallel
	resAlways, err := svc.Query(ctx, domain.QueryRequest{
		Query:         "So sánh giá thị trường",
		Namespace:     "empty-ns",
		WebSearchMode: "always",
	})
	if err != nil || !resAlways.WebSearchUsed || webCalls != 2 {
		t.Fatalf("expected always web search: used=%v calls=%d err=%v", resAlways.WebSearchUsed, webCalls, err)
	}
}

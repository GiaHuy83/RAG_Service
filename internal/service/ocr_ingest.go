package service

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"rag-service/internal/domain"
	"rag-service/internal/pdfocr"
)

const maxIngestFileBytes = 15 << 20 // 15 MiB
const pdfParserVersion = "v2"

const defaultOCRPrompt = `You are a precision Document-to-Markdown OCR & Formatting engine.
Extract ALL content from this document into clean, publication-grade Markdown:
1. Preserve 100% of original text, Vietnamese diacritics, numbers, dates, prices, and codes verbatim. Do not summarize or omit sections.
2. Structure headings cleanly using #, ##, ### based on visual hierarchy (document title = #, major sections = ##, subsections = ###).
3. Merge broken mid-sentence line breaks and hyphenated words into smooth, complete paragraphs separated by a single blank line.
4. Omit repetitive running page headers, page numbers (e.g., "Page 1 of 15", "Trang 2/10"), and decorative watermarks.
5. Convert every table into a clean GitHub-Flavored Markdown table (| Col 1 | Col 2 |) with a separator row (| --- | --- |).
6. Use standard Markdown lists (- item or 1. item) and fenced code blocks for commands/code/IP configs.
7. Output ONLY the clean raw Markdown without wrapping the entire response in triple backticks.`

// ExtractFileMarkdown runs Tier-1 (plain text / pure-Go native PDF text extraction)
// and escalates to Tier-2 (Vision AI OCR-to-Markdown) for scanned PDFs, images, or force_ocr.
func (s *RAGService) ExtractFileMarkdown(
	ctx context.Context,
	filename, declaredMIME string,
	data []byte,
	ocrMode, ocrProvider string,
) (*domain.FileExtractionResult, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("%w: uploaded file is empty", domain.ErrInvalidInput)
	}
	if len(data) > maxIngestFileBytes {
		return nil, fmt.Errorf("%w: file exceeds 15MB limit", domain.ErrInvalidInput)
	}

	mimeType := pdfocr.DetectMIME(filename, declaredMIME, data)
	mode := strings.ToLower(strings.TrimSpace(ocrMode))
	if mode == "" {
		mode = "auto"
	}
	if mode != "auto" && mode != "force_ocr" && mode != "native_only" {
		return nil, fmt.Errorf("%w: invalid ocr_mode %q (expected auto | force_ocr | native_only)", domain.ErrInvalidInput, ocrMode)
	}

	// Plain text / Markdown / CSV / JSON
	if pdfocr.IsTextMIME(mimeType) {
		md := strings.TrimSpace(string(data))
		if md == "" {
			return nil, fmt.Errorf("%w: text file has no readable content", domain.ErrInvalidInput)
		}
		return &domain.FileExtractionResult{
			Filename:         filename,
			ContentType:      mimeType,
			ExtractionMethod: "plain_text",
			EstimatedPages:   1,
			CharCount:        utf8.RuneCountInString(md),
			Markdown:         md,
		}, nil
	}

	// Image files (PNG, JPEG, WEBP) require Vision AI OCR
	if pdfocr.IsImageMIME(mimeType) {
		if mode == "native_only" {
			return nil, fmt.Errorf("%w: image files require Vision OCR (use ocr_mode='auto' or 'force_ocr')", domain.ErrInvalidInput)
		}
		return s.runVisionOCR(ctx, filename, mimeType, data, 1, ocrProvider)
	}

	if mimeType != "application/pdf" {
		return nil, fmt.Errorf("%w: unsupported file type %q (supported: PDF, PNG, JPEG, WEBP, MD, TXT, CSV, JSON)", domain.ErrInvalidInput, mimeType)
	}

	// PDF Tier-1: Pure-Go Native Text Extraction
	var nativeRes *pdfocr.PDFExtractResult
	var nativeErr error
	if mode != "force_ocr" {
		nativeRes, nativeErr = pdfocr.ExtractPDFText(data)
	}

	if mode == "native_only" {
		if nativeErr != nil || nativeRes == nil || strings.TrimSpace(nativeRes.Text) == "" {
			return nil, fmt.Errorf("%w: PDF contains no selectable text (scanned PDF? Use ocr_mode='auto' or 'force_ocr')", domain.ErrInvalidInput)
		}
		return &domain.FileExtractionResult{
			Filename:         filename,
			ContentType:      mimeType,
			ExtractionMethod: "pdf_native_text",
			EstimatedPages:   nativeRes.Pages,
			CharCount:        utf8.RuneCountInString(nativeRes.Text),
			Markdown:         nativeRes.Text,
		}, nil
	}

	if mode == "auto" && nativeErr == nil && nativeRes != nil && !nativeRes.NeedsOCR && strings.TrimSpace(nativeRes.Text) != "" {
		return &domain.FileExtractionResult{
			Filename:         filename,
			ContentType:      mimeType,
			ExtractionMethod: "pdf_native_text",
			EstimatedPages:   nativeRes.Pages,
			CharCount:        utf8.RuneCountInString(nativeRes.Text),
			Markdown:         nativeRes.Text,
		}, nil
	}

	// PDF Tier-2: Escalate to Vision AI OCR
	estPages := 1
	if nativeRes != nil && nativeRes.Pages > 0 {
		estPages = nativeRes.Pages
	}
	ocrRes, err := s.runVisionOCR(ctx, filename, mimeType, data, estPages, ocrProvider)
	if err != nil {
		// In auto mode, if no Vision AI key is configured yet, gracefully salvage any partial native text
		if mode == "auto" && nativeRes != nil && strings.TrimSpace(nativeRes.Text) != "" {
			s.logger.Warn("vision OCR unavailable, falling back to partial native PDF text", "err", err)
			return &domain.FileExtractionResult{
				Filename:         filename,
				ContentType:      mimeType,
				ExtractionMethod: "pdf_native_text",
				EstimatedPages:   nativeRes.Pages,
				CharCount:        utf8.RuneCountInString(nativeRes.Text),
				Markdown:         nativeRes.Text,
			}, nil
		}
		return nil, err
	}
	return ocrRes, nil
}

func (s *RAGService) runVisionOCR(
	ctx context.Context,
	filename, mimeType string,
	data []byte,
	estPages int,
	ocrProvider string,
) (*domain.FileExtractionResult, error) {
	prov, err := s.registry.GetOCR(ocrProvider)
	if err != nil {
		return nil, err
	}
	res, err := prov.ExtractDocumentMarkdown(ctx, domain.OCRRequest{
		Filename: filename,
		MIMEType: mimeType,
		Data:     data,
		Prompt:   defaultOCRPrompt,
	})
	if err != nil {
		return nil, err
	}
	md := stripOuterMarkdownFence(res.Markdown)
	if strings.TrimSpace(md) == "" {
		return nil, fmt.Errorf("%w: vision OCR returned empty text", domain.ErrProviderFailure)
	}
	return &domain.FileExtractionResult{
		Filename:         filename,
		ContentType:      mimeType,
		ExtractionMethod: "vision_ai_ocr",
		OCRProvider:      prov.Name(),
		OCRModel:         res.Model,
		EstimatedPages:   estPages,
		CharCount:        utf8.RuneCountInString(md),
		Markdown:         md,
	}, nil
}

func decodeIngestFileData(req domain.IngestFileRequest) ([]byte, error) {
	if len(req.Data) > 0 || strings.TrimSpace(req.DataBase64) == "" {
		return req.Data, nil
	}
	b64 := strings.TrimSpace(req.DataBase64)
	if idx := strings.Index(b64, ";base64,"); idx >= 0 {
		b64 = b64[idx+len(";base64,"):]
	}
	decoded, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid data_base64 payload: %v", domain.ErrInvalidInput, err)
	}
	return decoded, nil
}

// IngestFilePreviewOnly decodes base64 (if provided) and extracts Markdown without persisting to DB.
func (s *RAGService) IngestFilePreviewOnly(ctx context.Context, req domain.IngestFileRequest) (*domain.FileExtractionResult, error) {
	data, err := decodeIngestFileData(req)
	if err != nil {
		return nil, err
	}
	return s.ExtractFileMarkdown(ctx, req.Filename, req.ContentType, data, req.OCRMode, req.OCRProvider)
}

// IngestFile extracts Markdown from PDF/Image/Text (using 2-tier OCR) and runs the full
// chunking, Tree-TOC classification, embedding, and persistence pipeline.
func (s *RAGService) IngestFile(ctx context.Context, req domain.IngestFileRequest) (*domain.IngestFileResponse, error) {
	data, err := decodeIngestFileData(req)
	if err != nil {
		return nil, err
	}

	ns := strings.TrimSpace(req.Namespace)
	if ns == "" {
		ns = "default"
	}
	source := strings.TrimSpace(req.Source)
	if source == "" {
		source = "file_upload"
	}

	rawSum := sha256.Sum256(data)
	rawHash := hex.EncodeToString(rawSum[:])

	// Pre-OCR Dedupe: skip expensive Tier-2 Vision AI OCR + Embedding if identical file bytes were already ingested
	// (unless caller explicitly requested force_ocr or native PDF parser was upgraded).
	if req.UpsertBySource && req.Source != "" {
		if existing, err := s.repo.GetDocumentBySource(ctx, ns, source); err == nil && existing != nil {
			wantForceOCR := strings.EqualFold(strings.TrimSpace(req.OCRMode), "force_ocr")
			prevMethod := ""
			prevVer := ""
			if existing.Metadata != nil {
				prevMethod = existing.Metadata["extraction_method"]
				prevVer = existing.Metadata["pdf_parser_version"]
			}
			staleNative := prevMethod == "pdf_native_text" && prevVer != pdfParserVersion
			upgradeToVision := wantForceOCR && prevMethod != "vision_ai_ocr"
			if existing.Metadata != nil && existing.Metadata["raw_file_hash"] == rawHash && !staleNative && !upgradeToVision {
				return &domain.IngestFileResponse{
					Document:         existing,
					ExtractionMethod: prevMethod,
					OCRProvider:      existing.Metadata["ocr_provider"],
					EstimatedPages:   1,
					ExtractedPreview: existing.Summary,
				}, nil
			}
		}
	}

	extRes, err := s.ExtractFileMarkdown(ctx, req.Filename, req.ContentType, data, req.OCRMode, req.OCRProvider)
	if err != nil {
		return nil, err
	}

	title := strings.TrimSpace(req.Title)
	if title == "" {
		base := strings.TrimSpace(filepath.Base(req.Filename))
		ext := filepath.Ext(base)
		title = strings.TrimSuffix(base, ext)
		if title == "" {
			title = "Uploaded Document"
		}
	}

	meta := make(map[string]string, len(req.Metadata)+8)
	for k, v := range req.Metadata {
		meta[k] = v
	}
	if req.Filename != "" {
		meta["original_filename"] = req.Filename
	}
	meta["raw_file_hash"] = rawHash
	meta["extraction_method"] = extRes.ExtractionMethod
	meta["pdf_parser_version"] = pdfParserVersion
	meta["estimated_pages"] = strconv.Itoa(extRes.EstimatedPages)
	if extRes.OCRProvider != "" {
		meta["ocr_provider"] = extRes.OCRProvider
	}

	// Optional: persist original binary file to Core Platform File Service (via API Gateway)
	shouldStore := req.StoreOriginal == nil || *req.StoreOriginal
	fc := s.getFileClient()
	if shouldStore && meta["file_id"] == "" && fc != nil && fc.Enabled() {
		ref, upErr := fc.Upload(ctx, req.Filename, extRes.ContentType, ns, data)
		if upErr != nil {
			s.logger.Warn("failed storing original file in file-service, continuing RAG ingest",
				"filename", req.Filename, "err", upErr)
		} else if ref != nil && ref.FileID != "" {
			meta["file_id"] = ref.FileID
			meta["file_storage"] = "file-service"
			if ref.Provider != "" {
				meta["file_provider"] = ref.Provider
			}
		}
	}

	doc, err := s.IngestDocument(ctx, domain.IngestDocumentRequest{
		Namespace:      ns,
		Title:          title,
		Source:         source,
		ContentType:    "text/markdown",
		Content:        extRes.Markdown,
		ChunkSize:      req.ChunkSize,
		ChunkOverlap:   req.ChunkOverlap,
		EmbedProvider:  req.EmbedProvider,
		CategoryPath:   req.CategoryPath,
		CrossPaths:     req.CrossPaths,
		Summary:        req.Summary,
		AutoClassify:   req.AutoClassify,
		UpsertBySource: req.UpsertBySource,
		AllowedRoles:   req.AllowedRoles,
		ChatProvider:   req.ChatProvider,
		Metadata:       meta,
	})
	if err != nil {
		return nil, err
	}

	previewRunes := []rune(extRes.Markdown)
	preview := extRes.Markdown
	if len(previewRunes) > 600 {
		preview = string(previewRunes[:600]) + "..."
	}

	return &domain.IngestFileResponse{
		Document:         doc,
		ExtractionMethod: extRes.ExtractionMethod,
		OCRProvider:      extRes.OCRProvider,
		OCRModel:         extRes.OCRModel,
		EstimatedPages:   extRes.EstimatedPages,
		ExtractedPreview: preview,
	}, nil
}

// IngestFromFileService downloads an already-uploaded file from Core Platform File Service
// (strictly via API_GATEWAY_BASE_URL), extracts Markdown/OCR, chunks, and links metadata.file_id.
func (s *RAGService) IngestFromFileService(ctx context.Context, req domain.IngestFromFileRequest) (*domain.IngestFileResponse, error) {
	fc := s.getFileClient()
	if fc == nil || !fc.Enabled() {
		return nil, fmt.Errorf("%w: file-service integration is not configured (set API_GATEWAY_BASE_URL and FILE_SERVICE_API_KEY)", domain.ErrInvalidInput)
	}
	fileID := strings.TrimSpace(req.FileID)
	if fileID == "" {
		return nil, fmt.Errorf("%w: file_id is required", domain.ErrInvalidInput)
	}

	data, detectedCT, detectedName, err := fc.DownloadBytes(ctx, fileID, maxIngestFileBytes)
	if err != nil {
		return nil, err
	}
	filename := strings.TrimSpace(req.Filename)
	if filename == "" {
		filename = detectedName
	}
	if filename == "" {
		filename = fileID + ".pdf"
	}
	ct := strings.TrimSpace(req.ContentType)
	if ct == "" {
		ct = detectedCT
	}
	source := strings.TrimSpace(req.Source)
	if source == "" {
		source = "file_service:" + fileID
	}

	meta := make(map[string]string, len(req.Metadata)+3)
	for k, v := range req.Metadata {
		meta[k] = v
	}
	meta["file_id"] = fileID
	meta["file_storage"] = "file-service"

	storeOrig := false
	return s.IngestFile(ctx, domain.IngestFileRequest{
		Filename:       filename,
		ContentType:    ct,
		Data:           data,
		Namespace:      req.Namespace,
		Title:          req.Title,
		Source:         source,
		CategoryPath:   req.CategoryPath,
		CrossPaths:     req.CrossPaths,
		Summary:        req.Summary,
		AutoClassify:   req.AutoClassify,
		UpsertBySource: req.UpsertBySource,
		AllowedRoles:   req.AllowedRoles,
		StoreOriginal:  &storeOrig,
		OCRMode:        req.OCRMode,
		OCRProvider:    req.OCRProvider,
		ChatProvider:   req.ChatProvider,
		EmbedProvider:  req.EmbedProvider,
		ChunkSize:      req.ChunkSize,
		ChunkOverlap:   req.ChunkOverlap,
		Metadata:       meta,
	})
}

// GetOriginalFileURL enforces RBAC on the document and returns a fresh signed download URL
// from File Service for the original uploaded binary (PDF/image).
func (s *RAGService) GetOriginalFileURL(ctx context.Context, docID string, callerRoles []string, overrideScope *domain.AccessScope) (*domain.FileDownloadRef, error) {
	fc := s.getFileClient()
	if fc == nil || !fc.Enabled() {
		return nil, fmt.Errorf("%w: file-service integration is not configured", domain.ErrInvalidInput)
	}
	doc, err := s.repo.GetDocument(ctx, docID)
	if err != nil {
		return nil, err
	}
	if overrideScope != nil && !NamespaceAllowed(*overrideScope, doc.Namespace) {
		return nil, domain.ErrForbiddenScope
	}
	scope, err := s.ResolveEffectiveScope(ctx, doc.Namespace, callerRoles, overrideScope)
	if err != nil {
		return nil, err
	}
	if !NamespaceAllowed(scope, doc.Namespace) || !CanAccessDocument(scope, doc.CategoryPath, doc.CrossPaths, doc.AllowedRoles) {
		return nil, domain.ErrForbiddenScope
	}
	fileID := ""
	if doc.Metadata != nil {
		fileID = strings.TrimSpace(doc.Metadata["file_id"])
	}
	if fileID == "" {
		return nil, fmt.Errorf("%w: document %s has no linked original file in file-service", domain.ErrDocumentNotFound, docID)
	}
	return fc.GetDownloadURL(ctx, fileID)
}

func stripOuterMarkdownFence(s string) string {
	trimmed := strings.TrimSpace(s)
	if !strings.HasPrefix(trimmed, "```") {
		return trimmed
	}
	if nl := strings.IndexByte(trimmed, '\n'); nl >= 0 {
		rest := trimmed[nl+1:]
		if strings.HasSuffix(strings.TrimSpace(rest), "```") {
			rest = strings.TrimSpace(rest)
			rest = strings.TrimSuffix(rest, "```")
			return strings.TrimSpace(rest)
		}
	}
	return trimmed
}

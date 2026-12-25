package service

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"rag-service/internal/chunker"
	"rag-service/internal/domain"
)

// NormalizeCategoryPath cleans a hierarchical category path (e.g. "Commerce/Payments/Refunds" -> "commerce/payments/refunds").
// Empty input defaults to "general".
func NormalizeCategoryPath(p string) string {
	clean := cleanPathRaw(p)
	if clean == "" {
		return "general"
	}
	return clean
}

func cleanPathRaw(p string) string {
	p = strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
	rawSegs := strings.Split(p, "/")
	segs := make([]string, 0, len(rawSegs))
	for _, s := range rawSegs {
		s = strings.ToLower(strings.TrimSpace(s))
		s = strings.ReplaceAll(s, " ", "-")
		if s == "" || s == "." || s == ".." {
			continue
		}
		segs = append(segs, s)
		if len(segs) >= 6 {
			break
		}
	}
	return strings.Join(segs, "/")
}

// NormalizeCrossPaths normalizes secondary symlink paths, deduplicating and excluding the primary path.
func NormalizeCrossPaths(primary string, paths []string) []string {
	if len(paths) == 0 {
		return nil
	}
	seen := map[string]struct{}{primary: {}}
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		norm := cleanPathRaw(p)
		if norm == "" {
			continue
		}
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
		if len(out) >= 5 {
			break
		}
	}
	return out
}

// ExtractOutlineFromSegments collects ordered unique headings from chunked segments (max 25).
func ExtractOutlineFromSegments(segments []chunker.Segment) []string {
	seen := make(map[string]struct{})
	var outline []string
	for _, seg := range segments {
		h := strings.TrimSpace(seg.Heading)
		if h == "" {
			continue
		}
		if _, ok := seen[h]; ok {
			continue
		}
		seen[h] = struct{}{}
		outline = append(outline, h)
		if len(outline) >= 25 {
			break
		}
	}
	return outline
}

// BuildFallbackSummary builds a concise ~180-rune summary from content when no AI summary is supplied.
func BuildFallbackSummary(content string, outline []string) string {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	var body []string
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		body = append(body, t)
		if len(strings.Join(body, " ")) > 240 {
			break
		}
	}
	text := strings.TrimSpace(strings.Join(body, " "))
	if text == "" && len(outline) > 0 {
		text = "Sections: " + strings.Join(outline, ", ")
	}
	runes := []rune(text)
	if len(runes) <= 180 {
		return text
	}
	cut := string(runes[:180])
	if idx := strings.LastIndexAny(cut, " \t"); idx > 100 {
		cut = cut[:idx]
	}
	return strings.TrimSpace(cut) + "..."
}

func (s *RAGService) autoClassifyDocument(
	ctx context.Context,
	chatProvName, title, content string,
	outline []string,
	namespace string,
) (categoryPath string, crossPaths []string, summary string) {
	categoryPath = "general"
	summary = BuildFallbackSummary(content, outline)

	chatProv, err := s.registry.GetChat(chatProvName)
	if err != nil || chatProv == nil {
		return categoryPath, nil, summary
	}

	existingEntries, _ := s.repo.ListNamespaceIndex(ctx, namespace, "")
	topCats := make(map[string]struct{})
	for _, e := range existingEntries {
		if e.CategoryPath != "" {
			topCats[e.CategoryPath] = struct{}{}
		}
	}
	var existingList []string
	for k := range topCats {
		existingList = append(existingList, k)
	}
	sort.Strings(existingList)
	if len(existingList) > 25 {
		existingList = existingList[:25]
	}

	previewRunes := []rune(content)
	if len(previewRunes) > 1200 {
		previewRunes = previewRunes[:1200]
	}

	prompt := fmt.Sprintf(
		"Classify this document into a hierarchical category path (1-3 lowercase segments separated by '/', e.g. 'commerce/payments/refunds'), optional cross_paths (up to 2 other relevant category paths), and a 1-sentence summary (max 160 chars).\nExisting categories in namespace '%s': %s\nTitle: %s\nHeadings: %s\nExcerpt:\n%s\n\nRespond ONLY with raw JSON: {\"category_path\":\"...\",\"cross_paths\":[\"...\"],\"summary\":\"...\"}",
		namespace,
		strings.Join(existingList, ", "),
		title,
		strings.Join(outline, " | "),
		string(previewRunes),
	)

	res, err := chatProv.Chat(ctx, domain.ChatRequest{
		SystemPrompt: "You are a knowledge base taxonomy classifier. Return valid JSON only.",
		Messages:     []domain.ChatMessage{{Role: "user", Content: prompt}},
		Temperature:  0.1,
	})
	if err != nil {
		s.logger.Warn("auto_classify failed, using fallback", "err", err)
		return categoryPath, nil, summary
	}

	var parsed struct {
		CategoryPath string   `json:"category_path"`
		CrossPaths   []string `json:"cross_paths"`
		Summary      string   `json:"summary"`
	}
	rawJSON := extractJSONObject(res.Content)
	if err := json.Unmarshal([]byte(rawJSON), &parsed); err != nil {
		return categoryPath, nil, summary
	}
	if strings.TrimSpace(parsed.CategoryPath) != "" {
		categoryPath = NormalizeCategoryPath(parsed.CategoryPath)
	}
	crossPaths = NormalizeCrossPaths(categoryPath, parsed.CrossPaths)
	if strings.TrimSpace(parsed.Summary) != "" {
		summary = strings.TrimSpace(parsed.Summary)
	}
	return categoryPath, crossPaths, summary
}

// GetKnowledgeTOC returns the Entry-Point & Hierarchical Table of Contents at `currentPath`.
func (s *RAGService) GetKnowledgeTOC(ctx context.Context, namespace, currentPath string, docLimit int) (*domain.TOCNodeResponse, error) {
	ns := strings.TrimSpace(namespace)
	if ns == "" {
		ns = "default"
	}
	if docLimit <= 0 || docLimit > 100 {
		docLimit = 50
	}

	cleanPath := cleanPathRaw(currentPath)
	entries, err := s.repo.ListNamespaceIndex(ctx, ns, cleanPath)
	if err != nil {
		return nil, err
	}

	parentPath := ""
	var breadcrumbs []string
	if cleanPath != "" {
		breadcrumbs = strings.Split(cleanPath, "/")
		if len(breadcrumbs) > 1 {
			parentPath = strings.Join(breadcrumbs[:len(breadcrumbs)-1], "/")
		}
	}

	type branchAgg struct {
		docIDs    map[string]struct{}
		subtopics map[string]struct{}
	}
	branchMap := make(map[string]*branchAgg)
	var directDocs []domain.DocumentIndexEntry

	addToBranch := func(fullPath, docID string) {
		var rel string
		if cleanPath == "" {
			rel = fullPath
		} else if strings.HasPrefix(fullPath, cleanPath+"/") {
			rel = strings.TrimPrefix(fullPath, cleanPath+"/")
		} else {
			return
		}
		if rel == "" {
			return
		}
		parts := strings.Split(rel, "/")
		childName := parts[0]
		agg, ok := branchMap[childName]
		if !ok {
			agg = &branchAgg{
				docIDs:    make(map[string]struct{}),
				subtopics: make(map[string]struct{}),
			}
			branchMap[childName] = agg
		}
		agg.docIDs[docID] = struct{}{}
		if len(parts) > 1 {
			agg.subtopics[parts[1]] = struct{}{}
		}
	}

	for _, e := range entries {
		cat := e.CategoryPath
		if cat == "" {
			cat = "general"
		}
		isDirectPrimary := (cleanPath != "" && cat == cleanPath)
		isDirectCross := false
		if cleanPath != "" && !isDirectPrimary {
			for _, xp := range e.CrossPaths {
				if xp == cleanPath {
					isDirectCross = true
					break
				}
			}
		}

		if isDirectPrimary || isDirectCross {
			docCopy := e
			docCopy.IsCrossRef = isDirectCross
			directDocs = append(directDocs, docCopy)
		}

		// Register primary or cross-ref paths into child branches
		if cleanPath == "" || strings.HasPrefix(cat, cleanPath+"/") {
			addToBranch(cat, e.ID)
		}
		for _, xp := range e.CrossPaths {
			if cleanPath == "" || strings.HasPrefix(xp, cleanPath+"/") {
				addToBranch(xp, e.ID)
			}
		}
	}

	branches := make([]domain.TOCBranch, 0, len(branchMap))
	for name, agg := range branchMap {
		childPath := name
		if cleanPath != "" {
			childPath = cleanPath + "/" + name
		}
		branches = append(branches, domain.TOCBranch{
			Name:          name,
			Path:          childPath,
			DocCount:      len(agg.docIDs),
			SubtopicCount: len(agg.subtopics),
		})
	}
	sort.Slice(branches, func(i, j int) bool { return branches[i].Name < branches[j].Name })

	if len(directDocs) > docLimit {
		directDocs = directDocs[:docLimit]
	}

	md := renderTOCMarkdown(ns, cleanPath, len(entries), branches, directDocs)
	return &domain.TOCNodeResponse{
		Namespace:          ns,
		CurrentPath:        cleanPath,
		ParentPath:         parentPath,
		Breadcrumbs:        breadcrumbs,
		TotalDocsInSubtree: len(entries),
		Branches:           branches,
		Documents:          directDocs,
		TOCMarkdown:        md,
	}, nil
}

func renderTOCMarkdown(ns, currentPath string, total int, branches []domain.TOCBranch, docs []domain.DocumentIndexEntry) string {
	var sb strings.Builder
	loc := "/"
	if currentPath != "" {
		loc = "/" + currentPath
	}
	sb.WriteString(fmt.Sprintf("# Knowledge TOC (%s) — %s (%d docs)\n\n", ns, loc, total))
	if len(branches) > 0 {
		sb.WriteString("## Sub-Branches\n")
		for _, b := range branches {
			sb.WriteString(fmt.Sprintf("- `%s/` (%d docs, %d subtopics)\n", b.Path, b.DocCount, b.SubtopicCount))
		}
		sb.WriteString("\n")
	}
	if len(docs) > 0 {
		sb.WriteString("## Documents at This Node\n")
		for _, d := range docs {
			xref := ""
			if d.IsCrossRef {
				xref = " [xref from " + d.CategoryPath + "]"
			}
			outline := ""
			if len(d.TOCOutline) > 0 {
				maxH := len(d.TOCOutline)
				if maxH > 5 {
					maxH = 5
				}
				outline = " | Sections: " + strings.Join(d.TOCOutline[:maxH], ", ")
			}
			sb.WriteString(fmt.Sprintf("- [%s] **%s**%s — %s%s\n", d.ID, d.Title, xref, d.Summary, outline))
		}
	}
	if len(branches) == 0 && len(docs) == 0 {
		sb.WriteString("(Empty knowledge node)\n")
	}
	return sb.String()
}

// SearchKnowledgeIndex searches only document titles, paths, summaries, and headings.
func (s *RAGService) SearchKnowledgeIndex(ctx context.Context, namespace, query string, limit int) ([]domain.DocumentIndexEntry, error) {
	return s.repo.SearchDocumentIndex(ctx, namespace, query, limit)
}

// ReadDocumentSections reconstructs clean logical sections from stored chunks by merging overlapping boundaries.
func (s *RAGService) ReadDocumentSections(ctx context.Context, documentID, headingFilter string) (*domain.DocumentSectionsResponse, error) {
	doc, err := s.repo.GetDocument(ctx, documentID)
	if err != nil {
		return nil, err
	}
	chunks, err := s.repo.ListDocumentChunks(ctx, documentID)
	if err != nil {
		return nil, err
	}

	var sections []domain.DocumentSection
	for _, ch := range chunks {
		h := strings.TrimSpace(ch.Heading)
		if h == "" {
			h = "General"
		}
		if len(sections) == 0 || sections[len(sections)-1].Heading != h {
			sections = append(sections, domain.DocumentSection{
				Heading:    h,
				Content:    ch.Content,
				ChunkStart: ch.ChunkIndex,
				ChunkEnd:   ch.ChunkIndex,
			})
			continue
		}
		last := &sections[len(sections)-1]
		last.Content = mergeChunkOverlap(last.Content, ch.Content, doc.ChunkOverlap+40)
		last.ChunkEnd = ch.ChunkIndex
	}

	filter := strings.ToLower(strings.TrimSpace(headingFilter))
	if filter != "" {
		var filtered []domain.DocumentSection
		for _, sec := range sections {
			if strings.Contains(strings.ToLower(sec.Heading), filter) {
				filtered = append(filtered, sec)
			}
		}
		if len(filtered) > 0 {
			sections = filtered
		}
	}

	totalTokens := 0
	for i := range sections {
		est := (utf8.RuneCountInString(sections[i].Content) + 3) / 4
		if est < 1 && sections[i].Content != "" {
			est = 1
		}
		sections[i].TokenEstimate = est
		totalTokens += est
	}

	return &domain.DocumentSectionsResponse{
		DocumentID:   doc.ID,
		Title:        doc.Title,
		CategoryPath: doc.CategoryPath,
		Summary:      doc.Summary,
		TOCOutline:   doc.TOCOutline,
		TotalTokens:  totalTokens,
		Sections:     sections,
	}, nil
}

// mergeChunkOverlap removes sliding-window duplicate text between consecutive chunks.
func mergeChunkOverlap(prev, next string, maxOverlapRunes int) string {
	if prev == "" {
		return next
	}
	if next == "" {
		return prev
	}
	if maxOverlapRunes <= 0 {
		maxOverlapRunes = 190
	}
	pRunes := []rune(prev)
	nRunes := []rune(next)
	maxCheck := maxOverlapRunes
	if len(pRunes) < maxCheck {
		maxCheck = len(pRunes)
	}
	if len(nRunes) < maxCheck {
		maxCheck = len(nRunes)
	}
	for k := maxCheck; k >= 12; k-- {
		if string(pRunes[len(pRunes)-k:]) == string(nRunes[:k]) {
			return prev + "\n" + strings.TrimSpace(string(nRunes[k:]))
		}
	}
	return prev + "\n" + next
}

type treeRouteSelection struct {
	DrillPath    string `json:"drill_path"`
	SelectedDocs []struct {
		ID       string   `json:"id"`
		Headings []string `json:"headings"`
	} `json:"selected_docs"`
}

func (s *RAGService) retrieveViaTreeIndex(
	ctx context.Context,
	req domain.QueryRequest,
	chatProv domain.AIProvider,
) ([]domain.RetrievedChunk, []string, int, error) {
	rootTOC, err := s.GetKnowledgeTOC(ctx, req.Namespace, "", 50)
	if err != nil {
		return nil, nil, 0, err
	}
	if rootTOC.TotalDocsInSubtree == 0 {
		return []domain.RetrievedChunk{}, []string{"/ (empty)"}, 0, nil
	}

	maxTokens := req.MaxContextTokens
	if maxTokens <= 0 {
		maxTokens = 4000
	}

	var trace []string
	var chosen []struct {
		ID       string
		Headings []string
	}

	if rootTOC.TotalDocsInSubtree <= 35 {
		// Fast-path: single-hop full catalog index selection
		allDocs, err := s.repo.ListNamespaceIndex(ctx, req.Namespace, "")
		if err != nil {
			return nil, nil, 0, err
		}
		var cat strings.Builder
		for _, d := range allDocs {
			cat.WriteString(fmt.Sprintf("- [%s] (%s) %s — %s | Headings: %s\n",
				d.ID, d.CategoryPath, d.Title, d.Summary, strings.Join(d.TOCOutline, ", ")))
		}
		trace = append(trace, fmt.Sprintf("/ (fast-path %d docs)", len(allDocs)))
		prompt := fmt.Sprintf(
			"Select up to %d most relevant document IDs (and optional specific heading names) to answer the question.\n\nCATALOG:\n%s\nQUESTION:\n%s\n\nRespond ONLY with JSON: {\"selected_docs\":[{\"id\":\"doc_...\",\"headings\":[\"...\"]}]}",
			req.TopK, cat.String(), req.Query,
		)
		if res, err := chatProv.Chat(ctx, domain.ChatRequest{
			Model:        req.Model,
			SystemPrompt: "You are a precise knowledge index router. Return JSON only.",
			Messages:     []domain.ChatMessage{{Role: "user", Content: prompt}},
			Temperature:  0,
		}); err == nil {
			var sel treeRouteSelection
			if json.Unmarshal([]byte(extractJSONObject(res.Content)), &sel) == nil {
				for _, sd := range sel.SelectedDocs {
					if sd.ID != "" {
						chosen = append(chosen, struct {
							ID       string
							Headings []string
						}{ID: sd.ID, Headings: sd.Headings})
					}
				}
			}
		}
	} else {
		// Multi-hop B-Tree TOC walk (scales to 10,000+ docs)
		currentPath := ""
		hints, _ := s.SearchKnowledgeIndex(ctx, req.Namespace, req.Query, 8)
		var hintBuf strings.Builder
		for _, h := range hints {
			hintBuf.WriteString(fmt.Sprintf("- [%s] (%s) %s — %s\n", h.ID, h.CategoryPath, h.Title, h.Summary))
		}

		for hop := 0; hop < 3; hop++ {
			node, err := s.GetKnowledgeTOC(ctx, req.Namespace, currentPath, 50)
			if err != nil {
				break
			}
			label := "/" + currentPath
			if currentPath == "" {
				label = "/"
			}
			trace = append(trace, label)

			prompt := fmt.Sprintf(
				"Navigate the Knowledge Base TOC to answer the question. Either pick `drill_path` (one of the Sub-Branches) to inspect deeper, OR select up to %d `selected_docs` IDs.\n\n%s\nINDEX HINTS:\n%s\nQUESTION:\n%s\n\nRespond ONLY with JSON: {\"drill_path\":\"\",\"selected_docs\":[{\"id\":\"...\",\"headings\":[\"...\"]}]}",
				req.TopK, node.TOCMarkdown, hintBuf.String(), req.Query,
			)
			res, err := chatProv.Chat(ctx, domain.ChatRequest{
				Model:        req.Model,
				SystemPrompt: "You are a hierarchical knowledge tree navigator. Return JSON only.",
				Messages:     []domain.ChatMessage{{Role: "user", Content: prompt}},
				Temperature:  0,
			})
			if err != nil {
				break
			}
			var sel treeRouteSelection
			if json.Unmarshal([]byte(extractJSONObject(res.Content)), &sel) != nil {
				break
			}
			for _, sd := range sel.SelectedDocs {
				if sd.ID != "" {
					chosen = append(chosen, struct {
						ID       string
						Headings []string
					}{ID: sd.ID, Headings: sd.Headings})
				}
			}
			if len(chosen) > 0 {
				break
			}
			nextPath := cleanPathRaw(sel.DrillPath)
			validBranch := false
			for _, b := range node.Branches {
				if b.Path == nextPath {
					validBranch = true
					break
				}
			}
			if !validBranch || nextPath == "" || nextPath == currentPath {
				break
			}
			currentPath = nextPath
		}
	}

	// Deterministic fallback if LLM router returned no valid document IDs
	if len(chosen) == 0 {
		hits, _ := s.SearchKnowledgeIndex(ctx, req.Namespace, req.Query, req.TopK)
		for _, h := range hits {
			chosen = append(chosen, struct {
				ID       string
				Headings []string
			}{ID: h.ID})
		}
		if len(chosen) > 0 {
			trace = append(trace, "index-search-fallback")
		}
	}

	var citations []domain.RetrievedChunk
	totalTokens := 0
	seenDoc := make(map[string]struct{})
	for _, pick := range chosen {
		if _, dup := seenDoc[pick.ID]; dup {
			continue
		}
		seenDoc[pick.ID] = struct{}{}
		hFilter := ""
		if len(pick.Headings) > 0 {
			hFilter = pick.Headings[0]
		}
		secResp, err := s.ReadDocumentSections(ctx, pick.ID, hFilter)
		if err != nil {
			continue
		}
		trace = append(trace, "doc:"+secResp.DocumentID)
		for _, sec := range secResp.Sections {
			if totalTokens > 0 && totalTokens+sec.TokenEstimate > maxTokens {
				break
			}
			totalTokens += sec.TokenEstimate
			citations = append(citations, domain.RetrievedChunk{
				Chunk: domain.Chunk{
					DocumentID:    secResp.DocumentID,
					DocumentTitle: secResp.Title,
					Namespace:     req.Namespace,
					ChunkIndex:    sec.ChunkStart,
					Heading:       sec.Heading,
					Content:       sec.Content,
					TokenEstimate: sec.TokenEstimate,
				},
				RRFScore: 1.0,
			})
		}
		if totalTokens >= maxTokens {
			break
		}
	}

	return citations, trace, totalTokens, nil
}

func extractJSONObject(s string) string {
	s = strings.TrimSpace(s)
	start := strings.IndexByte(s, '{')
	end := strings.LastIndexByte(s, '}')
	if start >= 0 && end > start {
		return s[start : end+1]
	}
	return s
}

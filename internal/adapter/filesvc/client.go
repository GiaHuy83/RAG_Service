package filesvc

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"rag-service/internal/domain"
)

// Client calls the Core Platform File Service strictly through API_GATEWAY_BASE_URL
// (Single Gateway Rule: never hardcode downstream container/service URLs).
type Client struct {
	baseURL string // e.g. https://core-platform-8zlf.onrender.com/api/files
	apiKey  string
	http    *http.Client
}

func New(apiGatewayBaseURL, pathPrefix, apiKey string, httpClient *http.Client) *Client {
	gw := strings.TrimRight(strings.TrimSpace(apiGatewayBaseURL), "/")
	prefix := strings.TrimSpace(pathPrefix)
	if prefix == "" {
		prefix = "/api/files"
	}
	if !strings.HasPrefix(prefix, "/") {
		prefix = "/" + prefix
	}
	base := ""
	if gw != "" {
		base = gw + strings.TrimRight(prefix, "/")
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	return &Client{
		baseURL: base,
		apiKey:  strings.TrimSpace(apiKey),
		http:    httpClient,
	}
}

func (c *Client) Enabled() bool {
	return c != nil && c.baseURL != "" && c.apiKey != ""
}

type presignUploadReq struct {
	Filename   string            `json:"filename"`
	MIMEType   string            `json:"mime_type"`
	SizeBytes  int64             `json:"size_bytes"`
	Visibility string            `json:"visibility"`
	TenantID   string            `json:"tenant_id,omitempty"`
	Metadata   map[string]string `json:"metadata,omitempty"`
}

type presignUploadResp struct {
	FileID    string            `json:"file_id"`
	Provider  string            `json:"provider"`
	Bucket    string            `json:"bucket"`
	ObjectKey string            `json:"object_key"`
	UploadURL string            `json:"upload_url"`
	Method    string            `json:"method"`
	Headers   map[string]string `json:"headers,omitempty"`
}

// Upload stores original file bytes in File Service using its 3-step presigned flow:
// 1. POST /api/v1/files/presign-upload
// 2. PUT (or returned method) raw bytes directly to presigned storage URL
// 3. POST /api/v1/files/{id}/confirm
func (c *Client) Upload(ctx context.Context, filename, mimeType, tenantID string, data []byte) (*domain.StoredFileRef, error) {
	if !c.Enabled() {
		return nil, fmt.Errorf("%w: file-service client is not configured", domain.ErrInvalidInput)
	}
	if filename == "" {
		filename = "document.bin"
	}
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	if tenantID == "" {
		tenantID = "default"
	}

	payload, _ := json.Marshal(presignUploadReq{
		Filename:   filename,
		MIMEType:   mimeType,
		SizeBytes:  int64(len(data)),
		Visibility: "PRIVATE",
		TenantID:   tenantID,
		Metadata:   map[string]string{"source": "rag-service"},
	})

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/v1/files/presign-upload", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", c.apiKey)

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("file-service presign-upload failed: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("file-service presign-upload HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var pre presignUploadResp
	if err := json.Unmarshal(body, &pre); err != nil || pre.FileID == "" || pre.UploadURL == "" {
		return nil, fmt.Errorf("file-service presign-upload returned invalid payload")
	}

	// Step 2: Upload bytes to presigned URL
	method := strings.ToUpper(strings.TrimSpace(pre.Method))
	if method == "" {
		method = http.MethodPut
	}
	upReq, err := http.NewRequestWithContext(ctx, method, pre.UploadURL, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	upReq.ContentLength = int64(len(data))
	for k, v := range pre.Headers {
		upReq.Header.Set(k, v)
	}
	if upReq.Header.Get("Content-Type") == "" {
		upReq.Header.Set("Content-Type", mimeType)
	}
	upResp, err := c.http.Do(upReq)
	if err != nil {
		return nil, fmt.Errorf("presigned upload failed: %w", err)
	}
	defer upResp.Body.Close()
	if upResp.StatusCode < 200 || upResp.StatusCode >= 300 {
		upErrBody, _ := io.ReadAll(io.LimitReader(upResp.Body, 4096))
		return nil, fmt.Errorf("presigned upload HTTP %d: %s", upResp.StatusCode, strings.TrimSpace(string(upErrBody)))
	}

	// Step 3: Confirm upload in File Service
	confReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/v1/files/"+url.PathEscape(pre.FileID)+"/confirm", nil)
	if err != nil {
		return nil, err
	}
	confReq.Header.Set("X-API-Key", c.apiKey)
	confResp, err := c.http.Do(confReq)
	if err != nil {
		return nil, fmt.Errorf("file-service confirm failed: %w", err)
	}
	defer confResp.Body.Close()
	if confResp.StatusCode < 200 || confResp.StatusCode >= 300 {
		cb, _ := io.ReadAll(io.LimitReader(confResp.Body, 4096))
		return nil, fmt.Errorf("file-service confirm HTTP %d: %s", confResp.StatusCode, strings.TrimSpace(string(cb)))
	}

	return &domain.StoredFileRef{
		FileID:    pre.FileID,
		Provider:  pre.Provider,
		Bucket:    pre.Bucket,
		ObjectKey: pre.ObjectKey,
	}, nil
}

// GetDownloadURL fetches a short-lived signed download URL from File Service.
func (c *Client) GetDownloadURL(ctx context.Context, fileID string) (*domain.FileDownloadRef, error) {
	if !c.Enabled() {
		return nil, fmt.Errorf("%w: file-service client is not configured", domain.ErrInvalidInput)
	}
	fileID = strings.TrimSpace(fileID)
	if fileID == "" {
		return nil, fmt.Errorf("%w: file_id is required", domain.ErrInvalidInput)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/api/v1/files/"+url.PathEscape(fileID)+"/url", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-API-Key", c.apiKey)

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("file-service get url failed: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("%w: file %s not found in file-service", domain.ErrDocumentNotFound, fileID)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("file-service get url HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var out domain.FileDownloadRef
	if err := json.Unmarshal(body, &out); err != nil || out.URL == "" {
		return nil, fmt.Errorf("file-service returned invalid download url payload")
	}
	if out.FileID == "" {
		out.FileID = fileID
	}
	return &out, nil
}

// DownloadBytes fetches the signed URL and downloads up to maxBytes of the file content.
func (c *Client) DownloadBytes(ctx context.Context, fileID string, maxBytes int64) ([]byte, string, string, error) {
	ref, err := c.GetDownloadURL(ctx, fileID)
	if err != nil {
		return nil, "", "", err
	}
	if maxBytes <= 0 {
		maxBytes = 15 << 20
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ref.URL, nil)
	if err != nil {
		return nil, "", "", err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, "", "", fmt.Errorf("failed downloading file bytes: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", "", fmt.Errorf("file download HTTP %d", resp.StatusCode)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, "", "", err
	}
	if int64(len(data)) > maxBytes {
		return nil, "", "", fmt.Errorf("%w: file exceeds %d byte limit", domain.ErrInvalidInput, maxBytes)
	}

	ct := resp.Header.Get("Content-Type")
	filename := ""
	if cd := resp.Header.Get("Content-Disposition"); cd != "" {
		if _, params, err := mime.ParseMediaType(cd); err == nil {
			filename = params["filename"]
		}
	}
	if filename == "" {
		if parsed, err := url.Parse(ref.URL); err == nil {
			base := path.Base(parsed.Path)
			if base != "" && base != "/" && base != "." {
				filename = base
			}
		}
	}
	return data, ct, filename, nil
}

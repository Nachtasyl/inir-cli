package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type aiHTTPRequest struct {
	Endpoint   string            `json:"endpoint"`
	Auth       string            `json:"auth"`
	Headers    map[string]string `json:"headers"`
	Payload    json.RawMessage   `json:"payload"`
	Attachment string            `json:"attachment"`
}

const aiUploadEndpoint = "https://generativelanguage.googleapis.com/upload/v1beta/files"

func aiHTTPClient() *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.ResponseHeaderTimeout = 2 * time.Minute
	return &http.Client{
		Transport: t,
		// In particular, never forward an API key to a redirected endpoint.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func aiEndpoint(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, fmt.Errorf("invalid HTTP endpoint")
	}
	return u, nil
}

func aiAuthorize(req *http.Request, scheme, key string) error {
	if scheme == "" || scheme == "none" {
		return nil
	}
	if key == "" {
		return fmt.Errorf("missing API credential")
	}
	switch scheme {
	case "bearer":
		req.Header.Set("Authorization", "Bearer "+key)
	case "anthropic":
		req.Header.Set("x-api-key", key)
		req.Header.Set("anthropic-version", "2023-06-01")
	case "gemini-header":
		req.Header.Set("x-goog-api-key", key)
	case "gemini-query":
		q := req.URL.Query()
		q.Set("key", key)
		req.URL.RawQuery = q.Encode()
	default:
		return fmt.Errorf("unsupported authentication scheme")
	}
	return nil
}

type aiUploadedFile struct {
	URI      string `json:"uri"`
	MimeType string `json:"mimeType"`
}

func aiUploadFile(ctx context.Context, client *http.Client, key, path string) (aiUploadedFile, error) {
	var result aiUploadedFile
	f, err := os.Open(path)
	if err != nil {
		return result, fmt.Errorf("cannot open attachment")
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return result, fmt.Errorf("attachment is not a regular file")
	}
	var head [512]byte
	n, err := io.ReadFull(f, head[:])
	if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
		return result, fmt.Errorf("cannot read attachment")
	}
	contentType := http.DetectContentType(head[:n])
	if contentType == "application/octet-stream" {
		if t := mime.TypeByExtension(filepath.Ext(path)); t != "" {
			contentType = t
		}
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return result, fmt.Errorf("cannot seek attachment")
	}
	start, err := http.NewRequestWithContext(ctx, http.MethodPost, aiUploadEndpoint, strings.NewReader(`{"file":{"display_name":"Image"}}`))
	if err != nil {
		return result, err
	}
	start.Header.Set("x-goog-api-key", key)
	start.Header.Set("Content-Type", "application/json")
	start.Header.Set("X-Goog-Upload-Protocol", "resumable")
	start.Header.Set("X-Goog-Upload-Command", "start")
	start.Header.Set("X-Goog-Upload-Header-Content-Length", strconv.FormatInt(st.Size(), 10))
	start.Header.Set("X-Goog-Upload-Header-Content-Type", contentType)
	resp, err := client.Do(start)
	if err != nil {
		return result, fmt.Errorf("attachment upload could not start")
	}
	uploadURL := resp.Header.Get("X-Goog-Upload-URL")
	_ = resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return result, fmt.Errorf("attachment upload start returned HTTP %d", resp.StatusCode)
	}
	u, err := aiEndpoint(uploadURL)
	if err != nil || u.Scheme != "https" || u.Hostname() != "generativelanguage.googleapis.com" {
		return result, fmt.Errorf("invalid attachment upload URL")
	}
	upload, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), f)
	if err != nil {
		return result, fmt.Errorf("invalid attachment upload request")
	}
	upload.ContentLength = st.Size()
	upload.Header.Set("x-goog-api-key", key)
	upload.Header.Set("Content-Type", contentType)
	upload.Header.Set("X-Goog-Upload-Offset", "0")
	upload.Header.Set("X-Goog-Upload-Command", "upload, finalize")
	resp, err = client.Do(upload)
	if err != nil {
		return result, fmt.Errorf("attachment upload failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return result, fmt.Errorf("attachment upload returned HTTP %d", resp.StatusCode)
	}
	var response struct {
		File aiUploadedFile `json:"file"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&response); err != nil || response.File.URI == "" {
		return result, fmt.Errorf("invalid attachment upload response")
	}
	result = response.File
	if result.MimeType == "" {
		result.MimeType = contentType
	}
	return result, nil
}

// Replace the typed file_data placeholders, never user-written text that
// happens to contain the same token.
func aiAttachmentPayload(payload json.RawMessage, file aiUploadedFile) (json.RawMessage, error) {
	// Keep every top-level and per-message field, including provider extras.
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(payload, &raw); err != nil {
		return nil, err
	}
	var contents []map[string]json.RawMessage
	if err := json.Unmarshal(raw["contents"], &contents); err != nil {
		return nil, err
	}
	if len(contents) == 0 {
		return nil, fmt.Errorf("no attachment message")
	}
	last := contents[len(contents)-1]
	var parts []map[string]json.RawMessage
	if err := json.Unmarshal(last["parts"], &parts); err != nil {
		return nil, err
	}
	for _, part := range parts {
		var data struct {
			URI  string `json:"file_uri"`
			MIME string `json:"mime_type"`
		}
		if err := json.Unmarshal(part["file_data"], &data); err != nil || data.URI != "{{ fileUriVarName }}" || data.MIME != "{{ fileMimeTypeVarName }}" {
			continue
		}
		part["file_data"], _ = json.Marshal(map[string]string{"file_uri": file.URI, "mime_type": file.MimeType})
		last["parts"], _ = json.Marshal(parts)
		raw["contents"], _ = json.Marshal(contents)
		return json.Marshal(raw)
	}
	return nil, fmt.Errorf("missing attachment placeholder")
}

func streamAIRequest(ctx context.Context, client *http.Client, r aiHTTPRequest, key string, output io.Writer) error {
	u, err := aiEndpoint(r.Endpoint)
	if err != nil {
		return err
	}
	if !json.Valid(r.Payload) {
		return fmt.Errorf("invalid request payload")
	}
	if r.Attachment != "" {
		// Only Google's own Gemini Files API can receive this upload. An
		// OpenAI-compatible/custom endpoint's key must never be sent to Google.
		if u.Scheme != "https" || u.Hostname() != "generativelanguage.googleapis.com" || key == "" || (r.Auth != "gemini-query" && r.Auth != "gemini-header") {
			return fmt.Errorf("attachments require the official Gemini endpoint")
		}
		file, err := aiUploadFile(ctx, client, key, r.Attachment)
		if err != nil {
			return err
		}
		r.Payload, err = aiAttachmentPayload(r.Payload, file)
		if err != nil {
			return err
		}
		event, _ := json.Marshal(map[string]aiUploadedFile{"uploadedFile": file})
		if _, err := fmt.Fprintf(output, "%s\n,\n", event); err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(r.Payload))
	if err != nil {
		return fmt.Errorf("invalid AI request")
	}
	for k, v := range r.Headers {
		if v != "" {
			req.Header.Set(k, v)
		}
	}
	if req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if err := aiAuthorize(req, r.Auth, key); err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		// net/http errors may include the URL and thus a Gemini query key.
		return fmt.Errorf("AI endpoint connection failed")
	}
	defer resp.Body.Close()
	_, copyErr := io.Copy(output, resp.Body)
	_, statusErr := fmt.Fprintf(output, "\n__INIR_HTTP_STATUS__:%d\n", resp.StatusCode)
	if copyErr != nil {
		return fmt.Errorf("AI response stream interrupted")
	}
	return statusErr
}

func runAIRequest() int {
	var r aiHTTPRequest
	if err := json.NewDecoder(io.LimitReader(os.Stdin, 64<<20)).Decode(&r); err != nil {
		fmt.Fprintln(os.Stderr, "inir AI: invalid request")
		return 1
	}
	if err := streamAIRequest(context.Background(), aiHTTPClient(), r, os.Getenv("API_KEY"), os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "inir AI:", err)
		return 1
	}
	return 0
}

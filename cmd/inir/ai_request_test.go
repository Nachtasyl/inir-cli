package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAIRequestAuthenticationAndStream(t *testing.T) {
	for _, scheme := range []string{"none", "bearer", "anthropic", "gemini-header", "gemini-query"} {
		t.Run(scheme, func(t *testing.T) {
			key := "fixture&key"
			payload := json.RawMessage(`{"message":"` + strings.Repeat("x", 150000) + `"}`)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.URL.Query().Get("existing") != "1" || r.Header.Get("x-opencode-session") != "session-test" {
					t.Error("request method, query or header lost")
				}
				wantBearer, wantAnthropic, wantGemini, wantQuery := "", "", "", ""
				switch scheme {
				case "bearer":
					wantBearer = "Bearer " + key
				case "anthropic":
					wantAnthropic = key
				case "gemini-header":
					wantGemini = key
				case "gemini-query":
					wantQuery = key
				}
				if r.Header.Get("Authorization") != wantBearer || r.Header.Get("x-api-key") != wantAnthropic || r.Header.Get("x-goog-api-key") != wantGemini || r.URL.Query().Get("key") != wantQuery {
					t.Error("wrong authentication transport")
				}
				if scheme == "anthropic" && r.Header.Get("anthropic-version") != "2023-06-01" {
					t.Error("missing Anthropic version")
				}
				got, _ := io.ReadAll(r.Body)
				if !bytes.Equal(got, payload) {
					t.Error("large payload changed")
				}
				w.WriteHeader(401)
				_, _ = io.WriteString(w, "data: first\n\ndata: second\n")
			}))
			defer server.Close()
			var out bytes.Buffer
			err := streamAIRequest(context.Background(), aiHTTPClient(), aiHTTPRequest{
				Endpoint: server.URL + "?existing=1", Auth: scheme, Payload: payload,
				Headers: map[string]string{"x-opencode-session": "session-test"},
			}, key, &out)
			if err != nil || out.String() != "data: first\n\ndata: second\n\n__INIR_HTTP_STATUS__:401\n" {
				t.Fatalf("stream/status = %q, %v", out.String(), err)
			}
		})
	}
}

func TestAIRequestNeverFollowsCredentialRedirect(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("unexpected redirected request")
	}))
	defer target.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer source.Close()
	var out bytes.Buffer
	err := streamAIRequest(context.Background(), aiHTTPClient(), aiHTTPRequest{Endpoint: source.URL, Auth: "gemini-query", Payload: json.RawMessage("{}")}, "private-fixture-key", &out)
	if err != nil || !strings.Contains(out.String(), "__INIR_HTTP_STATUS__:307") {
		t.Fatalf("redirect response = %q, %v", out.String(), err)
	}
}

type aiRoundTripper func(*http.Request) (*http.Response, error)

func (f aiRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestAIRequestAttachmentContract(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sample.png")
	image := []byte{137, 80, 78, 71, 13, 10, 26, 10}
	if err := os.WriteFile(path, image, 0600); err != nil {
		t.Fatal(err)
	}
	key := "fixture-key"
	uri := "https://generativelanguage.googleapis.com/v1beta/files/fixture"
	steps := 0
	client := &http.Client{Transport: aiRoundTripper(func(r *http.Request) (*http.Response, error) {
		steps++
		if r.URL.Hostname() != "generativelanguage.googleapis.com" {
			t.Fatal("unexpected upload host")
		}
		body, _ := io.ReadAll(r.Body)
		_ = r.Body.Close()
		response := &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(""))}
		switch steps {
		case 1:
			if r.Header.Get("x-goog-api-key") != key || r.Header.Get("X-Goog-Upload-Command") != "start" || r.Header.Get("X-Goog-Upload-Header-Content-Length") != "8" || r.Header.Get("X-Goog-Upload-Header-Content-Type") != "image/png" {
				t.Error("invalid resumable start")
			}
			response.Header.Set("X-Goog-Upload-URL", "https://generativelanguage.googleapis.com/upload/session")
		case 2:
			if !bytes.Equal(body, image) || r.ContentLength != 8 || r.Header.Get("X-Goog-Upload-Command") != "upload, finalize" {
				t.Error("attachment upload changed")
			}
			response.Body = io.NopCloser(strings.NewReader(`{"file":{"uri":"` + uri + `","mimeType":"image/png"}}`))
		case 3:
			if !bytes.Contains(body, []byte(uri)) || !bytes.Contains(body, []byte(`"text":"{{ fileUriVarName }}"`)) || bytes.Contains(body, []byte(`"file_uri":"{{ fileUriVarName }}"`)) || r.URL.Query().Get("key") != key {
				t.Errorf("attachment payload not replaced structurally: %s", body)
			}
			response.Body = io.NopCloser(strings.NewReader("[{}]"))
		default:
			t.Fatal("unexpected request")
		}
		return response, nil
	})}
	var out bytes.Buffer
	err := streamAIRequest(context.Background(), client, aiHTTPRequest{
		Endpoint: "https://generativelanguage.googleapis.com/v1beta/models/test:streamGenerateContent", Auth: "gemini-query",
		Attachment: path,
		Payload:    json.RawMessage(`{"contents":[{"role":"user","parts":[{"text":"{{ fileUriVarName }}"},{"file_data":{"file_uri":"{{ fileUriVarName }}","mime_type":"{{ fileMimeTypeVarName }}"}}]}],"extra":true}`),
	}, key, &out)
	if err != nil || steps != 3 || !strings.Contains(out.String(), "uploadedFile") || !strings.Contains(out.String(), "__INIR_HTTP_STATUS__:200") {
		t.Fatalf("attachment = %q, %v, steps=%d", out.String(), err, steps)
	}
	steps = 0
	err = streamAIRequest(context.Background(), client, aiHTTPRequest{Endpoint: "https://other.example", Auth: "bearer", Attachment: path, Payload: json.RawMessage("{}")}, key, &out)
	if err == nil || steps != 0 {
		t.Fatal("third-party credential was permitted for Google upload")
	}
}

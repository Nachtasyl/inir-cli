package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGeminiNativePayload(t *testing.T) {
	prompt := "wallpaper \"with a quote\" and \\"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/gemini-fixture:generateContent" || r.Header.Get("x-goog-api-key") != "fixture" {
			t.Errorf("wrong request")
		}
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		parts := payload["contents"].([]any)[0].(map[string]any)["parts"].([]any)
		if parts[1].(map[string]any)["text"] != prompt || parts[0].(map[string]any)["inline_data"].(map[string]any)["data"] != "AQID" {
			t.Error("payload data changed")
		}
		w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"anime"}]}}]}`))
	}))
	defer server.Close()
	got, err := geminiGenerate(server.Client(), server.URL+"/", "gemini-fixture", "fixture", geminiWallpaperPayload([]byte{1, 2, 3}, prompt))
	if err != nil || got != "anime" {
		t.Fatalf("%q %v", got, err)
	}
	if _, err := geminiGenerate(server.Client(), server.URL+"/", "../bad", "fixture", nil); err == nil {
		t.Fatal("invalid model accepted")
	}
}

func TestGeminiTranslationPublication(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "config.json")
	if err := os.WriteFile(config, []byte(`{"language":{"ui":"en_US","other":"keep"},"personal":42}`), 0600); err != nil {
		t.Fatal(err)
	}
	source := []byte(`{"Hello %1":"Hello %1","Line":"line\nline"}`)
	payload, _ := json.Marshal(geminiTranslationPayload("es_AR", source))
	if !strings.Contains(string(payload), "es_AR") || !strings.Contains(string(payload), "Preserve placeholders") {
		t.Fatal("translation instruction lost")
	}
	target, err := publishTranslation(config, "es_AR", `{"Hello %1":"Hola %1","Line":"linea\nlinea"}`)
	if err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(target)
	if _, err := publishTranslation(config, "es_AR", `["bad"]`); err == nil {
		t.Fatal("invalid translation accepted")
	}
	if _, err := publishTranslation(config, "../escape", `{"Hello":"Hola"}`); err == nil {
		t.Fatal("path traversal accepted")
	}
	after, _ := os.ReadFile(target)
	if string(before) != string(after) {
		t.Fatal("invalid response replaced translation")
	}
	data, _ := os.ReadFile(config)
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	lang := got["language"].(map[string]any)
	if lang["ui"] != "es_AR" || lang["other"] != "keep" || got["personal"] != float64(42) {
		t.Fatalf("config changed unrelated values: %s", data)
	}
}

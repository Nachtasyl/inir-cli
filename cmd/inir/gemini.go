package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/snowarch/inir-cli/internal/look"
)

const geminiEndpoint = "https://generativelanguage.googleapis.com/v1beta/models/"

var geminiModelName = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
var geminiLocaleName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
var wallpaperCategories = []string{"abstract", "anime", "city", "minimalist", "landscape", "plants", "person", "space"}

func geminiKey() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "secret-tool", "lookup", "application", "illogical-impulse").Output()
	var data struct {
		APIKeys struct {
			Gemini string `json:"gemini"`
		} `json:"apiKeys"`
	}
	if err != nil || json.Unmarshal(out, &data) != nil || strings.TrimSpace(data.APIKeys.Gemini) == "" {
		return "", fmt.Errorf("Gemini API key not set. Type /key on the AI sidebar to configure")
	}
	return data.APIKeys.Gemini, nil
}

func geminiGenerate(client *http.Client, endpoint, model, key string, payload any) (string, error) {
	if !geminiModelName.MatchString(model) {
		return "", fmt.Errorf("invalid Gemini model")
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequest(http.MethodPost, endpoint+model+":generateContent", bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", key)
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("Gemini API connection failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("Gemini API returned HTTP %d", resp.StatusCode)
	}
	var result struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&result); err != nil {
		return "", fmt.Errorf("invalid Gemini response")
	}
	if len(result.Candidates) == 0 || len(result.Candidates[0].Content.Parts) == 0 {
		return "", fmt.Errorf("empty Gemini response; check quota or model availability")
	}
	text := result.Candidates[0].Content.Parts[0].Text
	if strings.TrimSpace(text) == "" {
		return "", fmt.Errorf("empty Gemini response")
	}
	return text, nil
}

func geminiClient() *http.Client {
	return &http.Client{
		Timeout:       300 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func geminiWallpaperPayload(jpeg []byte, prompt string) map[string]any {
	return map[string]any{
		"contents": []any{map[string]any{"parts": []any{
			map[string]any{"inline_data": map[string]string{"mime_type": "image/jpeg", "data": base64.StdEncoding.EncodeToString(jpeg)}},
			map[string]string{"text": prompt},
		}}},
		"generationConfig": map[string]any{
			"responseMimeType": "text/x.enum",
			"responseSchema":   map[string]any{"type": "string", "enum": wallpaperCategories},
			"temperature":      0,
		},
	}
}

func runGeminiWallpaper(args []string) int {
	if len(args) < 1 || len(args) > 3 {
		return 2
	}
	model, prompt := os.Getenv("GEMINI_WALLPAPER_MODEL"), os.Getenv("GEMINI_WALLPAPER_PROMPT")
	if len(args) > 1 && args[1] != "" {
		model = args[1]
	}
	if len(args) > 2 && args[2] != "" {
		prompt = args[2]
	}
	if model == "" {
		model = "gemini-2.0-flash"
	}
	if prompt == "" {
		prompt = "Categorize the wallpaper. Its file name is " + filepath.Base(args[0])
	}
	fail := func(err error) int { fmt.Fprintln(os.Stderr, "inir wallpaper category:", err); return 1 }
	key, err := geminiKey()
	if err != nil {
		return fail(err)
	}
	path, err := filepath.Abs(args[0])
	if err != nil {
		return fail(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	jpeg, err := exec.CommandContext(ctx, "magick", path+"[0]", "-resize", "200x", "-quality", "50", "jpeg:-").Output()
	if err != nil {
		return fail(fmt.Errorf("wallpaper resize failed: %w", err))
	}
	text, err := geminiGenerate(geminiClient(), geminiEndpoint, model, key, geminiWallpaperPayload(jpeg, prompt))
	if err != nil {
		return fail(err)
	}
	category := strings.TrimSpace(text)
	if !slices.Contains(wallpaperCategories, category) {
		return fail(fmt.Errorf("invalid wallpaper category"))
	}
	fmt.Println(category)
	return 0
}

func geminiTranslationPayload(locale string, source []byte) map[string]any {
	instruction := "You are to translate the user interface of a **desktop shell**. Given a JSON object of key-value pairs, return a JSON with the same structure, with keys unchanged and values translated to " + locale + ". Be as **concise** as possible to save screen space, and make sure terminology is relevant (e.g. \"discharging\" refers to the battery status). Preserve placeholders like %1, %2, {0}, <name> verbatim. Preserve newline characters (\\n) and HTML/markup tags exactly as in the source."
	return map[string]any{
		"contents":         []any{map[string]any{"parts": []any{map[string]string{"text": instruction + "\n```\n" + string(source) + "\n```\n"}}}},
		"generationConfig": map[string]any{"temperature": 0, "responseMimeType": "application/json"},
	}
}

func publishTranslation(config, locale, translated string) (string, error) {
	if !geminiLocaleName.MatchString(locale) {
		return "", fmt.Errorf("invalid locale")
	}
	var values map[string]string
	if err := json.Unmarshal([]byte(translated), &values); err != nil || len(values) == 0 {
		return "", fmt.Errorf("Gemini returned invalid translation JSON; existing translation untouched")
	}
	dir := filepath.Join(filepath.Dir(config), "translations")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, ".translation-*.json")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	if _, err = io.WriteString(tmp, strings.TrimSpace(translated)+"\n"); err != nil {
		tmp.Close()
		return "", err
	}
	if err = tmp.Close(); err != nil {
		return "", err
	}
	target := filepath.Join(dir, locale+".json")
	if err = os.Rename(tmp.Name(), target); err != nil {
		return "", err
	}
	err = look.Edit(config, func(cfg *look.Object) (bool, error) {
		look.Set(cfg, locale, "language", "ui")
		return true, nil
	})
	return target, err
}

func runGeminiTranslate(args []string) int {
	if len(args) < 2 || len(args) > 3 || !geminiLocaleName.MatchString(args[1]) {
		fmt.Fprintln(os.Stderr, "Usage: inir __gemini-translate SHELL_ROOT LOCALE [MODEL]")
		return 2
	}
	locale, model := args[1], os.Getenv("GEMINI_MODEL")
	if len(args) == 3 && args[2] != "" {
		model = args[2]
	}
	if model == "" {
		model = "gemini-2.5-flash"
	}
	notify := func(urgent bool, title, message string) {
		argv := []string{"-a", "Shell"}
		if urgent {
			argv = append(argv, "-u", "critical")
		}
		_ = exec.Command("notify-send", append(argv, "--", title, message)...).Run()
	}
	fail := func(err error) int {
		notify(true, "Translation failed", err.Error())
		fmt.Fprintln(os.Stderr, "inir translation:", err)
		return 1
	}
	key, err := geminiKey()
	if err != nil {
		return fail(err)
	}
	source, err := os.ReadFile(filepath.Join(args[0], "translations", "en_US.json"))
	if err != nil {
		return fail(err)
	}
	notify(false, "Translation started", "Translating to "+locale+" with "+model+". Takes ~2 minutes, you'll be notified when done.")
	translated, err := geminiGenerate(geminiClient(), geminiEndpoint, model, key, geminiTranslationPayload(locale, source))
	if err != nil {
		return fail(err)
	}
	target, err := publishTranslation(look.ConfigPath(), locale, translated)
	if err != nil {
		return fail(err)
	}
	notify(false, "Translation complete", "Saved to "+target+". Edit there to refine.")
	return 0
}

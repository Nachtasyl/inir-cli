package main

import (
	"context"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

var ocrLanguageName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

func ocrLocale(locale string) string {
	locale = strings.ToLower(locale)
	switch {
	case strings.HasPrefix(locale, "ja"):
		return "jpn"
	case strings.HasPrefix(locale, "ru"):
		return "rus"
	case strings.HasPrefix(locale, "zh_tw"), strings.HasPrefix(locale, "zh_hk"), strings.HasPrefix(locale, "zh_mo"):
		return "chi_tra"
	case strings.HasPrefix(locale, "zh"):
		return "chi_sim"
	case strings.HasPrefix(locale, "es"):
		return "spa"
	default:
		return "eng"
	}
}

func ocrPageMode(langs string, width, height int) string {
	if strings.Contains(langs, "jpn_vert") || strings.Contains(langs, "chi_sim_vert") || strings.Contains(langs, "chi_tra_vert") {
		return "5"
	}
	if height > 0 && width > height*3 {
		return "7"
	}
	return "6"
}

func nonemptyOCRFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular() && st.Size() > 0
}

func ensureOCRLanguage(ctx context.Context, dir, system, lang string) bool {
	if !ocrLanguageName.MatchString(lang) {
		return false
	}
	target := filepath.Join(dir, lang+".traineddata")
	if nonemptyOCRFile(target) {
		return true
	}
	f, err := os.CreateTemp(dir, "."+lang+"-*.part")
	if err != nil {
		return false
	}
	tmp := f.Name()
	f.Close()
	defer os.Remove(tmp)
	if system != "" {
		source := filepath.Join(system, lang+".traineddata")
		if nonemptyOCRFile(source) {
			_ = os.Remove(tmp)
			return os.Symlink(source, tmp) == nil && os.Rename(tmp, target) == nil
		}
	}
	for _, prefix := range []string{
		"https://raw.githubusercontent.com/tesseract-ocr/tessdata_fast/main/",
		"https://cdn.jsdelivr.net/gh/tesseract-ocr/tessdata_fast@main/",
	} {
		_ = os.Remove(tmp)
		cmd := exec.CommandContext(ctx, "curl", "-fL", "--proto", "=https", "--proto-redir", "=https", "--connect-timeout", "8", "--max-time", "60", "--retry", "2", "--retry-delay", "1", "-o", tmp, prefix+lang+".traineddata")
		if cmd.Run() == nil && nonemptyOCRFile(tmp) && os.Rename(tmp, target) == nil {
			return true
		}
		if ctx.Err() != nil {
			break
		}
	}
	return false
}

func ocrDimensions(ctx context.Context, path string) (int, int) {
	if f, err := os.Open(path); err == nil {
		cfg, _, err := image.DecodeConfig(f)
		f.Close()
		if err == nil {
			return cfg.Width, cfg.Height
		}
	}
	data, _ := exec.CommandContext(ctx, "magick", "identify", "-format", "%w %h", path+"[0]").Output()
	fields := strings.Fields(string(data))
	if len(fields) != 2 {
		return 0, 0
	}
	w, _ := strconv.Atoi(fields[0])
	h, _ := strconv.Atoi(fields[1])
	return w, h
}

func runOCR(args []string) int {
	fail := func(code int, text string) int { fmt.Fprintln(os.Stderr, text); return code }
	if len(args) < 1 || len(args) > 2 {
		return fail(2, "OCR input image is missing")
	}
	path, err := filepath.Abs(args[0])
	if err != nil || !nonemptyOCRFile(path) {
		return fail(2, "OCR input image is missing")
	}
	tesseract, err := exec.LookPath("tesseract")
	if err != nil {
		return fail(127, "tesseract is not installed")
	}
	requested := "auto"
	if len(args) == 2 {
		requested = args[1]
	}
	auto := requested == "" || requested == "auto"
	if auto {
		for _, k := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
			if locale := os.Getenv(k); locale != "" {
				requested = ocrLocale(locale)
				break
			}
		}
		if requested == "" || requested == "auto" {
			requested = "eng"
		}
	}
	dir := os.Getenv("INIR_TESSDATA_DIR")
	if dir == "" {
		data := os.Getenv("XDG_DATA_HOME")
		if data == "" {
			data = filepath.Join(os.Getenv("HOME"), ".local", "share")
		}
		dir = filepath.Join(data, "inir", "tessdata")
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fail(5, "Could not create iNiR OCR data directory: "+dir)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	probe, cancel := context.WithTimeout(ctx, 10*time.Second)
	out, _ := exec.CommandContext(probe, tesseract, "--list-langs").CombinedOutput()
	cancel()
	line, _, _ := strings.Cut(string(out), "\n")
	_, tail, found := strings.Cut(line, "\"")
	system, _, _ := strings.Cut(tail, "\"")
	if !found {
		system = ""
	}
	var selected, missing []string
	for _, lang := range strings.Split(requested, "+") {
		if lang == "" {
			continue
		}
		if ensureOCRLanguage(ctx, dir, system, lang) {
			selected = append(selected, lang)
		} else {
			missing = append(missing, lang)
		}
	}
	if auto && len(selected) == 0 && ensureOCRLanguage(ctx, dir, system, "eng") {
		selected = []string{"eng"}
	} else if !auto && len(missing) > 0 {
		return fail(4, "Could not provision Tesseract language data: "+strings.Join(missing, "+")+". Check the network or install the distro language pack.")
	}
	if len(selected) == 0 {
		return fail(3, "No usable Tesseract language data is available")
	}
	langs := strings.Join(selected, "+")
	w, h := ocrDimensions(ctx, path)
	psm := ocrPageMode(langs, w, h)
	work := path
	if h > 0 && h < 140 {
		if tmp, err := os.CreateTemp("", "inir-ocr-*.png"); err == nil {
			tmp.Close()
			defer os.Remove(tmp.Name())
			if exec.CommandContext(ctx, "magick", path, "-filter", "Lanczos", "-resize", "200%", "-colorspace", "Gray", "-contrast-stretch", "0x4%", "-sharpen", "0x0.55", tmp.Name()).Run() == nil {
				work = tmp.Name()
			}
		}
	}
	cmd := exec.CommandContext(ctx, tesseract, work, "stdout", "--tessdata-dir", dir, "-l", langs, "--psm", psm)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		if exit, ok := err.(*exec.ExitError); ok && exit.ExitCode() > 0 {
			return exit.ExitCode()
		}
		return 1
	}
	return 0
}

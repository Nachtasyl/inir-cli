package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestOCRLanguageAndSegmentation(t *testing.T) {
	for _, c := range []struct{ locale, want string }{
		{"ja_JP", "jpn"}, {"ru_RU", "rus"}, {"zh_TW", "chi_tra"}, {"zh_HK", "chi_tra"},
		{"zh_CN", "chi_sim"}, {"es_AR", "spa"}, {"en_US", "eng"},
	} {
		if got := ocrLocale(c.locale); got != c.want {
			t.Errorf("%s: %s", c.locale, got)
		}
	}
	for _, c := range []struct {
		lang string
		w, h int
		psm  string
	}{
		{"eng", 600, 80, "7"}, {"jpn_vert+eng", 600, 80, "5"}, {"rus", 200, 500, "6"},
	} {
		if got := ocrPageMode(c.lang, c.w, c.h); got != c.psm {
			t.Errorf("%+v: %s", c, got)
		}
	}
	d := t.TempDir()
	system, cache, bin := filepath.Join(d, "system"), filepath.Join(d, "cache"), filepath.Join(d, "bin")
	for _, p := range []string{system, cache, bin} {
		if err := os.Mkdir(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	source := filepath.Join(system, "jpn.traineddata")
	if err := os.WriteFile(source, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	if !ensureOCRLanguage(context.Background(), cache, system, "jpn") {
		t.Fatal("could not link system model")
	}
	if got, err := os.Readlink(filepath.Join(cache, "jpn.traineddata")); err != nil || got != source {
		t.Fatalf("%q %v", got, err)
	}
	stub := `#!/bin/sh
while [ "$#" -gt 0 ]; do
    if [ "$1" = -o ]; then out="$2"; shift 2; else last="$1"; shift; fi
done
case "$last" in *raw.githubusercontent.com*) exit 1;; *cdn.jsdelivr.net*) printf 'downloaded fixture' > "$out";; *) exit 1;; esac
`
	if err := os.WriteFile(filepath.Join(bin, "curl"), []byte(stub), 0700); err != nil {
		t.Fatal(err)
	}
	if !ensureOCRLanguage(context.Background(), cache, system, "spa") {
		t.Fatal("mirror fallback failed")
	}
	if got, err := os.ReadFile(filepath.Join(cache, "spa.traineddata")); err != nil || string(got) != "downloaded fixture" {
		t.Fatalf("%q %v", got, err)
	}
	if ensureOCRLanguage(context.Background(), cache, system, "../escape") {
		t.Fatal("unsafe language accepted")
	}
}

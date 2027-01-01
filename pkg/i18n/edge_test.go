// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package i18n

import (
	"sync"
	"testing"
)

func TestNormalizeDetectAndCatalogIsolation(t *testing.T) {
	cases := map[string]string{
		"":            "en",
		"en_US.UTF-8": "en",
		"zh_CN":       "zh-CN",
		"zh-Hans-CN":  "zh-CN",
		"zh-TW":       "zh-TW",
		"zh-HK":       "zh-TW",
		"ja_JP.UTF-8": "ja",
		"fr-FR":       "en",
	}
	for raw, want := range cases {
		if got := NormalizeLang(raw); got != want {
			t.Fatalf("NormalizeLang(%q) = %q, want %q", raw, got, want)
		}
	}

	t.Setenv("LC_ALL", "ja_JP.UTF-8")
	if got := DetectSystemLang(); got != "ja" {
		t.Fatalf("DetectSystemLang(ja_JP) = %q, want ja", got)
	}

	langs := SupportedLanguages()
	if len(langs) != 4 {
		t.Fatalf("expected 4 supported languages, got %d", len(langs))
	}
	for _, info := range langs {
		if NativeName(info.Code) == "" {
			t.Fatalf("empty NativeName for %q", info.Code)
		}
	}

	// Mutating returned catalog must not corrupt internal state.
	cat := Catalog("en")
	var sampleKey, orig string
	for k, v := range cat {
		sampleKey, orig = k, v
		break
	}
	if sampleKey == "" {
		t.Fatal("expected non-empty catalog")
	}
	cat[sampleKey] = "CORRUPTED"
	if got := T("en", sampleKey); got != orig {
		t.Fatalf("Catalog mutation leaked for %q: got %q, want %q", sampleKey, got, orig)
	}

	// Missing key returns key verbatim.
	if got := T("zh-CN", "nonexistent.key.xyz"); got != "nonexistent.key.xyz" {
		t.Fatalf("missing key = %q, want key verbatim", got)
	}
}

func TestConcurrentTranslationLookups(t *testing.T) {
	var wg sync.WaitGroup
	langs := []string{"en", "zh-CN", "zh-TW", "ja"}
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				lang := langs[(id+j)%len(langs)]
				_ = T(lang, "app.name")
				_ = Catalog(lang)
			}
		}(i)
	}
	wg.Wait()
}

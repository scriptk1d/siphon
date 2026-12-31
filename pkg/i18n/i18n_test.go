// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package i18n

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var fmtVerbRe = regexp.MustCompile(`%(\.\d+)?[dsqfv%]`)

func extractFormatVerbs(s string) []string {
	raw := fmtVerbRe.FindAllString(s, -1)
	var verbs []string
	for _, v := range raw {
		if v == "%%" {
			continue
		}
		verbs = append(verbs, v)
	}
	return verbs
}

func TestAllLocalesHaveParityAndNoMissingKeys(t *testing.T) {
	ensureLoaded()
	langs := SupportedLanguages()
	if len(langs) != 4 {
		t.Fatalf("expected 4 supported languages, got %d", len(langs))
	}

	rawEN, err := localesFS.ReadFile("locales/en.json")
	if err != nil {
		t.Fatalf("read en.json: %v", err)
	}
	var enMap map[string]string
	if err := json.Unmarshal(rawEN, &enMap); err != nil {
		t.Fatalf("unmarshal en.json: %v", err)
	}
	if len(enMap) < 300 {
		t.Fatalf("expected comprehensive locale catalog, got %d keys", len(enMap))
	}

	for _, code := range canonicalOrder {
		raw, err := localesFS.ReadFile("locales/" + code + ".json")
		if err != nil {
			t.Fatalf("read %s.json: %v", code, err)
		}
		var m map[string]string
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatalf("unmarshal %s.json: %v", code, err)
		}
		for k, enVal := range enMap {
			v, ok := m[k]
			if !ok || v == "" {
				t.Errorf("locale %s missing or empty key %q", code, k)
				continue
			}
			enVerbs := extractFormatVerbs(enVal)
			locVerbs := extractFormatVerbs(v)
			if strings.Join(enVerbs, ",") != strings.Join(locVerbs, ",") {
				t.Errorf("locale %s key %q format verbs mismatch: en=%v, %s=%v", code, k, enVerbs, code, locVerbs)
			}
		}
		for k := range m {
			if _, ok := enMap[k]; !ok {
				t.Errorf("locale %s has extra key %q not in en.json", code, k)
			}
		}
	}
}

func TestAllReferencedUIKeysExistInCatalog(t *testing.T) {
	enMap := Catalog(LangEN)
	keyCallRe := regexp.MustCompile(`\b(?:T|TPeek)\("([a-z0-9._-]+)"|\bi18n\.T\([^,]+,\s*"([a-z0-9._-]+)"`)

	dirs := []string{
		filepath.Join("..", "workbench"),
		filepath.Join("..", "..", "cmd", "siphon"),
	}
	checked := 0
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("readdir %s: %v", dir, err)
		}
		for _, ent := range entries {
			if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".go") || strings.HasSuffix(ent.Name(), "_test.go") {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(dir, ent.Name()))
			if err != nil {
				t.Fatalf("read %s: %v", ent.Name(), err)
			}
			matches := keyCallRe.FindAllStringSubmatch(string(raw), -1)
			for _, m := range matches {
				key := m[1]
				if key == "" {
					key = m[2]
				}
				if key == "" {
					continue
				}
				checked++
				if _, ok := enMap[key]; !ok {
					t.Errorf("%s references undefined i18n key %q", ent.Name(), key)
				}
			}
		}
	}
	if checked < 100 {
		t.Fatalf("expected at least 100 i18n key references across GUI, found %d", checked)
	}
}

func TestNormalizeAndFormat(t *testing.T) {
	cases := map[string]string{
		"en_US.UTF-8": LangEN,
		"zh_CN.UTF-8": LangZHCN,
		"zh-Hans":     LangZHCN,
		"zh_TW.UTF-8": LangZHTW,
		"zh_HK":       LangZHTW,
		"ja_JP.UTF-8": LangJA,
		"fr_FR.UTF-8": LangEN,
		"":            LangEN,
	}
	for in, want := range cases {
		if got := NormalizeLang(in); got != want {
			t.Errorf("NormalizeLang(%q) = %q, want %q", in, got, want)
		}
	}
	if got := T(LangEN, "nav.tasks"); got == "" || got == "nav.tasks" {
		t.Fatalf("expected translated nav.tasks, got %q", got)
	}
	if got := T(LangZHCN, "nav.tasks"); got == T(LangEN, "nav.tasks") {
		t.Fatalf("expected zh-CN translation to differ from English, got %q", got)
	}
}

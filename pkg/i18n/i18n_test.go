// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package i18n

import (
	"encoding/json"
	"testing"
)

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
	if len(enMap) < 40 {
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
		for k := range enMap {
			if v, ok := m[k]; !ok || v == "" {
				t.Errorf("locale %s missing or empty key %q", code, k)
			}
		}
		for k := range m {
			if _, ok := enMap[k]; !ok {
				t.Errorf("locale %s has extra key %q not in en.json", code, k)
			}
		}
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

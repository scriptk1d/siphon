// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package i18n

import (
	"embed"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
)

//go:embed locales/*.json
var localesFS embed.FS

// Supported canonical language codes in display order.
const (
	LangEN   = "en"
	LangZHCN = "zh-CN"
	LangZHTW = "zh-TW"
	LangJA   = "ja"
)

var canonicalOrder = []string{LangEN, LangZHCN, LangZHTW, LangJA}

// LangInfo describes an available UI language loaded from embedded locale metadata.
type LangInfo struct {
	Code        string
	NativeName  string
	EnglishName string
}

type localeBundle struct {
	Meta    LangInfo
	Strings map[string]string
}

var (
	loadOnce sync.Once
	catalog  map[string]localeBundle
)

func ensureLoaded() {
	loadOnce.Do(func() {
		catalog = make(map[string]localeBundle, len(canonicalOrder))
		for _, code := range canonicalOrder {
			raw, err := localesFS.ReadFile("locales/" + code + ".json")
			if err != nil {
				continue
			}
			var flat map[string]string
			if err := json.Unmarshal(raw, &flat); err != nil {
				continue
			}
			meta := LangInfo{
				Code:        code,
				NativeName:  flat["_meta.native_name"],
				EnglishName: flat["_meta.english_name"],
			}
			if meta.NativeName == "" {
				meta.NativeName = code
			}
			if meta.EnglishName == "" {
				meta.EnglishName = code
			}
			catalog[code] = localeBundle{Meta: meta, Strings: flat}
		}
	})
}

// NormalizeLang normalizes locale identifiers (e.g. "zh_CN.UTF-8", "ja_JP") to a supported language code.
func NormalizeLang(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return LangEN
	}
	if idx := strings.IndexAny(s, ".@"); idx >= 0 {
		s = s[:idx]
	}
	lower := strings.ToLower(strings.ReplaceAll(s, "_", "-"))
	switch {
	case lower == "zh-tw" || lower == "zh-hk" || lower == "zh-mo" || strings.Contains(lower, "hant"):
		return LangZHTW
	case strings.HasPrefix(lower, "zh"):
		return LangZHCN
	case strings.HasPrefix(lower, "ja"):
		return LangJA
	default:
		return LangEN
	}
}

// DetectSystemLang inspects standard OS locale environment variables and returns a supported language code.
func DetectSystemLang() string {
	for _, env := range []string{"SIPHON_LANG", "LC_ALL", "LC_MESSAGES", "LANG", "LANGUAGE"} {
		v := strings.TrimSpace(os.Getenv(env))
		if v == "" || strings.EqualFold(v, "C") || strings.EqualFold(v, "POSIX") {
			continue
		}
		if idx := strings.IndexByte(v, ':'); idx >= 0 {
			v = v[:idx]
		}
		return NormalizeLang(v)
	}
	return LangEN
}

// SupportedLanguages returns metadata for every embedded UI language in canonical display order.
func SupportedLanguages() []LangInfo {
	ensureLoaded()
	out := make([]LangInfo, 0, len(canonicalOrder))
	for _, code := range canonicalOrder {
		if b, ok := catalog[code]; ok {
			out = append(out, b.Meta)
		}
	}
	return out
}

// Catalog returns a shallow copy of the translation map for lang.
func Catalog(lang string) map[string]string {
	ensureLoaded()
	norm := NormalizeLang(lang)
	b, ok := catalog[norm]
	if !ok {
		b = catalog[LangEN]
	}
	out := make(map[string]string, len(b.Strings))
	for k, v := range b.Strings {
		out[k] = v
	}
	return out
}

// NativeName returns the localized display name for code (e.g. "English", etc.).
func NativeName(code string) string {
	ensureLoaded()
	norm := NormalizeLang(code)
	if b, ok := catalog[norm]; ok {
		return b.Meta.NativeName
	}
	return norm
}

// T resolves key for lang, falling back to English and then the key itself.
// Optional args format the resolved string via fmt.Sprintf.
func T(lang, key string, args ...any) string {
	ensureLoaded()
	norm := NormalizeLang(lang)
	val := ""
	if b, ok := catalog[norm]; ok {
		val = b.Strings[key]
	}
	if val == "" {
		if en, ok := catalog[LangEN]; ok {
			val = en.Strings[key]
		}
	}
	if val == "" {
		val = key
	}
	if len(args) > 0 {
		return fmt.Sprintf(val, args...)
	}
	return val
}

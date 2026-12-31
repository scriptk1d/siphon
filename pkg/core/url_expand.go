// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package core

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// MaxPatternExpansionPerLine bounds numeric range expansion to prevent accidental thousands-link floods.
const MaxPatternExpansionPerLine = 200

var rangeBracketPattern = regexp.MustCompile(`\[(\d{1,6})-(\d{1,6})(?::(\d{1,4}))?\]`)

// ExpandURLPatterns splits multi-line input and expands numeric bracket ranges such as
// `https://cdn.example.com/archive-part-[01-05].zip` or `https://img.example.com/[1-10:2].png`.
// Bracket expressions inside IPv6 host literals (e.g. `http://[::1]:8080/file`) are untouched
// because the regex only matches `[start-end]` decimal ranges.
func ExpandURLPatterns(raw string) []string {
	lines := strings.Split(raw, "\n")
	var out []string
	seen := make(map[string]struct{})
	for _, line := range lines {
		u := strings.TrimSpace(line)
		if u == "" || strings.HasPrefix(u, "#") {
			continue
		}
		for _, expanded := range expandSingleLine(u) {
			if _, dup := seen[expanded]; dup {
				continue
			}
			seen[expanded] = struct{}{}
			out = append(out, expanded)
		}
	}
	return out
}

func expandSingleLine(u string) []string {
	loc := rangeBracketPattern.FindStringSubmatchIndex(u)
	if loc == nil {
		return []string{u}
	}
	startStr := u[loc[2]:loc[3]]
	endStr := u[loc[4]:loc[5]]
	step := 1
	if loc[6] >= 0 && loc[7] >= 0 {
		if st, err := strconv.Atoi(u[loc[6]:loc[7]]); err == nil && st > 0 {
			step = st
		}
	}

	startVal, err1 := strconv.Atoi(startStr)
	endVal, err2 := strconv.Atoi(endStr)
	if err1 != nil || err2 != nil || endVal < startVal {
		return []string{u}
	}
	count := (endVal-startVal)/step + 1
	if count <= 0 || count > MaxPatternExpansionPerLine {
		return []string{u}
	}

	padWidth := 0
	if len(startStr) > 1 && strings.HasPrefix(startStr, "0") {
		padWidth = len(startStr)
	} else if len(endStr) > 1 && strings.HasPrefix(endStr, "0") {
		padWidth = len(endStr)
	}

	prefix := u[:loc[0]]
	suffix := u[loc[1]:]
	results := make([]string, 0, count)
	for v := startVal; v <= endVal; v += step {
		var num string
		if padWidth > 0 {
			num = fmt.Sprintf("%0*d", padWidth, v)
		} else {
			num = strconv.Itoa(v)
		}
		results = append(results, prefix+num+suffix)
	}
	return results
}

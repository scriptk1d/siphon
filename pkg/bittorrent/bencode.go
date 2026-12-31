// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package bittorrent

import (
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/scriptk1d/siphon/pkg/core"
)

const maxBencodeDepth = 64

// TorrentFileEntry describes one selectable file inside a single- or multi-file torrent.
type TorrentFileEntry struct {
	Index    int    `json:"index"`
	Path     string `json:"path"`
	Length   int64  `json:"length"`
	Selected bool   `json:"selected"`
}

// MetainfoSummary holds parsed metadata for either a .torrent file or a Magnet v1/v2 URI.
type MetainfoSummary struct {
	SourceURI   string             `json:"source_uri,omitempty"`
	Name        string             `json:"name"`
	InfoHashV1  string             `json:"info_hash_v1,omitempty"`
	InfoHashV2  string             `json:"info_hash_v2,omitempty"`
	PieceLength int64              `json:"piece_length"`
	PieceCount  int                `json:"piece_count"`
	TotalBytes  int64              `json:"total_bytes"`
	Trackers    []string           `json:"trackers"`
	WebSeeds    []string           `json:"web_seeds"`
	Files       []TorrentFileEntry `json:"files"`
	PieceSHA1   [][20]byte         `json:"-"`
}

// parseBencodeInt parses an ASCII signed base-10 integer directly from []byte with zero heap allocations.
func parseBencodeInt(b []byte) (int64, error) {
	if len(b) == 0 {
		return 0, errors.New("bencode: empty integer")
	}
	neg := false
	idx := 0
	if b[0] == '-' {
		neg = true
		idx = 1
		if len(b) == 1 || b[1] == '0' {
			return 0, errors.New("bencode: invalid negative zero or bare minus")
		}
	} else if len(b) > 1 && b[0] == '0' {
		return 0, errors.New("bencode: leading zero in integer")
	}
	var val uint64
	for ; idx < len(b); idx++ {
		c := b[idx]
		if c < '0' || c > '9' {
			return 0, errors.New("bencode: non-digit in integer")
		}
		next := val*10 + uint64(c-'0')
		if next < val {
			return 0, errors.New("bencode: integer overflow")
		}
		val = next
	}
	if neg {
		if val > 9223372036854775808 {
			return 0, errors.New("bencode: negative integer overflow")
		}
		return -int64(val), nil
	}
	if val > 9223372036854775807 {
		return 0, errors.New("bencode: integer overflow")
	}
	return int64(val), nil
}

// DecodeBencode parses a bencoded byte slice into Go primitives (int64, string, []any, map[string]any).
func DecodeBencode(data []byte) (any, error) {
	val, _, _, _, err := decodeAt(data, 0, 0, false)
	return val, err
}

func decodeAt(data []byte, pos int, depth int, captureTopInfo bool) (val any, nextPos int, infoStart int, infoEnd int, err error) {
	if depth > maxBencodeDepth {
		return nil, pos, 0, 0, errors.New("bencode: maximum nesting depth exceeded")
	}
	if pos >= len(data) {
		return nil, pos, 0, 0, errors.New("bencode: unexpected EOF")
	}
	switch data[pos] {
	case 'i':
		end := bytes.IndexByte(data[pos+1:], 'e')
		if end < 0 {
			return nil, pos, 0, 0, errors.New("bencode: unterminated integer")
		}
		n, pErr := parseBencodeInt(data[pos+1 : pos+1+end])
		if pErr != nil {
			return nil, pos, 0, 0, pErr
		}
		return n, pos + 1 + end + 1, 0, 0, nil
	case 'l':
		cur := pos + 1
		list := make([]any, 0, 4)
		for cur < len(data) && data[cur] != 'e' {
			item, next, _, _, dErr := decodeAt(data, cur, depth+1, false)
			if dErr != nil {
				return nil, cur, 0, 0, dErr
			}
			list = append(list, item)
			cur = next
		}
		if cur >= len(data) {
			return nil, cur, 0, 0, errors.New("bencode: unterminated list")
		}
		return list, cur + 1, 0, 0, nil
	case 'd':
		cur := pos + 1
		dict := make(map[string]any, 8)
		for cur < len(data) && data[cur] != 'e' {
			kBytes, next, sErr := decodeByteSliceAt(data, cur)
			if sErr != nil {
				return nil, cur, 0, 0, sErr
			}
			kStr := string(kBytes)
			valStart := next
			vRaw, next2, _, _, dErr := decodeAt(data, next, depth+1, false)
			if dErr != nil {
				return nil, next, 0, 0, dErr
			}
			if captureTopInfo && depth == 0 && kStr == "info" {
				infoStart = valStart
				infoEnd = next2
			}
			dict[kStr] = vRaw
			cur = next2
		}
		if cur >= len(data) {
			return nil, cur, 0, 0, errors.New("bencode: unterminated dict")
		}
		return dict, cur + 1, infoStart, infoEnd, nil
	default:
		bSlice, next, sErr := decodeByteSliceAt(data, pos)
		if sErr != nil {
			return nil, pos, 0, 0, sErr
		}
		return string(bSlice), next, 0, 0, nil
	}
}

func decodeByteSliceAt(data []byte, pos int) ([]byte, int, error) {
	if pos >= len(data) || data[pos] < '0' || data[pos] > '9' {
		return nil, pos, fmt.Errorf("bencode: invalid string token at %d", pos)
	}
	colon := bytes.IndexByte(data[pos:], ':')
	if colon <= 0 {
		return nil, pos, errors.New("bencode: missing string length colon")
	}
	n64, err := parseBencodeInt(data[pos : pos+colon])
	if err != nil || n64 < 0 || n64 > int64(len(data)) {
		return nil, pos, errors.New("bencode: invalid string length")
	}
	strLen := int(n64)
	start := pos + colon + 1
	if start+strLen > len(data) {
		return nil, pos, errors.New("bencode: string exceeds buffer")
	}
	return data[start : start+strLen], start + strLen, nil
}

// EncodeBencode serializes Go primitives (int/int64, string/[]byte, []any, map[string]any) into canonical bencode.
func EncodeBencode(v any) ([]byte, error) {
	buf := make([]byte, 0, 256)
	out, err := appendBencode(buf, v)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func appendBencode(dst []byte, v any) ([]byte, error) {
	switch val := v.(type) {
	case int:
		dst = append(dst, 'i')
		dst = strconv.AppendInt(dst, int64(val), 10)
		dst = append(dst, 'e')
		return dst, nil
	case int64:
		dst = append(dst, 'i')
		dst = strconv.AppendInt(dst, val, 10)
		dst = append(dst, 'e')
		return dst, nil
	case string:
		dst = strconv.AppendInt(dst, int64(len(val)), 10)
		dst = append(dst, ':')
		dst = append(dst, val...)
		return dst, nil
	case []byte:
		dst = strconv.AppendInt(dst, int64(len(val)), 10)
		dst = append(dst, ':')
		dst = append(dst, val...)
		return dst, nil
	case []any:
		dst = append(dst, 'l')
		for _, item := range val {
			var err error
			dst, err = appendBencode(dst, item)
			if err != nil {
				return nil, err
			}
		}
		dst = append(dst, 'e')
		return dst, nil
	case map[string]any:
		dst = append(dst, 'd')
		keys := make([]string, 0, len(val))
		for k := range val {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			dst = strconv.AppendInt(dst, int64(len(k)), 10)
			dst = append(dst, ':')
			dst = append(dst, k...)
			var err error
			dst, err = appendBencode(dst, val[k])
			if err != nil {
				return nil, err
			}
		}
		dst = append(dst, 'e')
		return dst, nil
	default:
		return nil, fmt.Errorf("bencode: unsupported type %T", v)
	}
}

// InspectTorrentBytes parses a .torrent metainfo buffer and hashes the exact raw info span in single-pass zero-reencode fashion.
func InspectTorrentBytes(raw []byte) (MetainfoSummary, error) {
	rootAny, _, infoStart, infoEnd, err := decodeAt(raw, 0, 0, true)
	if err != nil {
		return MetainfoSummary{}, err
	}
	root, ok := rootAny.(map[string]any)
	if !ok {
		return MetainfoSummary{}, errors.New("bittorrent: root metainfo is not a dictionary")
	}
	infoMap, ok := root["info"].(map[string]any)
	if !ok || infoEnd <= infoStart || infoEnd > len(raw) {
		return MetainfoSummary{}, errors.New("bittorrent: missing info dictionary")
	}
	infoRaw := raw[infoStart:infoEnd]

	s1 := sha1.Sum(infoRaw)
	s2 := sha256.Sum256(infoRaw)
	safeName := core.SanitizeFileName(strField(infoMap, "name"), "torrent-bundle")
	meta := MetainfoSummary{
		Name:       safeName,
		InfoHashV1: hex.EncodeToString(s1[:]),
		InfoHashV2: hex.EncodeToString(s2[:]),
	}
	if pl, ok := infoMap["piece length"].(int64); ok && pl > 0 {
		meta.PieceLength = pl
	}
	if piecesRaw, ok := infoMap["pieces"].(string); ok && len(piecesRaw)%20 == 0 {
		meta.PieceCount = len(piecesRaw) / 20
		meta.PieceSHA1 = make([][20]byte, meta.PieceCount)
		for i := 0; i < meta.PieceCount; i++ {
			copy(meta.PieceSHA1[i][:], piecesRaw[i*20:(i+1)*20])
		}
	}

	if ann := strField(root, "announce"); ann != "" {
		meta.Trackers = append(meta.Trackers, ann)
	}
	if tiers, ok := root["announce-list"].([]any); ok {
		for _, tier := range tiers {
			if list, ok := tier.([]any); ok {
				for _, tr := range list {
					if trStr, ok := tr.(string); ok && trStr != "" && !containsStr(meta.Trackers, trStr) {
						meta.Trackers = append(meta.Trackers, trStr)
					}
				}
			}
		}
	}
	switch ul := root["url-list"].(type) {
	case string:
		if ul != "" {
			meta.WebSeeds = append(meta.WebSeeds, ul)
		}
	case []any:
		for _, item := range ul {
			if s, ok := item.(string); ok && s != "" {
				meta.WebSeeds = append(meta.WebSeeds, s)
			}
		}
	}

	if length, ok := infoMap["length"].(int64); ok && length >= 0 {
		meta.TotalBytes = length
		meta.Files = []TorrentFileEntry{{
			Index:    0,
			Path:     meta.Name,
			Length:   length,
			Selected: true,
		}}
	} else if filesList, ok := infoMap["files"].([]any); ok {
		meta.Files = make([]TorrentFileEntry, 0, len(filesList))
		for idx, item := range filesList {
			fMap, ok := item.(map[string]any)
			if !ok {
				continue
			}
			fLen, _ := fMap["length"].(int64)
			if fLen < 0 {
				return MetainfoSummary{}, errors.New("bittorrent: negative file length in metainfo")
			}
			pList, _ := fMap["path"].([]any)
			if len(pList) == 0 {
				return MetainfoSummary{}, errors.New("bittorrent: empty file path in metainfo")
			}
			parts := make([]string, 0, len(pList))
			for _, seg := range pList {
				ps, _ := seg.(string)
				trimmed := strings.TrimSpace(ps)
				if trimmed == "" || trimmed == "." || trimmed == ".." || strings.ContainsAny(trimmed, `/\`) {
					return MetainfoSummary{}, fmt.Errorf("bittorrent: unsafe path component %q in metainfo", ps)
				}
				parts = append(parts, core.SanitizeFileName(trimmed, "part"))
			}
			relPath := strings.Join(parts, "/")
			meta.TotalBytes += fLen
			meta.Files = append(meta.Files, TorrentFileEntry{
				Index:    idx,
				Path:     relPath,
				Length:   fLen,
				Selected: true,
			})
		}
	}
	return meta, nil
}

// ParseMagnetURI extracts v1 (btih) and v2 (btmh) info-hashes, display name, trackers, and WebSeeds.
func ParseMagnetURI(raw string) (MetainfoSummary, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.EqualFold(u.Scheme, "magnet") {
		return MetainfoSummary{}, errors.New("bittorrent: invalid magnet URI")
	}
	q := u.Query()
	var meta MetainfoSummary
	for _, xt := range q["xt"] {
		low := strings.ToLower(strings.TrimSpace(xt))
		if strings.HasPrefix(low, "urn:btih:") {
			h := strings.TrimPrefix(low, "urn:btih:")
			if len(h) == 40 || len(h) == 32 {
				meta.InfoHashV1 = h
			}
		} else if strings.HasPrefix(low, "urn:btmh:1220") {
			h := strings.TrimPrefix(low, "urn:btmh:1220")
			if len(h) == 64 {
				meta.InfoHashV2 = h
			}
		}
	}
	if meta.InfoHashV1 == "" && meta.InfoHashV2 == "" {
		return MetainfoSummary{}, errors.New("bittorrent: magnet URI missing valid urn:btih or urn:btmh hash")
	}
	rawDN := q.Get("dn")
	if rawDN != "" {
		meta.Name = core.SanitizeFileName(rawDN, "")
	}
	if meta.Name == "" {
		if meta.InfoHashV1 != "" {
			meta.Name = "magnet-" + meta.InfoHashV1[:min(12, len(meta.InfoHashV1))]
		} else {
			meta.Name = "magnet-v2-" + meta.InfoHashV2[:min(12, len(meta.InfoHashV2))]
		}
	}
	if xl := q.Get("xl"); xl != "" {
		if n, pErr := strconv.ParseInt(xl, 10, 64); pErr == nil && n >= 0 {
			meta.TotalBytes = n
		}
	}
	for _, tr := range q["tr"] {
		if tr != "" && !containsStr(meta.Trackers, tr) {
			meta.Trackers = append(meta.Trackers, tr)
		}
	}
	for _, ws := range q["ws"] {
		if ws != "" && !containsStr(meta.WebSeeds, ws) {
			meta.WebSeeds = append(meta.WebSeeds, ws)
		}
	}
	if meta.TotalBytes > 0 {
		meta.Files = []TorrentFileEntry{{
			Index:    0,
			Path:     meta.Name,
			Length:   meta.TotalBytes,
			Selected: true,
		}}
	}
	return meta, nil
}

func strField(m map[string]any, k string) string {
	s, _ := m[k].(string)
	return s
}

func containsStr(list []string, target string) bool {
	for _, item := range list {
		if item == target {
			return true
		}
	}
	return false
}

// DecodeInfoHashV1 converts a 40-char hex or 32-char base32 BTv1 info-hash string into raw 20 bytes.
func DecodeInfoHashV1(hash string) ([20]byte, error) {
	var out [20]byte
	h := strings.TrimSpace(hash)
	switch len(h) {
	case 40:
		b, err := hex.DecodeString(h)
		if err != nil || len(b) != 20 {
			return out, errors.New("bittorrent: invalid hex info-hash")
		}
		copy(out[:], b)
		return out, nil
	case 32:
		b, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(h))
		if err != nil || len(b) != 20 {
			return out, errors.New("bittorrent: invalid base32 info-hash")
		}
		copy(out[:], b)
		return out, nil
	default:
		return out, fmt.Errorf("bittorrent: unsupported info-hash length %d", len(h))
	}
}

// InspectInfoBytes parses a raw bencoded info dictionary (such as one fetched via BEP-9 ut_metadata)
// into a complete MetainfoSummary with exact SHA-1/SHA-256 info-hashes, files, and piece hashes.
func InspectInfoBytes(infoRaw []byte) (MetainfoSummary, error) {
	val, _, _, _, err := decodeAt(infoRaw, 0, 0, false)
	if err != nil {
		return MetainfoSummary{}, err
	}
	infoMap, ok := val.(map[string]any)
	if !ok {
		return MetainfoSummary{}, errors.New("bittorrent: metadata payload is not a dictionary")
	}
	s1 := sha1.Sum(infoRaw)
	s2 := sha256.Sum256(infoRaw)
	safeName := core.SanitizeFileName(strField(infoMap, "name"), "torrent-bundle")
	meta := MetainfoSummary{
		Name:       safeName,
		InfoHashV1: hex.EncodeToString(s1[:]),
		InfoHashV2: hex.EncodeToString(s2[:]),
	}
	if pl, ok := infoMap["piece length"].(int64); ok && pl > 0 {
		meta.PieceLength = pl
	}
	if piecesRaw, ok := infoMap["pieces"].(string); ok && len(piecesRaw)%20 == 0 {
		meta.PieceCount = len(piecesRaw) / 20
		meta.PieceSHA1 = make([][20]byte, meta.PieceCount)
		for i := 0; i < meta.PieceCount; i++ {
			copy(meta.PieceSHA1[i][:], piecesRaw[i*20:(i+1)*20])
		}
	}
	if length, ok := infoMap["length"].(int64); ok && length >= 0 {
		meta.TotalBytes = length
		meta.Files = []TorrentFileEntry{{
			Index:    0,
			Path:     meta.Name,
			Length:   length,
			Selected: true,
		}}
	} else if filesList, ok := infoMap["files"].([]any); ok {
		meta.Files = make([]TorrentFileEntry, 0, len(filesList))
		for idx, item := range filesList {
			fMap, ok := item.(map[string]any)
			if !ok {
				continue
			}
			fLen, _ := fMap["length"].(int64)
			if fLen < 0 {
				return MetainfoSummary{}, errors.New("bittorrent: negative file length in metainfo")
			}
			pList, _ := fMap["path"].([]any)
			if len(pList) == 0 {
				return MetainfoSummary{}, errors.New("bittorrent: empty file path in metainfo")
			}
			parts := make([]string, 0, len(pList))
			for _, seg := range pList {
				ps, _ := seg.(string)
				trimmed := strings.TrimSpace(ps)
				if trimmed == "" || trimmed == "." || trimmed == ".." || strings.ContainsAny(trimmed, `/\`) {
					return MetainfoSummary{}, fmt.Errorf("bittorrent: unsafe path component %q in metainfo", ps)
				}
				parts = append(parts, core.SanitizeFileName(trimmed, "part"))
			}
			meta.TotalBytes += fLen
			meta.Files = append(meta.Files, TorrentFileEntry{
				Index:    idx,
				Path:     strings.Join(parts, "/"),
				Length:   fLen,
				Selected: true,
			})
		}
	}
	return meta, nil
}

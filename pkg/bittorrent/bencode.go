// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package bittorrent

import (
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// TorrentFileEntry describes one selectable file inside a single- or multi-file torrent.
type TorrentFileEntry struct {
	Index    int    `json:"index"`
	Path     string `json:"path"`
	Length   int64  `json:"length"`
	Selected bool   `json:"selected"`
}

// MetainfoSummary holds parsed metadata for either a .torrent file or a Magnet v1/v2 URI.
type MetainfoSummary struct {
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

// DecodeBencode parses a bencoded byte slice into Go primitives (int64, string, []any, map[string]any).
func DecodeBencode(data []byte) (any, error) {
	val, _, err := decodeAt(data, 0)
	return val, err
}

func decodeAt(data []byte, pos int) (any, int, error) {
	if pos >= len(data) {
		return nil, pos, errors.New("bencode: unexpected EOF")
	}
	switch data[pos] {
	case 'i':
		end := bytes.IndexByte(data[pos:], 'e')
		if end < 0 {
			return nil, pos, errors.New("bencode: unterminated integer")
		}
		n, err := strconv.ParseInt(string(data[pos+1:pos+end]), 10, 64)
		if err != nil {
			return nil, pos, err
		}
		return n, pos + end + 1, nil
	case 'l':
		cur := pos + 1
		var list []any
		for cur < len(data) && data[cur] != 'e' {
			item, next, err := decodeAt(data, cur)
			if err != nil {
				return nil, cur, err
			}
			list = append(list, item)
			cur = next
		}
		if cur >= len(data) {
			return nil, cur, errors.New("bencode: unterminated list")
		}
		return list, cur + 1, nil
	case 'd':
		cur := pos + 1
		dict := make(map[string]any)
		for cur < len(data) && data[cur] != 'e' {
			kRaw, next, err := decodeAt(data, cur)
			if err != nil {
				return nil, cur, err
			}
			kStr, ok := kRaw.(string)
			if !ok {
				return nil, cur, errors.New("bencode: dictionary key must be byte string")
			}
			vRaw, next2, err := decodeAt(data, next)
			if err != nil {
				return nil, next, err
			}
			dict[kStr] = vRaw
			cur = next2
		}
		if cur >= len(data) {
			return nil, cur, errors.New("bencode: unterminated dict")
		}
		return dict, cur + 1, nil
	default:
		if data[pos] < '0' || data[pos] > '9' {
			return nil, pos, fmt.Errorf("bencode: invalid token %q at %d", data[pos], pos)
		}
		colon := bytes.IndexByte(data[pos:], ':')
		if colon < 0 {
			return nil, pos, errors.New("bencode: missing string length colon")
		}
		strLen, err := strconv.Atoi(string(data[pos : pos+colon]))
		if err != nil || strLen < 0 {
			return nil, pos, errors.New("bencode: invalid string length")
		}
		start := pos + colon + 1
		if start+strLen > len(data) {
			return nil, pos, errors.New("bencode: string exceeds buffer")
		}
		return string(data[start : start+strLen]), start + strLen, nil
	}
}

// EncodeBencode serializes Go primitives (int/int64, string/[]byte, []any, map[string]any) into canonical bencode.
func EncodeBencode(v any) ([]byte, error) {
	var buf bytes.Buffer
	if err := encodeTo(&buf, v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func encodeTo(buf *bytes.Buffer, v any) error {
	switch val := v.(type) {
	case int:
		fmt.Fprintf(buf, "i%de", val)
	case int64:
		fmt.Fprintf(buf, "i%de", val)
	case string:
		fmt.Fprintf(buf, "%d:%s", len(val), val)
	case []byte:
		fmt.Fprintf(buf, "%d:", len(val))
		buf.Write(val)
	case []any:
		buf.WriteByte('l')
		for _, item := range val {
			if err := encodeTo(buf, item); err != nil {
				return err
			}
		}
		buf.WriteByte('e')
	case map[string]any:
		buf.WriteByte('d')
		keys := make([]string, 0, len(val))
		for k := range val {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(buf, "%d:%s", len(k), k)
			if err := encodeTo(buf, val[k]); err != nil {
				return err
			}
		}
		buf.WriteByte('e')
	default:
		return fmt.Errorf("bencode: unsupported type %T", v)
	}
	return nil
}

// InspectTorrentBytes parses a .torrent metainfo buffer and computes canonical v1/v2 info-hashes.
func InspectTorrentBytes(raw []byte) (MetainfoSummary, error) {
	rootAny, err := DecodeBencode(raw)
	if err != nil {
		return MetainfoSummary{}, err
	}
	root, ok := rootAny.(map[string]any)
	if !ok {
		return MetainfoSummary{}, errors.New("bittorrent: root metainfo is not a dictionary")
	}
	infoMap, ok := root["info"].(map[string]any)
	if !ok {
		return MetainfoSummary{}, errors.New("bittorrent: missing info dictionary")
	}
	infoRaw, err := EncodeBencode(infoMap)
	if err != nil {
		return MetainfoSummary{}, err
	}

	s1 := sha1.Sum(infoRaw)
	s2 := sha256.Sum256(infoRaw)
	meta := MetainfoSummary{
		Name:       strField(infoMap, "name"),
		InfoHashV1: hex.EncodeToString(s1[:]),
		InfoHashV2: hex.EncodeToString(s2[:]),
	}
	if pl, ok := infoMap["piece length"].(int64); ok {
		meta.PieceLength = pl
	}
	if piecesRaw, ok := infoMap["pieces"].(string); ok && len(piecesRaw)%20 == 0 {
		meta.PieceCount = len(piecesRaw) / 20
		for i := 0; i < meta.PieceCount; i++ {
			var h [20]byte
			copy(h[:], piecesRaw[i*20:(i+1)*20])
			meta.PieceSHA1 = append(meta.PieceSHA1, h)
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
	// BEP-19 url-list (string or list of strings)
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

	if length, ok := infoMap["length"].(int64); ok {
		meta.TotalBytes = length
		meta.Files = []TorrentFileEntry{{
			Index:    0,
			Path:     meta.Name,
			Length:   length,
			Selected: true,
		}}
	} else if filesList, ok := infoMap["files"].([]any); ok {
		for idx, item := range filesList {
			fMap, ok := item.(map[string]any)
			if !ok {
				continue
			}
			fLen, _ := fMap["length"].(int64)
			var parts []string
			if pList, ok := fMap["path"].([]any); ok {
				for _, seg := range pList {
					if ps, ok := seg.(string); ok && ps != "" {
						parts = append(parts, filepath.Base(ps))
					}
				}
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
		low := strings.ToLower(xt)
		if strings.HasPrefix(low, "urn:btih:") {
			meta.InfoHashV1 = strings.TrimPrefix(low, "urn:btih:")
		} else if strings.HasPrefix(low, "urn:btmh:1220") {
			meta.InfoHashV2 = strings.TrimPrefix(low, "urn:btmh:1220")
		}
	}
	if meta.InfoHashV1 == "" && meta.InfoHashV2 == "" {
		return MetainfoSummary{}, errors.New("bittorrent: magnet URI missing urn:btih or urn:btmh topic")
	}
	meta.Name = q.Get("dn")
	if meta.Name == "" {
		if meta.InfoHashV1 != "" {
			meta.Name = "magnet-" + meta.InfoHashV1[:min(12, len(meta.InfoHashV1))]
		} else {
			meta.Name = "magnet-v2-" + meta.InfoHashV2[:min(12, len(meta.InfoHashV2))]
		}
	}
	if xl := q.Get("xl"); xl != "" {
		meta.TotalBytes, _ = strconv.ParseInt(xl, 10, 64)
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

// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package stream

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

const maxDASHSegments = 20000

type mpdRoot struct {
	XMLName                   xml.Name    `xml:"MPD"`
	Type                      string      `xml:"type,attr"`
	MediaPresentationDuration string      `xml:"mediaPresentationDuration,attr"`
	BaseURLs                  []string    `xml:"BaseURL"`
	Periods                   []mpdPeriod `xml:"Period"`
}

type mpdPeriod struct {
	Duration       string             `xml:"duration,attr"`
	BaseURLs       []string           `xml:"BaseURL"`
	AdaptationSets []mpdAdaptationSet `xml:"AdaptationSet"`
}

type mpdAdaptationSet struct {
	MimeType        string              `xml:"mimeType,attr"`
	ContentType     string              `xml:"contentType,attr"`
	BaseURLs        []string            `xml:"BaseURL"`
	SegmentTemplate *mpdSegmentTemplate `xml:"SegmentTemplate"`
	SegmentList     *mpdSegmentList     `xml:"SegmentList"`
	Representations []mpdRepresentation `xml:"Representation"`
}

type mpdRepresentation struct {
	ID              string              `xml:"id,attr"`
	Bandwidth       int64               `xml:"bandwidth,attr"`
	MimeType        string              `xml:"mimeType,attr"`
	BaseURLs        []string            `xml:"BaseURL"`
	SegmentTemplate *mpdSegmentTemplate `xml:"SegmentTemplate"`
	SegmentList     *mpdSegmentList     `xml:"SegmentList"`
}

type mpdSegmentTemplate struct {
	Media           string              `xml:"media,attr"`
	Initialization  string              `xml:"initialization,attr"`
	StartNumber     *int64              `xml:"startNumber,attr"`
	Timescale       int64               `xml:"timescale,attr"`
	Duration        int64               `xml:"duration,attr"`
	SegmentTimeline *mpdSegmentTimeline `xml:"SegmentTimeline"`
}

type mpdSegmentTimeline struct {
	Entries []mpdTimelineS `xml:"S"`
}

type mpdTimelineS struct {
	T *int64 `xml:"t,attr"`
	D int64  `xml:"d,attr"`
	R int64  `xml:"r,attr"`
}

type mpdSegmentList struct {
	Initialization *mpdURLHolder   `xml:"Initialization"`
	SegmentURLs    []mpdSegmentURL `xml:"SegmentURL"`
}

type mpdURLHolder struct {
	SourceURL string `xml:"sourceURL,attr"`
}

type mpdSegmentURL struct {
	Media string `xml:"media,attr"`
}

var dashTokenRe = regexp.MustCompile(`\$(RepresentationID|Number|Bandwidth|Time)(%0\d+d)?\$`)
var isoDurationRe = regexp.MustCompile(`^PT(?:(\d+)H)?(?:(\d+)M)?(?:(\d+(?:\.\d+)?)S)?$`)

// IsMPDPayload reports whether uri or raw response bytes represent an MPEG-DASH (.mpd) manifest.
func IsMPDPayload(uri string, raw []byte) bool {
	lower := strings.ToLower(strings.TrimSpace(uri))
	if idx := strings.IndexAny(lower, "?#"); idx >= 0 {
		lower = lower[:idx]
	}
	if strings.HasSuffix(lower, ".mpd") {
		return true
	}
	trimmed := bytes.TrimSpace(raw)
	return bytes.Contains(trimmed[:min(len(trimmed), 512)], []byte("<MPD"))
}

// ParseMPD parses an MPEG-DASH (.mpd) XML manifest, selects the highest-bandwidth video
// (or audio fallback) Representation, and expands its initialization + media segments.
func ParseMPD(baseURL string, body []byte) (segments []SegmentItem, defaultExt string, err error) {
	base, err := url.Parse(baseURL)
	if err != nil {
		return nil, "", err
	}
	var root mpdRoot
	if err := xml.Unmarshal(body, &root); err != nil {
		return nil, "", fmt.Errorf("stream: invalid DASH MPD XML: %w", err)
	}
	if len(root.Periods) == 0 {
		return nil, "", errors.New("stream: DASH MPD contains no Period")
	}

	rootBase := resolveBaseChain(base, root.BaseURLs)
	period := root.Periods[0]
	periodBase := resolveBaseChain(rootBase, period.BaseURLs)

	totalSec := parseISODurationSeconds(period.Duration)
	if totalSec <= 0 {
		totalSec = parseISODurationSeconds(root.MediaPresentationDuration)
	}

	type chosenRep struct {
		as       mpdAdaptationSet
		rep      mpdRepresentation
		repBase  *url.URL
		isVideo  bool
		mimeType string
	}
	var best *chosenRep

	for _, as := range period.AdaptationSets {
		asBase := resolveBaseChain(periodBase, as.BaseURLs)
		for _, rep := range as.Representations {
			mime := strings.ToLower(firstNonEmpty(rep.MimeType, as.MimeType))
			ctype := strings.ToLower(as.ContentType)
			isVideo := strings.HasPrefix(mime, "video/") || ctype == "video"
			isAudio := strings.HasPrefix(mime, "audio/") || ctype == "audio"
			if !isVideo && !isAudio && len(period.AdaptationSets) > 1 {
				continue
			}
			cand := &chosenRep{
				as:       as,
				rep:      rep,
				repBase:  resolveBaseChain(asBase, rep.BaseURLs),
				isVideo:  isVideo,
				mimeType: mime,
			}
			if best == nil {
				best = cand
				continue
			}
			if cand.isVideo && !best.isVideo {
				best = cand
				continue
			}
			if cand.isVideo == best.isVideo && cand.rep.Bandwidth > best.rep.Bandwidth {
				best = cand
			}
		}
	}
	if best == nil {
		return nil, "", errors.New("stream: DASH MPD contains no playable Representation")
	}

	defaultExt = ".mp4"
	if strings.Contains(best.mimeType, "webm") {
		defaultExt = ".webm"
	} else if !best.isVideo && strings.HasPrefix(best.mimeType, "audio/") {
		defaultExt = ".m4a"
	}

	// 1. SegmentTemplate ( Representation overrides AdaptationSet )
	tmpl := mergeSegmentTemplate(best.as.SegmentTemplate, best.rep.SegmentTemplate)
	if tmpl != nil && tmpl.Media != "" {
		var initURL string
		if tmpl.Initialization != "" {
			expandedInit := expandDASHTemplate(tmpl.Initialization, best.rep.ID, best.rep.Bandwidth, 0, 0)
			initURL = resolveRef(best.repBase, expandedInit)
		}
		startNum := int64(1)
		if tmpl.StartNumber != nil {
			startNum = *tmpl.StartNumber
		}

		if tmpl.SegmentTimeline != nil && len(tmpl.SegmentTimeline.Entries) > 0 {
			var curTime int64
			num := startNum
			for _, sEntry := range tmpl.SegmentTimeline.Entries {
				if sEntry.T != nil {
					curTime = *sEntry.T
				}
				repeats := sEntry.R
				if repeats < 0 {
					if sEntry.D > 0 && totalSec > 0 && tmpl.Timescale > 0 {
						remTicks := int64(totalSec*float64(tmpl.Timescale)) - curTime
						if remTicks > 0 {
							repeats = (remTicks+sEntry.D-1)/sEntry.D - 1
						}
					}
					if repeats < 0 {
						repeats = 0
					}
				}
				for r := int64(0); r <= repeats; r++ {
					if len(segments) >= maxDASHSegments {
						break
					}
					mediaRel := expandDASHTemplate(tmpl.Media, best.rep.ID, best.rep.Bandwidth, num, curTime)
					segments = append(segments, SegmentItem{
						Seq:     uint64(len(segments)),
						URI:     resolveRef(best.repBase, mediaRel),
						InitMap: initURL,
					})
					curTime += sEntry.D
					num++
				}
			}
			return segments, defaultExt, nil
		}

		timescale := max(int64(1), tmpl.Timescale)
		if tmpl.Duration > 0 && totalSec > 0 {
			segDurSec := float64(tmpl.Duration) / float64(timescale)
			count := int(math.Ceil(totalSec / segDurSec))
			count = min(max(count, 1), maxDASHSegments)
			for i := 0; i < count; i++ {
				num := startNum + int64(i)
				tVal := int64(i) * tmpl.Duration
				mediaRel := expandDASHTemplate(tmpl.Media, best.rep.ID, best.rep.Bandwidth, num, tVal)
				segments = append(segments, SegmentItem{
					Seq:     uint64(i),
					URI:     resolveRef(best.repBase, mediaRel),
					InitMap: initURL,
				})
			}
			return segments, defaultExt, nil
		}
	}

	// 2. SegmentList
	slist := best.rep.SegmentList
	if slist == nil {
		slist = best.as.SegmentList
	}
	if slist != nil && len(slist.SegmentURLs) > 0 {
		var initURL string
		if slist.Initialization != nil && slist.Initialization.SourceURL != "" {
			initURL = resolveRef(best.repBase, slist.Initialization.SourceURL)
		}
		for i, su := range slist.SegmentURLs {
			if i >= maxDASHSegments || strings.TrimSpace(su.Media) == "" {
				continue
			}
			segments = append(segments, SegmentItem{
				Seq:     uint64(i),
				URI:     resolveRef(best.repBase, su.Media),
				InitMap: initURL,
			})
		}
		return segments, defaultExt, nil
	}

	// 3. Single-file BaseURL representation
	if len(best.rep.BaseURLs) > 0 {
		segments = append(segments, SegmentItem{
			Seq: 0,
			URI: best.repBase.String(),
		})
		return segments, defaultExt, nil
	}

	return nil, "", errors.New("stream: unsupported or live-only DASH MPD without segment bounds")
}

func mergeSegmentTemplate(parent, child *mpdSegmentTemplate) *mpdSegmentTemplate {
	if parent == nil {
		return child
	}
	if child == nil {
		return parent
	}
	out := *parent
	if child.Media != "" {
		out.Media = child.Media
	}
	if child.Initialization != "" {
		out.Initialization = child.Initialization
	}
	if child.StartNumber != nil {
		out.StartNumber = child.StartNumber
	}
	if child.Timescale > 0 {
		out.Timescale = child.Timescale
	}
	if child.Duration > 0 {
		out.Duration = child.Duration
	}
	if child.SegmentTimeline != nil {
		out.SegmentTimeline = child.SegmentTimeline
	}
	return &out
}

func expandDASHTemplate(tmpl, repID string, bandwidth, number, timeVal int64) string {
	s := strings.ReplaceAll(tmpl, "$$", "\x00")
	s = dashTokenRe.ReplaceAllStringFunc(s, func(tok string) string {
		sub := dashTokenRe.FindStringSubmatch(tok)
		if len(sub) < 3 {
			return tok
		}
		name, fmtSpec := sub[1], sub[2]
		if name == "RepresentationID" {
			return repID
		}
		var val int64
		switch name {
		case "Number":
			val = number
		case "Bandwidth":
			val = bandwidth
		case "Time":
			val = timeVal
		}
		if fmtSpec != "" {
			return fmt.Sprintf(fmtSpec, val)
		}
		return strconv.FormatInt(val, 10)
	})
	return strings.ReplaceAll(s, "\x00", "$")
}

func parseISODurationSeconds(raw string) float64 {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0
	}
	m := isoDurationRe.FindStringSubmatch(s)
	if m == nil {
		return 0
	}
	var total float64
	if m[1] != "" {
		h, _ := strconv.ParseFloat(m[1], 64)
		total += h * 3600
	}
	if m[2] != "" {
		mins, _ := strconv.ParseFloat(m[2], 64)
		total += mins * 60
	}
	if m[3] != "" {
		secs, _ := strconv.ParseFloat(m[3], 64)
		total += secs
	}
	return total
}

func resolveBaseChain(cur *url.URL, bases []string) *url.URL {
	if len(bases) == 0 || strings.TrimSpace(bases[0]) == "" {
		return cur
	}
	u, err := url.Parse(strings.TrimSpace(bases[0]))
	if err != nil {
		return cur
	}
	return cur.ResolveReference(u)
}

func resolveRef(base *url.URL, ref string) string {
	u, err := url.Parse(strings.TrimSpace(ref))
	if err != nil {
		return ref
	}
	return base.ResolveReference(u).String()
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

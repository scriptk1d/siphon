// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package core

import (
	"errors"
	"sync"
)

// ErrNoStealableRange indicates no active or unassigned segment can be claimed or split.
var ErrNoStealableRange = errors.New("core: no segment eligible for claim or work-stealing bisection")

// BucketState classifies a fixed-width visual cell in the live Workbench segment matrix.
type BucketState uint8

const (
	BucketPending   BucketState = 0
	BucketActive    BucketState = 1
	BucketStolen    BucketState = 2
	BucketCompleted BucketState = 3
)

// RangeSpan tracks a half-open byte interval [Start, End) assigned to at most one worker.
type RangeSpan struct {
	ID      int   `json:"id"`
	Start   int64 `json:"start"`
	Current int64 `json:"current"`
	End     int64 `json:"end"`
	Active  bool  `json:"active"`
	Stolen  bool  `json:"stolen"`
}

// Remaining returns the unread byte count left in this span.
func (r RangeSpan) Remaining() int64 {
	if r.Current >= r.End {
		return 0
	}
	return r.End - r.Current
}

// SegmentPlanner coordinates sparse byte intervals and dynamic work-stealing bisection.
type SegmentPlanner struct {
	mu            sync.Mutex
	totalBytes    int64
	minStealBytes int64
	nextID        int
	spans         []RangeSpan
}

// NewSegmentPlanner initializes a range planner for a file of totalBytes.
func NewSegmentPlanner(totalBytes, minStealBytes int64) *SegmentPlanner {
	if minStealBytes <= 0 {
		minStealBytes = 128 * 1024
	}
	p := &SegmentPlanner{
		totalBytes:    totalBytes,
		minStealBytes: minStealBytes,
		nextID:        1,
	}
	if totalBytes > 0 {
		p.spans = append(p.spans, RangeSpan{
			ID:      0,
			Start:   0,
			Current: 0,
			End:     totalBytes,
			Active:  false,
		})
	}
	return p
}

// RestoreSegmentPlanner reconstructs a planner from persisted checkpoint spans.
func RestoreSegmentPlanner(totalBytes, minStealBytes int64, saved []RangeSpan) *SegmentPlanner {
	if len(saved) == 0 {
		return NewSegmentPlanner(totalBytes, minStealBytes)
	}
	if minStealBytes <= 0 {
		minStealBytes = 128 * 1024
	}
	maxID := 0
	cloned := make([]RangeSpan, len(saved))
	for i, sp := range saved {
		sp.Active = false
		cloned[i] = sp
		if sp.ID >= maxID {
			maxID = sp.ID + 1
		}
	}
	return &SegmentPlanner{
		totalBytes:    totalBytes,
		minStealBytes: minStealBytes,
		nextID:        maxID,
		spans:         cloned,
	}
}

// TotalBytes returns the total resource size managed by the planner.
func (p *SegmentPlanner) TotalBytes() int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.totalBytes
}

// ClaimOrBisect assigns an idle incomplete span if available, or bisects the largest active tail.
func (p *SegmentPlanner) ClaimOrBisect() (RangeSpan, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	for i := range p.spans {
		if !p.spans[i].Active && p.spans[i].Remaining() > 0 {
			p.spans[i].Active = true
			return p.spans[i], nil
		}
	}
	return p.bisectLocked()
}

// BisectSlowest locates the active span with the largest remaining tail and splits it in half.
func (p *SegmentPlanner) BisectSlowest() (RangeSpan, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	// If span 0 has not even been activated yet, activate it first so unit callers work seamlessly.
	if len(p.spans) == 1 && !p.spans[0].Active && p.spans[0].Remaining() >= p.minStealBytes*2 {
		p.spans[0].Active = true
	}
	return p.bisectLocked()
}

func (p *SegmentPlanner) bisectLocked() (RangeSpan, error) {
	bestIdx := -1
	var bestRem int64
	for i := range p.spans {
		rem := p.spans[i].Remaining()
		if p.spans[i].Active && rem >= p.minStealBytes*2 && rem > bestRem {
			bestRem = rem
			bestIdx = i
		}
	}
	if bestIdx < 0 {
		return RangeSpan{}, ErrNoStealableRange
	}

	victim := &p.spans[bestIdx]
	mid := victim.Current + (victim.End-victim.Current)/2
	stolen := RangeSpan{
		ID:      p.nextID,
		Start:   mid,
		Current: mid,
		End:     victim.End,
		Active:  true,
		Stolen:  true,
	}
	p.nextID++
	victim.End = mid
	p.spans = append(p.spans, stolen)
	return stolen, nil
}

// Advance records up to delta newly read bytes for spanID, clamping strictly at the current End
// (which may have been truncated mid-flight by a work-stealing bisection).
func (p *SegmentPlanner) Advance(spanID int, offset int64, delta int64) (accepted int64, done bool) {
	p.mu.Lock()
	defer p.mu.Unlock()

	for i := range p.spans {
		sp := &p.spans[i]
		if sp.ID != spanID {
			continue
		}
		if offset != sp.Current || sp.Current >= sp.End {
			sp.Active = false
			return 0, true
		}
		rem := sp.End - sp.Current
		if delta >= rem {
			accepted = rem
			sp.Current = sp.End
			sp.Active = false
			return accepted, true
		}
		sp.Current += delta
		return delta, false
	}
	return 0, true
}

// ReleaseSpan marks spanID inactive on transient worker error so another worker can resume it.
func (p *SegmentPlanner) ReleaseSpan(spanID int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i := range p.spans {
		if p.spans[i].ID == spanID {
			p.spans[i].Active = false
			return
		}
	}
}

// CompletedBytes sums all persisted bytes across all spans.
func (p *SegmentPlanner) CompletedBytes() int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	var sum int64
	for _, sp := range p.spans {
		if sp.Current > sp.Start {
			done := sp.Current - sp.Start
			limit := sp.End - sp.Start
			if done > limit {
				done = limit
			}
			sum += done
		}
	}
	return sum
}

// IsComplete reports whether every byte in [0, totalBytes) has been written.
func (p *SegmentPlanner) IsComplete() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.totalBytes <= 0 {
		return false
	}
	var sum int64
	for _, sp := range p.spans {
		if sp.Current < sp.End {
			return false
		}
		sum += sp.End - sp.Start
	}
	return sum == p.totalBytes
}

// Snapshot returns a point-in-time copy of all tracked range spans.
func (p *SegmentPlanner) Snapshot() []RangeSpan {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]RangeSpan, len(p.spans))
	copy(out, p.spans)
	return out
}

// RenderBuckets projects arbitrary byte spans onto n visual cells for the Workbench bitmap bar.
func (p *SegmentPlanner) RenderBuckets(n int) []BucketState {
	if n <= 0 {
		return nil
	}
	out := make([]BucketState, n)
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.totalBytes <= 0 {
		return out
	}
	for b := 0; b < n; b++ {
		bStart := int64(b) * p.totalBytes / int64(n)
		bEnd := int64(b+1) * p.totalBytes / int64(n)
		if bEnd <= bStart {
			bEnd = bStart + 1
		}

		allDone := true
		anyActive := false
		anyStolen := false
		covered := false

		for _, sp := range p.spans {
			ovStart := max(bStart, sp.Start)
			ovEnd := min(bEnd, sp.End)
			if ovEnd <= ovStart {
				continue
			}
			covered = true
			if sp.Current < ovEnd {
				allDone = false
				if sp.Active {
					anyActive = true
					if sp.Stolen {
						anyStolen = true
					}
				}
			}
		}

		switch {
		case covered && allDone:
			out[b] = BucketCompleted
		case anyStolen:
			out[b] = BucketStolen
		case anyActive:
			out[b] = BucketActive
		default:
			out[b] = BucketPending
		}
	}
	return out
}

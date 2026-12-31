// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package core

import (
	"errors"
	"sync"
	"sync/atomic"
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

// SegmentPlanner coordinates sparse byte intervals and dynamic work-stealing bisection
// with pre-allocated span storage and O(1) direct-indexed Advance hot paths.
type SegmentPlanner struct {
	mu             sync.Mutex
	totalBytes     int64
	minStealBytes  int64
	completedBytes atomic.Int64
	doneSum        int64
	nextID         int
	spans          []RangeSpan
	idToIdx        map[int]int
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
		spans:         make([]RangeSpan, 0, 32),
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
	capHint := max(32, len(saved)+16)
	cloned := make([]RangeSpan, len(saved), capHint)
	var doneSum int64
	needMap := false
	for i, sp := range saved {
		sp.Active = false
		if sp.Current < sp.Start {
			sp.Current = sp.Start
		}
		if sp.Current > sp.End {
			sp.Current = sp.End
		}
		cloned[i] = sp
		doneSum += sp.Current - sp.Start
		if sp.ID != i {
			needMap = true
		}
		if sp.ID >= maxID {
			maxID = sp.ID + 1
		}
	}
	p := &SegmentPlanner{
		totalBytes:    totalBytes,
		minStealBytes: minStealBytes,
		nextID:        maxID,
		spans:         cloned,
	}
	p.doneSum = doneSum
	p.completedBytes.Store(doneSum)
	if needMap {
		p.idToIdx = make(map[int]int, capHint)
		for idx, sp := range cloned {
			p.idToIdx[sp.ID] = idx
		}
	}
	return p
}

// TotalBytes returns the total resource size managed by the planner.
func (p *SegmentPlanner) TotalBytes() int64 {
	return p.totalBytes
}

func (p *SegmentPlanner) lookupLocked(spanID int) *RangeSpan {
	if spanID >= 0 && spanID < len(p.spans) && p.spans[spanID].ID == spanID {
		return &p.spans[spanID]
	}
	if p.idToIdx != nil {
		if idx, ok := p.idToIdx[spanID]; ok && idx >= 0 && idx < len(p.spans) {
			return &p.spans[idx]
		}
	}
	for i := range p.spans {
		if p.spans[i].ID == spanID {
			return &p.spans[i]
		}
	}
	return nil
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
	if len(p.spans) == 1 && !p.spans[0].Active && p.spans[0].Remaining() >= p.minStealBytes*2 {
		p.spans[0].Active = true
	}
	return p.bisectLocked()
}

func (p *SegmentPlanner) bisectLocked() (RangeSpan, error) {
	bestIdx := -1
	var bestRem int64
	minSplit := p.minStealBytes * 2
	for i := range p.spans {
		if !p.spans[i].Active {
			continue
		}
		rem := p.spans[i].End - p.spans[i].Current
		if rem >= minSplit && rem > bestRem {
			bestRem = rem
			bestIdx = i
		}
	}
	if bestIdx < 0 {
		return RangeSpan{}, ErrNoStealableRange
	}

	victim := &p.spans[bestIdx]
	mid := victim.Current + (victim.End-victim.Current)/2
	id := p.nextID
	p.nextID++
	stolen := RangeSpan{
		ID:      id,
		Start:   mid,
		Current: mid,
		End:     victim.End,
		Active:  true,
		Stolen:  true,
	}
	victim.End = mid
	newIdx := len(p.spans)
	p.spans = append(p.spans, stolen)
	if p.idToIdx != nil {
		p.idToIdx[id] = newIdx
	}
	return stolen, nil
}

// Advance records up to delta newly read bytes for spanID in O(1), clamping strictly at the current End
// (which may have been truncated mid-flight by a work-stealing bisection).
func (p *SegmentPlanner) Advance(spanID int, offset int64, delta int64) (accepted int64, done bool) {
	p.mu.Lock()
	sp := p.lookupLocked(spanID)
	if sp == nil || offset != sp.Current || sp.Current >= sp.End {
		if sp != nil {
			sp.Active = false
		}
		p.mu.Unlock()
		return 0, true
	}
	rem := sp.End - sp.Current
	if delta >= rem {
		accepted = rem
		sp.Current = sp.End
		sp.Active = false
		p.doneSum += accepted
		p.completedBytes.Store(p.doneSum)
		p.mu.Unlock()
		return accepted, true
	}
	sp.Current += delta
	p.doneSum += delta
	p.completedBytes.Store(p.doneSum)
	p.mu.Unlock()
	return delta, false
}

// Rollback reverts a previously advanced byte range when the subsequent disk write fails,
// preventing unpersisted bytes from being checkpointed as completed.
func (p *SegmentPlanner) Rollback(spanID int, prevOffset int64, count int64) {
	if count <= 0 {
		return
	}
	p.mu.Lock()
	if sp := p.lookupLocked(spanID); sp != nil {
		if prevOffset < sp.Start {
			prevOffset = sp.Start
		}
		if sp.Current > prevOffset {
			diff := sp.Current - prevOffset
			sp.Current = prevOffset
			p.doneSum -= diff
			if p.doneSum < 0 {
				p.doneSum = 0
			}
			p.completedBytes.Store(p.doneSum)
		}
		sp.Active = false
	}
	p.mu.Unlock()
}

// ReleaseSpan marks spanID inactive on transient worker error so another worker can resume it.
func (p *SegmentPlanner) ReleaseSpan(spanID int) {
	p.mu.Lock()
	if sp := p.lookupLocked(spanID); sp != nil {
		sp.Active = false
	}
	p.mu.Unlock()
}

// CompletedBytes returns the lock-free total persisted bytes across all spans.
func (p *SegmentPlanner) CompletedBytes() int64 {
	return p.completedBytes.Load()
}

// IsComplete reports whether every byte in [0, totalBytes) has been written.
func (p *SegmentPlanner) IsComplete() bool {
	if p.totalBytes <= 0 {
		return false
	}
	if p.completedBytes.Load() < p.totalBytes {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var sum int64
	for i := range p.spans {
		if p.spans[i].Current < p.spans[i].End {
			return false
		}
		sum += p.spans[i].End - p.spans[i].Start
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
	p.RenderBucketsInto(out)
	return out
}

// RenderBucketsInto fills dst with the visual cell states without allocating a new slice.
func (p *SegmentPlanner) RenderBucketsInto(dst []BucketState) {
	n := len(dst)
	if n == 0 {
		return
	}
	clear(dst)
	if p.totalBytes <= 0 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	tot := p.totalBytes
	n64 := int64(n)
	for b := 0; b < n; b++ {
		bStart := int64(b) * tot / n64
		bEnd := int64(b+1) * tot / n64
		if bEnd <= bStart {
			bEnd = bStart + 1
		}

		allDone := true
		anyActive := false
		anyStolen := false
		covered := false

		for i := range p.spans {
			sp := &p.spans[i]
			if sp.End <= bStart || sp.Start >= bEnd {
				continue
			}
			ovEnd := min(bEnd, sp.End)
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
			dst[b] = BucketCompleted
		case anyStolen:
			dst[b] = BucketStolen
		case anyActive:
			dst[b] = BucketActive
		default:
			dst[b] = BucketPending
		}
	}
}

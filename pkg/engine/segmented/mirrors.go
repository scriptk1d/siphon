// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package segmented

import (
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
)

type mirrorEndpoint struct {
	uri      string
	failures atomic.Int32
}

// mirrorPool schedules HTTP range requests across a primary URI and optional mirror URLs,
// automatically deprioritizing endpoints that experience transient errors or mismatched content lengths.
type mirrorPool struct {
	endpoints []*mirrorEndpoint
	rr        atomic.Uint64
	mu        sync.Mutex
}

func newMirrorPool(primary string, mirrors []string) *mirrorPool {
	seen := make(map[string]struct{}, 1+len(mirrors))
	var eps []*mirrorEndpoint
	add := func(raw string) {
		u := strings.TrimSpace(raw)
		if u == "" {
			return
		}
		parsed, err := url.Parse(u)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			return
		}
		if _, dup := seen[u]; dup {
			return
		}
		seen[u] = struct{}{}
		eps = append(eps, &mirrorEndpoint{uri: u})
	}
	add(primary)
	for _, m := range mirrors {
		add(m)
	}
	if len(eps) == 0 {
		eps = append(eps, &mirrorEndpoint{uri: strings.TrimSpace(primary)})
	}
	return &mirrorPool{endpoints: eps}
}

func (p *mirrorPool) len() int {
	return len(p.endpoints)
}

func (p *mirrorPool) allURIs() []string {
	out := make([]string, len(p.endpoints))
	for i, ep := range p.endpoints {
		out[i] = ep.uri
	}
	return out
}

// pick chooses the next healthy endpoint in round-robin order, falling back to the least-failed endpoint.
func (p *mirrorPool) pick() string {
	n := len(p.endpoints)
	if n == 1 {
		return p.endpoints[0].uri
	}
	start := int(p.rr.Add(1)-1) % n
	var best *mirrorEndpoint
	var bestFails int32 = 1 << 30
	for i := 0; i < n; i++ {
		ep := p.endpoints[(start+i)%n]
		f := ep.failures.Load()
		if f == 0 {
			return ep.uri
		}
		if f < bestFails {
			bestFails = f
			best = ep
		}
	}
	if best != nil {
		return best.uri
	}
	return p.endpoints[0].uri
}

func (p *mirrorPool) markFailure(uri string, permanent bool) {
	delta := int32(1)
	if permanent {
		delta = 1000
	}
	for _, ep := range p.endpoints {
		if ep.uri == uri {
			ep.failures.Add(delta)
			return
		}
	}
}

func (p *mirrorPool) markSuccess(uri string) {
	for _, ep := range p.endpoints {
		if ep.uri == uri {
			if ep.failures.Load() > 0 && ep.failures.Load() < 500 {
				ep.failures.Store(0)
			}
			return
		}
	}
}

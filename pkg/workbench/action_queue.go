// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package workbench

import "sync"

// taskActionQueue executes user-triggered task control actions strictly in FIFO order
// without keeping an idle background goroutine alive.
type taskActionQueue struct {
	mu      sync.Mutex
	pending []func()
	running bool
}

func (q *taskActionQueue) enqueue(fn func(), onDone func()) {
	q.mu.Lock()
	q.pending = append(q.pending, func() {
		defer onDone()
		fn()
	})
	if q.running {
		q.mu.Unlock()
		return
	}
	q.running = true
	q.mu.Unlock()

	go func() {
		for {
			q.mu.Lock()
			if len(q.pending) == 0 {
				q.running = false
				q.mu.Unlock()
				return
			}
			next := q.pending[0]
			q.pending[0] = nil
			q.pending = q.pending[1:]
			if len(q.pending) == 0 {
				q.pending = nil
			}
			q.mu.Unlock()
			next()
		}
	}()
}

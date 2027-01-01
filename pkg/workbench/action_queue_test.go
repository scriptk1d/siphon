// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package workbench

import (
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestTaskActionQueueStrictFIFO(t *testing.T) {
	var q taskActionQueue
	var mu sync.Mutex
	var got []int
	var doneCount atomic.Int32
	gate := make(chan struct{})
	var wg sync.WaitGroup
	const n = 20
	wg.Add(n)

	// Block the first action so subsequent enqueues pile up behind it.
	q.enqueue(func() {
		<-gate
		mu.Lock()
		got = append(got, 0)
		mu.Unlock()
	}, func() {
		doneCount.Add(1)
		wg.Done()
	})

	for i := 1; i < n; i++ {
		idx := i
		q.enqueue(func() {
			time.Sleep(time.Millisecond)
			mu.Lock()
			got = append(got, idx)
			mu.Unlock()
		}, func() {
			doneCount.Add(1)
			wg.Done()
		})
	}
	close(gate)
	wg.Wait()

	want := make([]int, n)
	for i := range want {
		want[i] = i
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("FIFO order violated: got %v, want %v", got, want)
	}
	if int(doneCount.Load()) != n {
		t.Fatalf("expected %d onDone calls, got %d", n, doneCount.Load())
	}
}

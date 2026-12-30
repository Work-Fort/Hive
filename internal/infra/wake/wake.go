// SPDX-License-Identifier: Apache-2.0

// Package wake tells goroutines of this process that there is something new.
package wake

import (
	"sync"
	"time"
)

// Notifier wakes its watchers. The zero value is ready to use.
type Notifier struct {
	mu       sync.Mutex
	watchers map[chan struct{}]struct{}
}

// Notify wakes every watcher and never blocks. A watcher that has not taken its
// last value yet gets no second one.
func (n *Notifier) Notify() {
	n.mu.Lock()
	defer n.mu.Unlock()
	for c := range n.watchers {
		signal(c)
	}
}

func signal(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

// Watch returns a channel that gets a value after each Notify and, when poll is
// positive, at least that often. cancel ends it and may be called again.
func (n *Notifier) Watch(poll time.Duration) (c <-chan struct{}, cancel func()) {
	ch, done := make(chan struct{}, 1), make(chan struct{})
	n.mu.Lock()
	if n.watchers == nil {
		n.watchers = map[chan struct{}]struct{}{}
	}
	n.watchers[ch] = struct{}{}
	n.mu.Unlock()
	if poll > 0 {
		go func() {
			t := time.NewTicker(poll)
			defer t.Stop()
			for {
				select {
				case <-done:
					return
				case <-t.C:
					signal(ch)
				}
			}
		}()
	}
	return ch, sync.OnceFunc(func() {
		n.mu.Lock()
		delete(n.watchers, ch)
		n.mu.Unlock()
		close(done)
	})
}

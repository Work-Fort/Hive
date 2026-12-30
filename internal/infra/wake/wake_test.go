// SPDX-License-Identifier: Apache-2.0
package wake

import (
	"testing"
	"time"
)

func TestNotifier(t *testing.T) {
	var n Notifier
	n.Notify() // nobody watches
	c, cancel := n.Watch(0)
	n.Notify()
	n.Notify() // does not block
	<-c
	select {
	case <-c:
		t.Error("two values for changes seen at once")
	default:
	}
	cancel()
	cancel()
	n.Notify()
	select {
	case <-c:
		t.Error("woken after cancel")
	default:
	}

	polled, stop := n.Watch(time.Millisecond)
	defer stop()
	for range 2 {
		select {
		case <-polled:
		case <-time.After(5 * time.Second):
			t.Fatal("no poll")
		}
	}
}

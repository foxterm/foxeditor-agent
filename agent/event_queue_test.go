package agent

import (
	"strconv"
	"testing"
)

// TestEventQueueReusesCapacity verifies that the common immediate push/pop case
// does not allocate a new backing array for every event.
func TestEventQueueReusesCapacity(t *testing.T) {
	queue := newEventQueue()
	event := &Event{Channel: "terminal", Action: "output", SessionID: "term-1"}
	// Warm the queue so the first backing allocation is excluded.
	queue.push(dispatchItem{event: event})
	if _, ok := queue.pop(); !ok {
		t.Fatal("the prepared item should be available")
	}
	allocs := testing.AllocsPerRun(100, func() {
		queue.push(dispatchItem{event: event})
		_, _ = queue.pop()
	})
	if allocs != 0 {
		t.Fatalf("immediate push/pop should reuse storage, got %.1f allocs/op", allocs)
	}
}

// TestEventQueuePreservesOrderAcrossCompactionAndDrain exercises the head
// compaction path and verifies that the queue still returns every item in
// order.
func TestEventQueuePreservesOrderAcrossCompactionAndDrain(t *testing.T) {
	queue := newEventQueue()
	total := eventQueueCompactThreshold * 2
	for index := 0; index < total; index++ {
		queue.push(dispatchItem{event: &Event{SessionID: strconv.Itoa(index)}})
	}
	// Popping the first half crosses the compaction threshold. The remaining
	// half must still be ordered and intact.
	for index := 0; index < total; index++ {
		item, ok := queue.pop()
		if !ok {
			t.Fatalf("queue stopped before item %d", index)
		}
		if item.event == nil || item.event.SessionID != strconv.Itoa(index) {
			t.Fatalf("item %d out of order or missing", index)
		}
	}
	if len(queue.items) != 0 || queue.head != 0 {
		t.Fatalf("drained queue should be empty: len=%d head=%d", len(queue.items), queue.head)
	}
	if cap(queue.items) > eventQueueIdleCapacity {
		t.Fatalf("large backing array should be released after draining: cap=%d", cap(queue.items))
	}
}

// TestEventQueueClearsConsumedSlots verifies that a popped item is no longer
// referenced by the queue backing array.
func TestEventQueueClearsConsumedSlots(t *testing.T) {
	queue := newEventQueue()
	first := &Event{SessionID: "first"}
	queue.push(dispatchItem{event: first})
	queue.push(dispatchItem{event: &Event{SessionID: "second"}})
	if _, ok := queue.pop(); !ok {
		t.Fatal("expected first item")
	}
	if queue.items[0].event != nil || queue.items[0].reason != "" {
		t.Fatalf("consumed queue slot was not cleared: %+v", queue.items[0])
	}
	if _, ok := queue.pop(); !ok {
		t.Fatal("expected second item")
	}
}

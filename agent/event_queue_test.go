package agent

import (
	"strconv"
	"testing"

	"github.com/foxterm/foxeditor-agent/internal/protocol"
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

func terminalOutputForQueue(data string) *Event {
	return &Event{
		Channel:   protocol.ChannelTerminal,
		Action:    protocol.ActionOutput,
		SessionID: "term-1",
		Data:      []byte(data),
	}
}

func TestEventQueueDropsHighVolumeAtLimitAndReportsGap(t *testing.T) {
	queue := newEventQueue()
	queue.maxItems = 2
	queue.maxBytes = 1 << 20
	first := terminalOutputForQueue("first")
	second := terminalOutputForQueue("second")
	third := terminalOutputForQueue("third")
	fourth := terminalOutputForQueue("fourth")
	queue.push(dispatchItem{event: first})
	queue.push(dispatchItem{event: second})
	queue.push(dispatchItem{event: third}) // dropped: queue is full of high-volume events

	got, _ := queue.pop()
	if got.event != first || got.event.DroppedEvents != 0 {
		t.Fatalf("unexpected first item: %+v", got)
	}
	got, _ = queue.pop()
	if got.event != second || got.event.DroppedEvents != 0 {
		t.Fatalf("unexpected second item: %+v", got)
	}
	queue.push(dispatchItem{event: fourth})
	got, _ = queue.pop()
	if got.event != fourth {
		t.Fatalf("expected fourth event, got %+v", got)
	}
	if got.event.DroppedEvents != 1 || got.event.DroppedBytes != eventMemoryBytes(third) {
		t.Fatalf("missing gap metadata: dropped=%d bytes=%d, want 1/%d",
			got.event.DroppedEvents, got.event.DroppedBytes, eventMemoryBytes(third))
	}
}

func TestEventQueueControlEventEvictsOldestHighVolume(t *testing.T) {
	queue := newEventQueue()
	queue.maxItems = 2
	queue.maxBytes = 1 << 20
	oldest := terminalOutputForQueue("oldest")
	newer := terminalOutputForQueue("newer")
	control := &Event{
		Channel:     protocol.ChannelLSP,
		Action:      protocol.ActionMessage,
		SessionID:   "lsp-1",
		PayloadJSON: `{"jsonrpc":"2.0"}`,
	}
	queue.push(dispatchItem{event: oldest})
	queue.push(dispatchItem{event: newer})
	queue.push(dispatchItem{event: control})

	got, _ := queue.pop()
	if got.event != newer {
		t.Fatalf("oldest high-volume event was not evicted: %+v", got.event)
	}
	if got.event.DroppedEvents != 1 || got.event.DroppedBytes != eventMemoryBytes(oldest) {
		t.Fatalf("gap was not attached to the next event of the same channel: %+v", got.event)
	}
	got, _ = queue.pop()
	if got.event != control || got.event.DroppedEvents != 0 {
		t.Fatalf("control event was not preserved: %+v", got.event)
	}
}

func TestEventQueueControlFloodDropsOldestWithGap(t *testing.T) {
	queue := newEventQueue()
	queue.maxItems = 1
	queue.maxBytes = 1 << 20
	first := &Event{Channel: protocol.ChannelLSP, Action: protocol.ActionMessage, SessionID: "lsp-1", PayloadJSON: "1"}
	second := &Event{Channel: protocol.ChannelLSP, Action: protocol.ActionMessage, SessionID: "lsp-1", PayloadJSON: "2"}
	queue.push(dispatchItem{event: first})
	queue.push(dispatchItem{event: second})
	got, _ := queue.pop()
	if got.event != second {
		t.Fatalf("expected newest control event, got %+v", got.event)
	}
	if got.event.DroppedEvents != 1 || got.event.DroppedBytes != eventMemoryBytes(first) {
		t.Fatalf("control overflow did not report the gap: %+v", got.event)
	}
}

func TestEventQueueByteLimitDropsOversizedEvent(t *testing.T) {
	queue := newEventQueue()
	queue.maxItems = 100
	queue.maxBytes = 512
	huge := terminalOutputForQueue("01234567890123456789")
	huge.Data = make([]byte, 4096)
	small := terminalOutputForQueue("ok")
	queue.push(dispatchItem{event: huge})
	queue.push(dispatchItem{event: small})
	got, _ := queue.pop()
	if got.event != small {
		t.Fatalf("expected small event after dropping oversized one, got %+v", got.event)
	}
	if got.event.DroppedEvents != 1 || got.event.DroppedBytes != eventMemoryBytes(huge) {
		t.Fatalf("oversized drop did not report gap: %+v", got.event)
	}
}

func TestEventQueueFloodPreservesOrderAndBounds(t *testing.T) {
	queue := newEventQueue()
	queue.maxItems = 100
	queue.maxBytes = 1 << 20
	for index := 0; index < 1000; index++ {
		queue.push(dispatchItem{event: terminalOutputForQueue(strconv.Itoa(index))})
	}
	for index := 0; index < 100; index++ {
		got, ok := queue.pop()
		if !ok {
			t.Fatalf("queue stopped at index %d", index)
		}
		if got.event == nil || got.event.SessionID != "term-1" ||
			string(got.event.Data) != strconv.Itoa(index) {
			t.Fatalf("event %d out of order: %+v", index, got.event)
		}
	}
	next := terminalOutputForQueue("after-flood")
	queue.push(dispatchItem{event: next})
	got, ok := queue.pop()
	if !ok || got.event != next {
		t.Fatalf("expected the post-flood event, got %+v", got)
	}
	if got.event.DroppedEvents != 900 {
		t.Fatalf("expected 900 dropped events, got %d", got.event.DroppedEvents)
	}
}

func TestEventQueueCloseNotificationBypassesLimitAndStaysOrdered(t *testing.T) {
	queue := newEventQueue()
	queue.maxItems = 1
	queue.maxBytes = 1 << 20
	queue.push(dispatchItem{event: terminalOutputForQueue("one")})
	queue.push(dispatchItem{closed: true, reason: "closed"})
	queue.finish()

	got, ok := queue.pop()
	if !ok || got.event == nil {
		t.Fatalf("expected the queued event first, got %+v", got)
	}
	got, ok = queue.pop()
	if !ok || !got.closed || got.reason != "closed" {
		t.Fatalf("close notification was lost or reordered: %+v", got)
	}
	if _, ok := queue.pop(); ok {
		t.Fatal("queue should be empty after the close notification")
	}
}

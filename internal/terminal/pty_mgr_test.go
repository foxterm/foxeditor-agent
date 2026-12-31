package terminal

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// waitTerminalEvent waits for a terminal event that matches the predicate.
func waitTerminalEvent(t *testing.T, events <-chan Event, timeout time.Duration, predicate func(Event) bool) Event {
	t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case event := <-events:
			if predicate(event) {
				return event
			}
		case <-timer.C:
			t.Fatal("timed out waiting for terminal event")
		}
	}
}

func TestPTYInteractiveIOAndResize(t *testing.T) {
	events := make(chan Event, 128)
	manager := NewManager(func(event Event) { events <- event })
	defer manager.Close()

	script := `printf 'ready\n'; IFS= read -r line; printf 'got:%s\n' "$line"; exit 7`
	result, err := manager.Create(context.Background(), CreateOptions{
		SessionID: "term-1",
		Shell:     "/bin/sh",
		Args:      []string{"-c", script},
		Cwd:       t.TempDir(),
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !result.OK || result.SessionID != "term-1" || result.PID <= 0 {
		t.Fatalf("unexpected Create result: %+v", result)
	}
	if result.Cols != DefaultCols || result.Rows != DefaultRows {
		t.Fatalf("incorrect default size: %+v", result)
	}

	// A duplicate sessionId must be rejected.
	if _, err := manager.Create(context.Background(), CreateOptions{SessionID: "term-1", Shell: "/bin/sh", Args: []string{"-c", "sleep 5"}}); err == nil {
		t.Fatalf("duplicate sessionId should fail")
	} else {
		var terminalErr *Error
		if !errors.As(err, &terminalErr) || terminalErr.Code != CodeSessionExists {
			t.Fatalf("expected session_exists, got %v", err)
		}
	}

	// Resize the window dynamically and verify the session record updates.
	resized, err := manager.Resize("term-1", 100, 40)
	if err != nil {
		t.Fatalf("Resize: %v", err)
	}
	if !resized.OK || resized.Cols != 100 || resized.Rows != 40 {
		t.Fatalf("unexpected Resize result: %+v", resized)
	}
	list := manager.List()
	if len(list.Sessions) != 1 || list.Sessions[0].Cols != 100 || list.Sessions[0].Rows != 40 {
		t.Fatalf("size not updated in List: %+v", list.Sessions)
	}

	if err := manager.Input("term-1", []byte("world\n")); err != nil {
		t.Fatalf("Input: %v", err)
	}

	var output bytes.Buffer
	var exitEvent Event
	for {
		event := waitTerminalEvent(t, events, 8*time.Second, func(event Event) bool {
			return event.SessionID == "term-1"
		})
		switch event.Type {
		case EventOutput:
			output.Write(event.Data)
		case EventExit:
			exitEvent = event
			goto done
		}
	}
done:
	if exitEvent.ExitCode != 7 {
		t.Fatalf("expected exit code 7, got %+v", exitEvent)
	}
	text := output.String()
	if !strings.Contains(text, "ready") {
		t.Fatalf("did not receive ready output: %q", text)
	}
	if !strings.Contains(text, "got:world") {
		t.Fatalf("did not receive got:world output after interactive input: %q", text)
	}
	// The session should be removed from the manager after it ends.
	deadline := time.Now().Add(2 * time.Second)
	for len(manager.List().Sessions) != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("session was not removed after exit")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestCloseSessionTerminatesProcessGroup(t *testing.T) {
	events := make(chan Event, 64)
	manager := NewManager(func(event Event) { events <- event })
	defer manager.Close()
	if _, err := manager.Create(context.Background(), CreateOptions{
		SessionID: "close-me",
		Shell:     "/bin/sh",
		Args:      []string{"-c", "sleep 30"},
		Cwd:       t.TempDir(),
	}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := manager.CloseSession("close-me"); err != nil {
		t.Fatalf("CloseSession: %v", err)
	}
	exitEvent := waitTerminalEvent(t, events, 6*time.Second, func(event Event) bool {
		return event.Type == EventExit && event.SessionID == "close-me"
	})
	if exitEvent.Signal == "" && exitEvent.ExitCode == 0 {
		t.Fatalf("unexpected exit info for terminated session: %+v", exitEvent)
	}
	if err := manager.CloseSession("close-me"); err == nil {
		t.Fatalf("closing a nonexistent session should fail")
	}
}

func TestCreateValidation(t *testing.T) {
	events := make(chan Event, 8)
	manager := NewManager(func(event Event) { events <- event })
	defer manager.Close()
	cases := []CreateOptions{
		{SessionID: "", Shell: "/bin/sh"},
		{SessionID: "bad size", Shell: "/bin/sh", Args: []string{"-c", "exit 0"}, Cols: MaxDimension + 1},
		{SessionID: "bad-shell", Shell: "/definitely/not/a/shell"},
		{SessionID: "bad-cwd", Shell: "/bin/sh", Args: []string{"-c", "exit 0"}, Cwd: "/definitely/not/a/dir"},
	}
	for _, options := range cases {
		if _, err := manager.Create(context.Background(), options); err == nil {
			t.Fatalf("invalid options should fail: %+v", options)
		}
	}
}

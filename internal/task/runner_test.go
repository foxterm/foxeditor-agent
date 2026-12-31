package task

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// waitTaskEvent waits for a task event that matches the predicate.
func waitTaskEvent(t *testing.T, events <-chan Event, timeout time.Duration, predicate func(Event) bool) Event {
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
			t.Fatal("timed out waiting for task event")
		}
	}
}

// runTaskAndCollect runs a task and collects stdout/stderr plus the exit event.
func runTaskAndCollect(t *testing.T, runner *Runner, events <-chan Event, options StartOptions) (string, string, Event) {
	t.Helper()
	if _, err := runner.Start(context.Background(), options); err != nil {
		t.Fatalf("Start: %v", err)
	}
	var stdout, stderr bytes.Buffer
	for {
		event := waitTaskEvent(t, events, 8*time.Second, func(event Event) bool {
			return event.SessionID == options.SessionID
		})
		switch event.Type {
		case EventOutput:
			switch event.Stream {
			case StreamStdout:
				stdout.Write(event.Data)
			case StreamStderr:
				stderr.Write(event.Data)
			default:
				t.Fatalf("unknown output stream: %q", event.Stream)
			}
		case EventExit:
			return stdout.String(), stderr.String(), event
		}
	}
}

func TestTaskShellStreamsOutputAndExitCode(t *testing.T) {
	events := make(chan Event, 128)
	runner := NewRunner(func(event Event) { events <- event })
	defer runner.Close()

	stdout, stderr, exitEvent := runTaskAndCollect(t, runner, events, StartOptions{
		SessionID: "shell-1",
		Command:   `printf 'out-line\n'; printf 'err-line\n' >&2; exit 3`,
		Mode:      ModeShell,
		Shell:     "/bin/sh",
		Cwd:       t.TempDir(),
	})
	if !strings.Contains(stdout, "out-line") {
		t.Fatalf("stdout does not contain expected content: %q", stdout)
	}
	if !strings.Contains(stderr, "err-line") {
		t.Fatalf("stderr does not contain expected content: %q", stderr)
	}
	if exitEvent.ExitCode != 3 || exitEvent.Signal != "" {
		t.Fatalf("unexpected exit event: %+v", exitEvent)
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(runner.List().Tasks) != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("task was not removed from the list after exit")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestTaskDirectModeAndEnvironment(t *testing.T) {
	events := make(chan Event, 128)
	runner := NewRunner(func(event Event) { events <- event })
	defer runner.Close()
	options := StartOptions{
		SessionID: "direct-1",
		Command:   "/bin/sh",
		Args:      []string{"-c", `printf 'a b\n'; printf '%s' "$FOX_DIRECT_ENV"`},
		Mode:      ModeDirect,
		Env:       map[string]string{"FOX_DIRECT_ENV": "direct-value"},
		Cwd:       t.TempDir(),
	}
	stdout, stderr, exitEvent := runTaskAndCollect(t, runner, events, options)
	if exitEvent.ExitCode != 0 {
		t.Fatalf("direct mode exit code should be 0: %+v", exitEvent)
	}
	if stdout != "a b\ndirect-value" {
		t.Fatalf("direct mode args or environment mismatch: stdout=%q stderr=%q", stdout, stderr)
	}

	// A missing executable should return command_not_found during Start.
	if _, err := runner.Start(context.Background(), StartOptions{
		SessionID: "missing-command",
		Command:   "foxeditor-agent-definitely-missing-command",
		Mode:      ModeDirect,
		Cwd:       t.TempDir(),
	}); err == nil {
		t.Fatalf("a nonexistent command should fail")
	} else {
		var taskErr *Error
		if !errors.As(err, &taskErr) || taskErr.Code != CodeCommandNotFound {
			t.Fatalf("expected command_not_found, got %v", err)
		}
	}
}

func TestTaskCancelTerminatesProcessGroup(t *testing.T) {
	events := make(chan Event, 64)
	runner := NewRunner(func(event Event) { events <- event })
	defer runner.Close()
	if _, err := runner.Start(context.Background(), StartOptions{
		SessionID: "cancel-1",
		Command:   "sleep 30",
		Mode:      ModeShell,
		Shell:     "/bin/sh",
		Cwd:       t.TempDir(),
	}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if len(runner.List().Tasks) != 1 {
		t.Fatalf("a running task should appear in the list")
	}
	// The same sessionId cannot be started again.
	if _, err := runner.Start(context.Background(), StartOptions{
		SessionID: "cancel-1", Command: "sleep 1", Mode: ModeShell, Shell: "/bin/sh", Cwd: t.TempDir(),
	}); err == nil {
		t.Fatalf("duplicate sessionId should fail")
	} else {
		var taskErr *Error
		if !errors.As(err, &taskErr) || taskErr.Code != CodeSessionExists {
			t.Fatalf("expected session_exists, got %v", err)
		}
	}
	if err := runner.Cancel("cancel-1"); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	exitEvent := waitTaskEvent(t, events, 8*time.Second, func(event Event) bool {
		return event.Type == EventExit && event.SessionID == "cancel-1"
	})
	if exitEvent.ExitCode != 143 || exitEvent.Signal == "" {
		t.Fatalf("unexpected exit event after cancel: %+v", exitEvent)
	}
	if err := runner.Cancel("cancel-1"); err == nil {
		t.Fatalf("cancelling a finished task should fail")
	}
}

func TestTaskStartValidation(t *testing.T) {
	events := make(chan Event, 8)
	runner := NewRunner(func(event Event) { events <- event })
	defer runner.Close()
	cases := []StartOptions{
		{SessionID: "", Command: "true", Mode: ModeShell},
		{SessionID: "empty-command", Command: "   ", Mode: ModeShell},
		{SessionID: "bad-mode", Command: "true", Mode: "invalid"},
		{SessionID: "bad-env", Command: "true", Mode: ModeShell, Env: map[string]string{"BAD=KEY": "x"}},
		{SessionID: "bad-cwd", Command: "true", Mode: ModeShell, Cwd: "/definitely/not/a/directory"},
	}
	for _, options := range cases {
		if _, err := runner.Start(context.Background(), options); err == nil {
			t.Fatalf("invalid options should fail: %+v", options)
		}
	}
}

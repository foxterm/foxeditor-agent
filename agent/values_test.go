package agent

import (
	"testing"
	"time"
)

// TestStringList verifies the zero value, bounds handling and snapshot isolation.
func TestStringList(t *testing.T) {
	var list StringList
	if list.Count() != 0 {
		t.Fatalf("zero list count should be 0, got %d", list.Count())
	}
	if list.At(0) != "" {
		t.Fatalf("empty list At(0) should be empty")
	}
	list.Add("alpha")
	list.Add("beta")
	if list.Count() != 2 || list.At(0) != "alpha" || list.At(1) != "beta" {
		t.Fatalf("unexpected list content: count=%d at0=%q at1=%q", list.Count(), list.At(0), list.At(1))
	}
	if list.At(-1) != "" || list.At(2) != "" {
		t.Fatalf("out-of-range indices must return an empty string")
	}
	snapshot := list.snapshot()
	snapshot[0] = "mutated"
	if list.At(0) != "alpha" {
		t.Fatalf("snapshot must not alias the list storage")
	}
	list.Clear()
	if list.Count() != 0 {
		t.Fatalf("Clear should remove all values")
	}

	var nilList *StringList
	nilList.Add("ignored")
	if nilList.Count() != 0 || nilList.At(0) != "" || nilList.snapshot() != nil {
		t.Fatalf("nil list methods must be safe")
	}
	nilList.Clear()

	source := []string{"one", "two"}
	copied := newStringList(source)
	source[0] = "changed"
	if copied.Count() != 2 || copied.At(0) != "one" {
		t.Fatalf("newStringList must copy its input")
	}
	if empty := newStringList(nil); empty.Count() != 0 {
		t.Fatalf("newStringList(nil) should be empty")
	}
}

// TestEnvironment verifies the zero value, mutation and snapshot isolation.
func TestEnvironment(t *testing.T) {
	var environment Environment
	if environment.Count() != 0 {
		t.Fatalf("zero environment count should be 0, got %d", environment.Count())
	}
	environment.Set("FOXEDITOR_TEST_A", "1")
	environment.Set("FOXEDITOR_TEST_B", "2")
	environment.Set("FOXEDITOR_TEST_A", "updated")
	if environment.Count() != 2 {
		t.Fatalf("environment count should be 2, got %d", environment.Count())
	}
	snapshot := environment.snapshot()
	if snapshot["FOXEDITOR_TEST_A"] != "updated" || snapshot["FOXEDITOR_TEST_B"] != "2" {
		t.Fatalf("unexpected snapshot: %+v", snapshot)
	}
	snapshot["FOXEDITOR_TEST_A"] = "mutated"
	if environment.snapshot()["FOXEDITOR_TEST_A"] != "updated" {
		t.Fatalf("snapshot must not alias the environment storage")
	}
	environment.Remove("FOXEDITOR_TEST_B")
	if environment.Count() != 1 {
		t.Fatalf("Remove should delete the entry")
	}
	environment.Clear()
	if environment.Count() != 0 || environment.snapshot() != nil {
		t.Fatalf("Clear should remove all overrides")
	}

	var nilEnvironment *Environment
	nilEnvironment.Set("IGNORED", "1")
	nilEnvironment.Remove("IGNORED")
	nilEnvironment.Clear()
	if nilEnvironment.Count() != 0 || nilEnvironment.snapshot() != nil {
		t.Fatalf("nil environment methods must be safe")
	}
}

// TestClientDefaultsAndValidation verifies timeout defaults and local connect
// validation that happens before any network I/O.
func TestClientDefaultsAndValidation(t *testing.T) {
	client := NewClient("  fxe_token  ")
	if client.token != "fxe_token" {
		t.Fatalf("NewClient should trim the token, got %q", client.token)
	}
	if got := client.connectTimeout(); got != 10*time.Second {
		t.Fatalf("default connect timeout should be 10s, got %v", got)
	}
	client.SetConnectTimeoutMilliseconds(1500)
	if got := client.connectTimeout(); got != 1500*time.Millisecond {
		t.Fatalf("connect timeout should be 1500ms, got %v", got)
	}
	client.SetConnectTimeoutMilliseconds(0)
	if got := client.connectTimeout(); got != 10*time.Second {
		t.Fatalf("zero should restore the default timeout, got %v", got)
	}
	client.SetConnectTimeoutMilliseconds(-10)
	if got := client.connectTimeout(); got != 10*time.Second {
		t.Fatalf("negative should restore the default timeout, got %v", got)
	}

	var nilClient *Client
	nilClient.SetConnectTimeoutMilliseconds(100)
	if _, err := nilClient.ConnectLocal(0, nil); err == nil {
		t.Fatalf("nil client connect should fail")
	}
	if _, err := NewClient("").ConnectLocal(0, nil); err == nil {
		t.Fatalf("connect with an empty token should fail before dialing")
	}
	if _, err := client.ConnectLocal(70000, nil); err == nil {
		t.Fatalf("out-of-range port should fail before dialing")
	}
}

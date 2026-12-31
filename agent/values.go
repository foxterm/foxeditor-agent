package agent

import "sync"

// StringList is a gomobile-friendly mutable list of strings.
//
// Go Mobile cannot expose Go slices directly. Use this type for request
// arguments when an API accepts an ordered string list, and use the Count/At
// methods when reading string lists returned by the agent. The zero value is an
// empty list and is safe to use. In Swift, create an empty list with the
// generated default initializer (for example FoxEditorAgentStringList()).
type StringList struct {
	mu     sync.RWMutex
	values []string
}

// newStringList wraps a snapshot of values for a result object.
func newStringList(values []string) *StringList {
	if len(values) == 0 {
		return &StringList{}
	}
	copied := make([]string, len(values))
	copy(copied, values)
	return &StringList{values: copied}
}

// Add appends a value to the list.
func (l *StringList) Add(value string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.values = append(l.values, value)
	l.mu.Unlock()
}

// Count returns the number of values.
func (l *StringList) Count() int {
	if l == nil {
		return 0
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	return len(l.values)
}

// At returns the value at index, or an empty string when index is out of range.
func (l *StringList) At(index int) string {
	if l == nil {
		return ""
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	if index < 0 || index >= len(l.values) {
		return ""
	}
	return l.values[index]
}

// Clear removes all values from the list.
func (l *StringList) Clear() {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.values = nil
	l.mu.Unlock()
}

// snapshot returns a copy of the current values for request encoding.
func (l *StringList) snapshot() []string {
	if l == nil {
		return nil
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	if len(l.values) == 0 {
		return nil
	}
	copied := make([]string, len(l.values))
	copy(copied, l.values)
	return copied
}

// Environment is a gomobile-friendly set of environment variable overrides.
//
// Go Mobile cannot expose Go maps directly. Use Set and Remove to configure
// process environment overrides for terminal and task requests. The zero value
// is an empty environment and is safe to use. In Swift, create an empty
// environment with the generated default initializer (for example
// FoxEditorAgentEnvironment()).
type Environment struct {
	mu     sync.RWMutex
	values map[string]string
}

// Set adds or replaces an environment variable.
func (e *Environment) Set(name, value string) {
	if e == nil {
		return
	}
	e.mu.Lock()
	if e.values == nil {
		e.values = make(map[string]string)
	}
	e.values[name] = value
	e.mu.Unlock()
}

// Remove deletes an environment variable.
func (e *Environment) Remove(name string) {
	if e == nil {
		return
	}
	e.mu.Lock()
	delete(e.values, name)
	e.mu.Unlock()
}

// Clear removes all environment overrides.
func (e *Environment) Clear() {
	if e == nil {
		return
	}
	e.mu.Lock()
	e.values = nil
	e.mu.Unlock()
}

// Count returns the number of environment overrides.
func (e *Environment) Count() int {
	if e == nil {
		return 0
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	return len(e.values)
}

// snapshot returns a copy of the current overrides for request encoding.
func (e *Environment) snapshot() map[string]string {
	if e == nil {
		return nil
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	if len(e.values) == 0 {
		return nil
	}
	copied := make(map[string]string, len(e.values))
	for key, value := range e.values {
		copied[key] = value
	}
	return copied
}

// Package masterguard serializes process-local publication of the same master path.
package masterguard

import (
	"path/filepath"
	"strings"
	"sync"
)

type entry struct {
	mu   sync.Mutex
	refs int
}

var registry = struct {
	sync.Mutex
	entries map[string]*entry
}{entries: make(map[string]*entry)}

// Lock returns a release function after acquiring the lock for path.
func Lock(path string) func() {
	key, err := filepath.Abs(filepath.Clean(path))
	if err != nil {
		key = filepath.Clean(path)
	}
	key = strings.ToLower(key)
	registry.Lock()
	e := registry.entries[key]
	if e == nil {
		e = &entry{}
		registry.entries[key] = e
	}
	e.refs++
	registry.Unlock()
	e.mu.Lock()
	return func() {
		e.mu.Unlock()
		registry.Lock()
		e.refs--
		if e.refs == 0 {
			delete(registry.entries, key)
		}
		registry.Unlock()
	}
}

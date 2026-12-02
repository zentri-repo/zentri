// SPDX-License-Identifier: Apache-2.0

package keyring

import "sync"

// Memory is a Keyring in memory, for tests. It never touches the OS
// keychain.
type Memory struct {
	mu      sync.Mutex
	entries map[[2]string]string
	// Err, when set, fails every call, as a keychain that does not answer.
	Err error
}

// Get returns the entry, or ErrNotFound.
func (m *Memory) Get(service, account string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Err != nil {
		return "", m.Err
	}
	s, ok := m.entries[[2]string{service, account}]
	if !ok {
		return "", ErrNotFound
	}
	return s, nil
}

// Set adds or replaces the entry.
func (m *Memory) Set(service, account, secret string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Err != nil {
		return m.Err
	}
	if m.entries == nil {
		m.entries = map[[2]string]string{}
	}
	m.entries[[2]string{service, account}] = secret
	return nil
}

// Delete removes the entry, or returns ErrNotFound.
func (m *Memory) Delete(service, account string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Err != nil {
		return m.Err
	}
	k := [2]string{service, account}
	if _, ok := m.entries[k]; !ok {
		return ErrNotFound
	}
	delete(m.entries, k)
	return nil
}

// Len is the number of entries.
func (m *Memory) Len() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.entries)
}

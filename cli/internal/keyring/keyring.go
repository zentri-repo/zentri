// SPDX-License-Identifier: Apache-2.0

// Package keyring is the OS keychain behind an interface: the macOS
// Keychain, the Windows Credential Manager, or the Secret Service on Linux.
// Tests use Memory and never touch the real one.
package keyring

import (
	"errors"
	"fmt"
	"time"

	gokeyring "github.com/zalando/go-keyring"

	"zentri.dev/zentri/pkg/launcher"
)

var (
	// ErrNotFound means the keychain answered and holds no such entry.
	ErrNotFound = errors.New("no such entry in the OS keychain")
	// ErrUnavailable means no keychain answered.
	ErrUnavailable = errors.New("no OS keychain answers")
)

// Keyring keeps secrets by service and account.
type Keyring interface {
	Get(service, account string) (string, error)
	Set(service, account, secret string) error
	// Delete removes an entry. A missing entry is ErrNotFound.
	Delete(service, account string) error
}

// timeout bounds each call. A keychain can wait on a prompt that nobody
// answers, and zt must not hang on it.
const timeout = 3 * time.Second

// System returns the OS keychain. On Linux it answers only when a D-Bus
// session bus is already running: zt never starts one.
func System(getenv func(string) string) Keyring {
	return system{getenv: getenv, timeout: timeout}
}

type system struct {
	getenv  func(string) string
	timeout time.Duration
}

func (s system) Get(service, account string) (string, error) {
	return run(s, func() (string, error) { return gokeyring.Get(service, account) })
}

func (s system) Set(service, account, secret string) error {
	_, err := run(s, func() (struct{}, error) { return struct{}{}, gokeyring.Set(service, account, secret) })
	return err
}

func (s system) Delete(service, account string) error {
	_, err := run(s, func() (struct{}, error) { return struct{}{}, gokeyring.Delete(service, account) })
	return err
}

// run makes one keychain call with a deadline and turns its error into one
// of ours. A call that misses the deadline keeps running until zt exits.
func run[T any](s system, call func() (T, error)) (T, error) {
	var zero T
	if err := busReady(s.getenv); err != nil {
		return zero, err
	}
	type result struct {
		v   T
		err error
	}
	done := make(chan result, 1)
	go func() {
		v, err := call()
		done <- result{v, err}
	}()
	select {
	case r := <-done:
		if r.err != nil {
			return zero, clean(r.err)
		}
		return r.v, nil
	case <-time.After(s.timeout):
		return zero, fmt.Errorf("%w: no answer in %s", ErrUnavailable, s.timeout)
	}
}

// clean maps a failed call's error to ours. Any other error keeps only its
// message, after token redaction, so no error zt prints can hold a token.
func clean(err error) error {
	switch {
	case errors.Is(err, gokeyring.ErrNotFound):
		return ErrNotFound
	case errors.Is(err, gokeyring.ErrUnsupportedPlatform):
		return fmt.Errorf("%w: this OS has none zt can use", ErrUnavailable)
	}
	return fmt.Errorf("OS keychain: %s", launcher.RedactTokens(err.Error()))
}

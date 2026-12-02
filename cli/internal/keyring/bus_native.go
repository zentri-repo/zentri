// SPDX-License-Identifier: Apache-2.0

//go:build darwin || windows

package keyring

// busReady is always ready: the macOS Keychain and the Windows Credential
// Manager need no session bus.
func busReady(func(string) string) error { return nil }

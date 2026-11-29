// SPDX-License-Identifier: Apache-2.0

package billing

// Charge bills a card, with a new doc that Diff ignores.
func Charge(amount int) error { return nil }

// Refund returns money, now with a reason.
func Refund(id, reason string) error { return nil }

// Customer pays.
type Customer struct {
	ID   string
	Name string
}

// Void cancels an invoice.
func Void(id string) error { return nil }

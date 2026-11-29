// SPDX-License-Identifier: Apache-2.0

package billing

// Charge bills a card.
func Charge(amount int) error { return nil }

// Refund returns money.
func Refund(id string) error { return nil }

// Customer pays.
type Customer struct{ ID string }

func Removed() {}

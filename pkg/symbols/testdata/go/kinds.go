// SPDX-License-Identifier: Apache-2.0

package billing

import "net/http"

// Invoice is a bill sent to a customer. It has lines.
type Invoice struct {
	ID    string
	Lines []Line
}

// Line is one charge on an invoice.
type Line struct{ Amount int }

type (
	// Store keeps invoices.
	Store interface {
		Get(id string) (Invoice, error)
	}
	ID     = string
	ledger struct{}
)

// List is a generic list.
type List[T any] struct{ items []T }

// ParseInvoice reads an invoice from b. It returns an error for bad JSON.
func ParseInvoice(b []byte) (Invoice, error) {
	return Invoice{}, nil
}

// Total adds up the lines.
func (inv *Invoice) Total() int { return 0 }

// Push appends v.
func (l *List[T]) Push(v T) { l.items = append(l.items, v) }

func (l ledger) Post() {}

func parseLine(s string) Line { return Line{} }

func (inv Invoice) internal() {}

// Routes registers the billing routes.
func Routes(mux *http.ServeMux, r chiRouter) {
	mux.HandleFunc("GET /invoices/{id}", nil)
	mux.HandleFunc("POST example.com/invoices", nil)
	mux.Handle("/healthz", nil)
	http.HandleFunc("not-a-route", nil)
	r.Get("/payments/{id}", nil)
	r.Post("/payments", nil)
}

type chiRouter interface {
	Get(string, http.HandlerFunc)
	Post(string, http.HandlerFunc)
}

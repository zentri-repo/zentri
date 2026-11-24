// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

type fakeDB struct{ err error }

func (f fakeDB) Ping(context.Context) error { return f.err }

func TestProbes(t *testing.T) {
	cases := []struct {
		path string
		db   fakeDB
		want int
	}{
		{"/healthz", fakeDB{errors.New("down")}, http.StatusOK},
		{"/readyz", fakeDB{}, http.StatusOK},
		{"/readyz", fakeDB{errors.New("down")}, http.StatusServiceUnavailable},
	}
	for _, c := range cases {
		rec := httptest.NewRecorder()
		NewRouter(c.db).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, c.path, nil))
		if rec.Code != c.want {
			t.Errorf("%s (db err %v): got %d, want %d", c.path, c.db.err, rec.Code, c.want)
		}
	}
}

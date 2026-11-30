// SPDX-License-Identifier: Apache-2.0

//go:build integration

package api_test

import (
	"bytes"
	"log/slog"
	"net/http/httptest"
	"testing"

	lic "zentri.dev/zentri/pkg/license"
	"zentri.dev/zentri/server/internal/api"
	"zentri.dev/zentri/server/internal/license"
	"zentri.dev/zentri/server/internal/testdb"
)

// licensed is the API with a license service over the World's database,
// tokens, and clock. The World's own API has no license service.
type licensed struct {
	svc *license.Service
	s   *api.Server
}

// newLicensed trusts keys, which may be empty, and loads the table.
func newLicensed(t testing.TB, w *testdb.World, keys lic.Keys) licensed {
	t.Helper()
	svc := license.NewService(license.NewStore(w.App), w.Clock, keys, slog.New(slog.NewTextHandler(w.Logs, nil)))
	if err := svc.Load(testdb.Ctx(t)); err != nil {
		t.Fatal(err)
	}
	return licensed{svc: svc, s: api.New(api.Deps{DB: w.App, Auth: w.Auth, Clock: w.Clock, Metrics: w.Metrics, License: svc})}
}

// do sends body, which may be nil, to the license route.
func (l licensed) do(t testing.TB, method, token string, body []byte) testdb.Response {
	t.Helper()
	req := httptest.NewRequestWithContext(testdb.Ctx(t), method, "/v1/admin/license", bytes.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	l.s.ServeHTTP(rec, req)
	return testdb.Response{Status: rec.Code, Header: rec.Header(), Body: rec.Body.Bytes()}
}

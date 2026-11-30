// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"net/http"
	"time"
)

// LicenseStatus is the coordinator's license status (ADR-0013). Phase,
// Tier, Features, and warning codes stay strings, so a newer coordinator's
// values still decode.
type LicenseStatus struct {
	Phase     string       `json:"phase"`
	EEEnabled bool         `json:"ee_enabled"`
	License   *LicenseInfo `json:"license"`
	// GraceEndsAt is when ee/ features turn off. It is set whenever a
	// license is installed.
	GraceEndsAt *time.Time       `json:"grace_ends_at,omitempty"`
	Warnings    []LicenseWarning `json:"warnings"`
}

// LicenseInfo is the installed license's claims.
type LicenseInfo struct {
	ID        string    `json:"lid"`
	OrgID     string    `json:"org"`
	OrgName   string    `json:"org_name"`
	Tier      string    `json:"tier"`
	Seats     int64     `json:"seats"`
	IssuedAt  time.Time `json:"issued_at"`
	ExpiresAt time.Time `json:"expires_at"`
	Features  []string  `json:"features"`
}

// LicenseWarning is one thing an admin should act on.
type LicenseWarning struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// License reads the license status. It needs an admin token.
func (c *Client) License(ctx context.Context) (LicenseStatus, error) {
	var out LicenseStatus
	return out, c.do(ctx, http.MethodGet, "/v1/admin/license", nil, nil, &out)
}

// InstallLicense sends file, the license file as issued, and returns the new
// status. It needs an admin token. A refused file leaves the installed
// license in place.
func (c *Client) InstallLicense(ctx context.Context, file []byte) (LicenseStatus, error) {
	var out LicenseStatus
	return out, c.do(ctx, http.MethodPut, "/v1/admin/license", nil, rawBody(file), &out)
}

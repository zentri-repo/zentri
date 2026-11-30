// SPDX-License-Identifier: Apache-2.0

package api

import (
	"errors"
	"io"
	"net/http"

	lic "zentri.dev/zentri/pkg/license"
	"zentri.dev/zentri/server/internal/apperr"
)

var errLicenseTooLarge = &apperr.Error{Status: http.StatusRequestEntityTooLarge, Code: "body_too_large",
	Message: "a license file is at most 16 KiB"}

// getLicense returns the license status (ADR-0013 section 11).
func getLicense(c *call) (int, any, error) {
	if _, err := c.authorize(c.orgResource()); err != nil {
		return 0, nil, err
	}
	if c.s.d.License == nil {
		return 0, nil, errors.New("api: no license service")
	}
	v, err := c.s.d.License.View(c.r.Context())
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, v, nil
}

// installLicense takes the license file as the raw body and returns the new
// status. A refused file leaves the installed license in place.
func installLicense(c *call) (int, any, error) {
	if _, err := c.authorize(c.orgResource()); err != nil {
		return 0, nil, err
	}
	if c.s.d.License == nil {
		return 0, nil, errors.New("api: no license service")
	}
	file, err := io.ReadAll(io.LimitReader(c.r.Body, lic.MaxFileBytes+1))
	if err != nil {
		return 0, nil, apperr.Invalid("request body: " + err.Error())
	}
	if len(file) > lic.MaxFileBytes {
		return 0, nil, errLicenseTooLarge
	}
	v, err := c.s.d.License.Install(c.r.Context(), c.p.Actor(), file)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, v, nil
}

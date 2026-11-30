// SPDX-License-Identifier: Apache-2.0

package api

import (
	"net/http"

	"zentri.dev/zentri/server/internal/router"
)

func getProjectRouter(c *call) (int, any, error) {
	id, _, err := c.project()
	if err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Router.Config(c.r.Context(), id)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, out, nil
}

func setProjectRouter(c *call) (int, any, error) {
	id, _, err := c.project()
	if err != nil {
		return 0, nil, err
	}
	var in router.Config
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Router.SetConfig(c.r.Context(), c.p, id, in)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, out, nil
}

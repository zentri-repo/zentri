// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"time"

	"github.com/spf13/cobra"

	"zentri.dev/zentri/cli/internal/client"
	"zentri.dev/zentri/cli/internal/local"
)

// refreshMargin is how long before the session token expires the heartbeat
// refreshes it. Session tokens live 8 hours, so this refreshes about every 6.
const refreshMargin = 2 * time.Hour

func newHeartbeatCmd(d Deps) *cobra.Command {
	var sid string
	cmd := &cobra.Command{
		Use:    "heartbeat --session ID",
		Short:  "Keep a session alive (zt start runs this next to the agent)",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return d.heartbeat(cmd.Context(), sid)
		},
	}
	cmd.Flags().StringVar(&sid, "session", "", "session ID")
	_ = cmd.MarkFlagRequired("session")
	return cmd
}

// heartbeat beats every interval with the session token and refreshes the
// token before it expires. It stops cleanly when the session ends (409), the
// token stops working (401, 403), the session is gone (404), the token file
// is removed, or ctx ends. Other errors are logged and retried next beat.
func (d Deps) heartbeat(ctx context.Context, sid string) error {
	if !uuidPattern.MatchString(sid) {
		return fmt.Errorf("--session %q is not a session ID", sid)
	}
	server := d.Getenv("ZENTRI_SERVER")
	if server == "" {
		c, err := d.connect()
		if err != nil {
			return err
		}
		server = c.cfg.Server
	}
	tokenFile := d.Getenv("ZENTRI_SESSION_TOKEN_FILE")
	if tokenFile == "" {
		store, err := local.NewStore(d.Getenv)
		if err != nil {
			return err
		}
		tokenFile = store.TokenPath(sid)
	}
	if _, err := client.CheckServer(server); err != nil {
		return err
	}

	tick := time.NewTicker(d.HeartbeatInterval)
	defer tick.Stop()
	var expires time.Time // unknown until the first refresh
	refresh := true
	for {
		token, err := local.ReadToken(tokenFile)
		if errors.Is(err, fs.ErrNotExist) {
			fmt.Fprintf(d.Stderr, "heartbeat: session %s token file is gone; stopping\n", short(sid))
			return nil
		}
		if err != nil {
			return err
		}
		api, err := client.New(server, token)
		if err != nil {
			return err
		}
		err = api.Heartbeat(ctx, sid)
		if err == nil && refresh && (expires.IsZero() || expires.Sub(d.Now()) < refreshMargin) {
			var info client.TokenInfo
			if info, err = api.RefreshSession(ctx); err == nil && info.ExpiresAt != nil {
				expires = *info.ExpiresAt
				// The coordinator caps a session token's life. Once a refresh
				// no longer buys a full margin, more refreshes buy nothing.
				refresh = expires.Sub(d.Now()) >= refreshMargin
			}
		}
		switch {
		case ctx.Err() != nil:
			return nil
		case client.HasStatus(err, http.StatusConflict, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound):
			fmt.Fprintf(d.Stderr, "heartbeat: session %s stopped: %v\n", short(sid), err)
			return nil
		case err != nil:
			fmt.Fprintf(d.Stderr, "heartbeat: session %s: %v; retrying\n", short(sid), err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}

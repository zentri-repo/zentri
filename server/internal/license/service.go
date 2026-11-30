// SPDX-License-Identifier: Apache-2.0

package license

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	lic "zentri.dev/zentri/pkg/license"
	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/audit"
	"zentri.dev/zentri/server/internal/clock"
)

// warnEvery is how often the warning loop logs one warning again.
const warnEvery = 24 * time.Hour

// WarningCode names a reason the status carries a warning.
type WarningCode string

// Warning codes.
const (
	WarnExpiring      WarningCode = "license_expiring"
	WarnInGrace       WarningCode = "license_in_grace"
	WarnLapsed        WarningCode = "license_lapsed"
	WarnSeatsExceeded WarningCode = "seats_exceeded"
)

// View is the license status the admin routes return.
type View struct {
	Phase     lic.Phase    `json:"phase"`
	EEEnabled bool         `json:"ee_enabled"`
	License   *LicenseView `json:"license"`
	// GraceEndsAt is when ee/ features turn off. It is set whenever a
	// license is installed.
	GraceEndsAt *time.Time `json:"grace_ends_at,omitempty"`
	Warnings    []Warning  `json:"warnings"`
}

// LicenseView is the installed license's claims.
type LicenseView struct {
	ID        string        `json:"lid"`
	OrgID     string        `json:"org"`
	OrgName   string        `json:"org_name"`
	Tier      lic.Tier      `json:"tier"`
	Seats     int64         `json:"seats"`
	IssuedAt  time.Time     `json:"issued_at"`
	ExpiresAt time.Time     `json:"expires_at"`
	Features  []lic.Feature `json:"features"`
}

// Warning is one thing an admin should act on. Nothing is blocked by it.
type Warning struct {
	Code    WarningCode `json:"code"`
	Message string      `json:"message"`
}

// Service holds the installed license in memory and replaces it on install
// and on reload.
type Service struct {
	store Store
	clock clock.Clock
	keys  lic.Keys
	log   *slog.Logger

	// mu serializes installs and reloads, so a reload that read the table
	// before an install committed never puts the old license back.
	mu sync.Mutex
	// cur is the installed license, or nil. Readers load it without a lock.
	cur atomic.Pointer[lic.License]

	warnMu   sync.Mutex
	lastWarn map[WarningCode]time.Time
}

// NewService returns a service with no license loaded. keys are the keys a
// license must be signed by. The coordinator passes lic.TrustedKeys.
func NewService(st Store, c clock.Clock, keys lic.Keys, log *slog.Logger) *Service {
	return &Service{store: st, clock: c, keys: keys, log: log, lastWarn: map[WarningCode]time.Time{}}
}

// Status is the license's status now. It is the only state ee/ reads.
func (s *Service) Status() lic.Status { return lic.StatusAt(s.cur.Load(), s.clock.Now()) }

// Load reads the installed license from the table. A stored file that no
// longer verifies, for example because this build dropped its key, counts
// as no license. A read error keeps the license already loaded.
func (s *Service) Load(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	file, err := s.store.File(ctx)
	if err != nil {
		return err
	}
	if file == nil {
		s.cur.Store(nil)
		return nil
	}
	l, err := lic.Verify(file, s.keys)
	if err != nil {
		s.cur.Store(nil)
		s.log.Error("license: the installed license does not verify, so ee features are off", "error", err)
		return nil
	}
	s.cur.Store(&l)
	return nil
}

// Install verifies file, stores it, and makes it the current license. A
// file that does not verify or is past its grace leaves the current license
// in place.
func (s *Service) Install(ctx context.Context, by audit.Actor, file []byte) (View, error) {
	l, err := lic.Verify(file, s.keys)
	switch {
	case errors.Is(err, lic.ErrTooLarge):
		return View{}, apperr.TooLarge()
	case err != nil:
		// Verify's errors never quote the file.
		return View{}, &apperr.Error{Status: http.StatusUnprocessableEntity, Code: "license_invalid", Message: err.Error()}
	}
	now := s.clock.Now()
	st := lic.StatusAt(&l, now)
	if st.Phase() == lic.PhaseLapsed {
		return View{}, &apperr.Error{Status: http.StatusUnprocessableEntity, Code: "license_expired",
			Message: fmt.Sprintf("the license's grace ended on %s, so it unlocks nothing", day(l.GraceEndsAt()))}
	}
	humans, err := s.store.ActiveHumans(ctx, now)
	if err != nil {
		return View{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	err = s.store.Replace(ctx, file, now, audit.Entry{
		At: now, Actor: by, Action: "license.installed", TargetKind: "license", TargetID: l.ID(),
		Detail: map[string]any{"lid": l.ID(), "org": l.OrgID(), "tier": string(l.Tier()), "exp": l.ExpiresAt().Unix()},
	})
	if err != nil {
		return View{}, err
	}
	s.cur.Store(&l)
	return view(st, humans), nil
}

// View returns the status now, with its warnings.
func (s *Service) View(ctx context.Context) (View, error) {
	now := s.clock.Now()
	st := lic.StatusAt(s.cur.Load(), now)
	var humans int64
	if _, ok := st.License(); ok {
		var err error
		if humans, err = s.store.ActiveHumans(ctx, now); err != nil {
			return View{}, err
		}
	}
	return view(st, humans), nil
}

// Tick reloads the license, so every replica sees an install, and logs
// each current warning at most once a day.
func (s *Service) Tick(ctx context.Context) error {
	if err := s.Load(ctx); err != nil {
		return err
	}
	v, err := s.View(ctx)
	if err != nil {
		return err
	}
	now := s.clock.Now()
	s.warnMu.Lock()
	defer s.warnMu.Unlock()
	for _, w := range v.Warnings {
		if last, ok := s.lastWarn[w.Code]; ok && now.Sub(last) < warnEvery {
			continue
		}
		s.lastWarn[w.Code] = now
		s.log.Warn("license: "+w.Message, "code", string(w.Code))
	}
	return nil
}

// Run ticks now and then every interval until ctx ends.
func (s *Service) Run(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if err := s.Tick(ctx); err != nil && ctx.Err() == nil {
			s.log.Error("license: reload", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func view(st lic.Status, humans int64) View {
	v := View{Phase: st.Phase(), EEEnabled: st.Enabled(), Warnings: []Warning{}}
	l, ok := st.License()
	if !ok {
		return v
	}
	end := l.GraceEndsAt()
	v.GraceEndsAt = &end
	features := l.Features()
	if features == nil {
		features = []lic.Feature{}
	}
	v.License = &LicenseView{
		ID: l.ID(), OrgID: l.OrgID(), OrgName: l.OrgName(), Tier: l.Tier(), Seats: l.Seats(),
		IssuedAt: l.IssuedAt(), ExpiresAt: l.ExpiresAt(), Features: features,
	}
	warn := func(code WarningCode, format string, args ...any) {
		v.Warnings = append(v.Warnings, Warning{Code: code, Message: fmt.Sprintf(format, args...)})
	}
	switch st.Phase() {
	case lic.PhaseExpiring:
		warn(WarnExpiring, "the license expires on %s; install a renewed license before then", day(l.ExpiresAt()))
	case lic.PhaseGrace:
		warn(WarnInGrace, "the license expired on %s; ee features stay on until %s, so install a renewed license",
			day(l.ExpiresAt()), day(end))
	case lic.PhaseLapsed:
		warn(WarnLapsed, "the license's grace ended on %s, so ee features are off; install a renewed license", day(end))
	}
	if humans > l.Seats() {
		warn(WarnSeatsExceeded, "%d active users exceed the license's %d seats; nothing is blocked", humans, l.Seats())
	}
	return v
}

func day(t time.Time) string { return t.UTC().Format("Jan 2, 2006") }

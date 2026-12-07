// SPDX-License-Identifier: Apache-2.0

package sessions

import (
	"context"
	"fmt"
	"regexp"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/apperr"
)

// skillsVersion is the form of a skill version (ADR-0023): the lowercase
// hex of the first 12 bytes of a SHA-256, as adapters.SkillsVersion makes
// it. Migration 00022 checks the same form.
var skillsVersion = regexp.MustCompile(`^[0-9a-f]{24}$`)

// CheckSkillsVersion refuses a skill version that is not 24 lowercase hex
// digits with 400 invalid_request. nil, for a client that sends none,
// passes.
func CheckSkillsVersion(v *string) error {
	if v != nil && !skillsVersion.MatchString(*v) {
		return apperr.Invalid("skills_version must be 24 lowercase hex digits")
	}
	return nil
}

// SetSkillsVersionTx records the skill version a session ran. A nil v
// changes nothing. The caller has checked v with CheckSkillsVersion. The
// version is what the client reports; nothing ties it to the skills the
// agent loaded (T90).
func SetSkillsVersionTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, v *string) error {
	if v == nil {
		return nil
	}
	if err := CheckSkillsVersion(v); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE sessions SET skills_version = $2 WHERE id = $1`, id, *v); err != nil {
		return fmt.Errorf("sessions: skills version: %w", err)
	}
	return nil
}

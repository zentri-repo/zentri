// SPDX-License-Identifier: Apache-2.0

package intents

import "time"

// SetCheckBudget shortens the model budget of each check, so a test can run
// it out without waiting CheckModelBudget.
func (s *Service) SetCheckBudget(d time.Duration) { s.budget = d }

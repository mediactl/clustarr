/*
Copyright 2026 The Clustarr Authors.

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU General Public License for more details.

You should have received a copy of the GNU General Public License
along with this program.  If not, see <https://www.gnu.org/licenses/>.
*/

package remediation_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/mediactl/clustarr/app/catalog/searchplan"
	"github.com/mediactl/clustarr/app/dispatch"
	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/app/transcode/graftplan"
)

// TestTheDueHorizonCoversTheInFlightRetries: a key with work in flight is
// found again by its stored due time, and the reckoning counts a key due
// within DueHorizon of the start as due. The horizon is at least every
// interval at which an in-flight branch asks to be passed again: a refused
// dispatch's retries, a search's republish and its timeout, a failed
// graft's backoff. A longer one added here without raising the horizon
// would have its keys' start-up passes read as misses. (A probe request
// waits hours before it is asked again; it is no in-flight retry, and a
// start that reaches such a file early does write early.)
func TestTheDueHorizonCoversTheInFlightRetries(t *testing.T) {
	for name, every := range map[string]time.Duration{
		"dispatch.BudgetRetry":      dispatch.BudgetRetry,
		"dispatch.FirstRetry":       dispatch.FirstRetry,
		"dispatch.UnwokenRetry":     dispatch.UnwokenRetry,
		"searchplan.RepublishEvery": searchplan.RepublishEvery,
		"searchplan.Timeout":        searchplan.Timeout,
		"graftplan.FailureBackoff":  graftplan.FailureBackoff,
	} {
		assert.GreaterOrEqual(t, remediation.DueHorizon, every, "%s is longer than the reckoning's due horizon", name)
	}
}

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

package searchplan_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/searchplan"
	"github.com/mediactl/clustarr/pkg/events/schema"
)

// TestTheDonorBudgetRefillsOverTime (the ADR-0025 batch, C6, D-6): a token
// bucket per namespace, empty at its first read, one token every 36
// minutes, never above DonorSearchesPerSweep -- what the twelve-hourly
// sweep gave, without the sweep.
func TestTheDonorBudgetRefillsOverTime(t *testing.T) {
	at := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	b := searchplan.NewDonorBudget()
	assert.False(t, b.Room("media", at), "empty at its first read")
	assert.Equal(t, at.Add(36*time.Minute), b.NextAt("media", at), "the first token in 36 minutes")
	assert.True(t, b.Room("media", at.Add(36*time.Minute)), "one token at 36 minutes")
	assert.True(t, b.Take("media", at.Add(36*time.Minute)))
	assert.False(t, b.Take("media", at.Add(36*time.Minute)), "and only one")

	full := at.Add(searchplan.DonorPeriod + 36*time.Minute)
	taken := 0
	for b.Take("media", full) {
		taken++
	}
	assert.Equal(t, searchplan.DonorSearchesPerSweep, taken, "a period on, full: never above the cap")
	b2 := searchplan.NewDonorBudget()
	b2.Room("media", at)
	taken = 0
	for b2.Take("media", at.Add(13*time.Hour)) {
		taken++
	}
	assert.Equal(t, searchplan.DonorSearchesPerSweep, taken, "thirteen hours on, still the cap")
	assert.False(t, b2.Take("other", at), "each namespace its own bucket")
}

// TestARefusedDonorIsDueAtTheNextToken (C6, D-6): a first donor search the
// budget refused is due at the budget's next token -- not left for a sweep.
func TestARefusedDonorIsDueAtTheNextToken(t *testing.T) {
	v := itemView("ep-refused", t0)
	v.Wanted = false
	v.Donor = &schema.DonorWant{Languages: []string{"en"}, Anchor: "ja"}
	v.DonorAttempts = commonv1.Attempts{}
	v.DonorBudget = false
	v.DonorNextAt = t0.Add(20 * time.Minute)
	p := searchplan.Decide(v, admitAll, func() time.Time { return t0 })
	require.Nil(t, p.Publish, "refused for budget")
	require.False(t, p.Due.IsZero(), "and due again")
	assert.Equal(t, v.DonorNextAt, p.Due, "due at the next token")
	assert.True(t, p.DonorRefused, "the refusal is reported, to be counted")

	v.DonorBudget = true
	p = searchplan.Decide(v, admitAll, func() time.Time { return t0 })
	require.NotNil(t, p.Publish, "with a token it is searched")
	assert.True(t, p.Publish.FirstLiveDonor, "and spends the budget")
	assert.False(t, p.DonorRefused, "and is not counted refused")

	v.DonorBudget, v.Donor = false, nil
	assert.False(t, searchplan.Decide(v, admitAll, func() time.Time { return t0 }).DonorRefused, "no donor wanted: nothing refused")
}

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

package manager

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/app/remediation"
)

// TestTheStartModeFlag (the ADR-0025 batch, D1): --remediation-start
// defaults to full, takes resume from the flag or
// $CLUSTARR_REMEDIATION_START, and refuses anything else; full passes
// every key and resume does not.
func TestTheStartModeFlag(t *testing.T) {
	base := []string{"--nats-url=nats://nats:4222", "--native-image=clustarr/native:dev", "--leader-election-namespace=clustarr-system"}
	parse := func(t *testing.T, args ...string) (Options, error) {
		t.Helper()
		var got Options
		cmd := NewCommandWith(func(_ context.Context, o Options) error { got = o; return nil })
		cmd.SetArgs(append(append([]string{}, base...), args...))
		return got, cmd.Execute()
	}
	o, err := parse(t)
	require.NoError(t, err)
	assert.Equal(t, remediation.StartFull, o.RemediationStart, "the default")
	assert.True(t, o.RemediationStart.PassesAll())

	o, err = parse(t, "--remediation-start=resume")
	require.NoError(t, err)
	assert.Equal(t, remediation.StartResume, o.RemediationStart)
	assert.False(t, o.RemediationStart.PassesAll())

	t.Setenv("CLUSTARR_REMEDIATION_START", "resume")
	o, err = parse(t)
	require.NoError(t, err)
	assert.Equal(t, remediation.StartResume, o.RemediationStart, "from the environment")

	_, err = parse(t, "--remediation-start=sometimes")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--remediation-start")

	bad := valid()
	bad.RemediationStart = "sometimes"
	require.Error(t, bad.Validate())
}

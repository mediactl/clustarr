/*
Copyright (C) 2026 The Clustarr Authors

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
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/events/s3blobs/s3test"
	"github.com/mediactl/clustarr/pkg/iptv/tables"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/test/librarytest"
	"github.com/mediactl/clustarr/test/starttest"
)

// A whole manager started with --postgres-init-sql on a database that holds
// this build's schemas sends it none of either: an index of the library
// store and one of the Live TV rows, dropped before the start, are still
// gone when the manager is ready, where every start without the switch
// makes them again (pkg/library, TestAScriptedStartMigratesOnlyWhatIsNotThisBuildsSchema).
// Falsify: drop Scripted from the library.Options Run opens the store with,
// or have it call tables.Migrate.
func TestAManagerStartedWithInitSQLSendsNoSchemaToADatabaseThatHoldsIt(t *testing.T) {
	env := starttest.StartEnv(t)
	o := DefaultOptions()
	o.Namespace = "default"
	o.NATSURL, o.BusSingleNode = starttest.EmbeddedNATS(t), true
	s3test.Setenv(t)
	o.MetricsBindAddress = k8s.DisabledBindAddress
	o.HealthProbeBindAddress = starttest.FreeAddress(t)
	o.ExternalMetricsBindAddress = starttest.FreeAddress(t)
	o.NativeImage = "ghcr.io/mediactl/clustarr/native:dev"
	o.DataDir = t.TempDir()
	o.GracefulShutdownTimeout = 10 * time.Second
	o.RESTConfig, o.SkipNameValidation = env.Config, true
	o.LeaderElect = false
	o.PostgresInitSQL = true

	// The database as an earlier start, or the Cluster's init SQL, left it.
	db := librarytest.For(t, env.Config).DB()
	require.NoError(t, tables.Migrate(t.Context(), db, ""))
	dropped := []string{"library.progress_audited", "livetv.programme_window"}
	there := func() []bool {
		out := make([]bool, len(dropped))
		for i, index := range dropped {
			require.NoError(t, db.QueryRowContext(context.Background(), `SELECT to_regclass($1) IS NOT NULL`, index).Scan(&out[i]))
		}
		return out
	}
	require.Equal(t, []bool{true, true}, there(), "the indexes this test drops are the schema's")
	for _, index := range dropped {
		_, err := db.ExecContext(t.Context(), `DROP INDEX `+index)
		require.NoError(t, err)
	}

	starttest.Run(t, func(ctx context.Context) error { return Run(ctx, o) })
	starttest.WaitForProbe(t, "http://"+o.HealthProbeBindAddress+"/readyz")
	assert.Equal(t, []bool{false, false}, there(), "the manager sent the schema to a database that holds it")
}

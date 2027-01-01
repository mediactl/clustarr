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

package librarytest

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	embeddedpostgres "github.com/fergusstrange/embedded-postgres"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/rest"
)

// Postgres is not left serving ::1 alone when 127.0.0.1's port is taken after
// it was found free: it is started on another. The port is taken once initdb
// has begun, which is after embedded-postgres's own look at it.
func TestStartPostgresLeavesATakenPort(t *testing.T) {
	requireAssets(t)
	runtime := t.TempDir()
	first, err := freePort()
	require.NoError(t, err)

	free := freePort
	t.Cleanup(func() { freePort = free })
	handed := false
	freePort = func() (uint32, error) {
		if !handed {
			handed = true
			return first, nil
		}
		return free()
	}

	type listening struct {
		l   net.Listener
		err error
	}
	taken := make(chan listening, 1)
	go func() {
		for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
			if _, err := os.Stat(filepath.Join(runtime, "data", "PG_VERSION")); err == nil {
				break
			}
		}
		l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", first))
		taken <- listening{l, err}
	}()

	pg, port, err := StartPostgres(embeddedpostgres.DefaultConfig().
		CachePath(os.Getenv(AssetsEnv)).RuntimePath(runtime).Database("library"), nil)
	other := <-taken
	require.NoError(t, other.err, "the port was not taken before Postgres had it")
	defer func() { _ = other.l.Close() }()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pg.Stop()) })
	require.NotEqual(t, first, port)
}

// Two control planes that had one port after the other have a library each,
// and two configs of one control plane share its.
func TestAControlPlaneOnAnUsedPortHasItsOwnLibrary(t *testing.T) {
	requireAssets(t)
	config := func(ca string) *rest.Config {
		return &rest.Config{Host: "127.0.0.1:1", TLSClientConfig: rest.TLSClientConfig{CAData: []byte(ca)}}
	}
	first := For(t, config("first"))
	require.Same(t, first, For(t, config("first")))
	require.NotSame(t, first, For(t, config("second")))
}

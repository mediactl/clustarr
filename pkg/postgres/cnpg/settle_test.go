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

package cnpg_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/postgres/cnpg"
)

// plex is the database a media server's code needs, as an installer writes
// the need.
const plex = `
cluster:
  metadata: {name: plex-db}
  spec: {instances: 1, storage: {size: 1Gi}}
needs:
- database: plex
  owner: plex
  schemas: [plex, plex_fuzzy, clusterplex]
  extensions:
  - {name: pg_trgm, schema: plex}
  - {name: unaccent, schema: plex}
  - {name: fuzzystrmatch, schema: plex_fuzzy}
`

func spec(t *testing.T, s cnpg.Settled, kind, name string) map[string]any {
	t.Helper()
	obj := byKind(s.Objects("ns"), kind, name)
	require.NotNil(t, obj, "%s %s is declared", kind, name)
	return obj.Object["spec"].(map[string]any)
}

// A database the code made for itself before it was declared has its
// schemas and extensions where the code's statements put them, which is not
// always where a need would. Declaring it moves nothing.
func TestANeedLeavesWhatIsHeldWhereItIs(t *testing.T) {
	held := &cnpg.Held{Databases: map[string]cnpg.HeldDatabase{"plex": {
		Owner:      "media",
		Schemas:    map[string]string{"plex": "media", "plex_fuzzy": "plex"},
		Extensions: map[string]string{"pg_trgm": "public", "fuzzystrmatch": "plex_fuzzy"},
	}}}
	s, err := parse(t, plex).Settle(cnpg.Live{Cluster: map[string]any{}, Postgres: held})
	require.NoError(t, err)

	assert.Equal(t, map[string]any{
		"cluster": map[string]any{"name": "plex-db"},
		"name":    "plex",
		"owner":   "media",
		"schemas": []any{
			map[string]any{"name": "plex", "owner": "media", "ensure": "present"},
			map[string]any{"name": "plex_fuzzy", "owner": "plex", "ensure": "present"},
			map[string]any{"name": "clusterplex", "owner": "plex", "ensure": "present"},
		},
		"extensions": []any{
			map[string]any{"name": "pg_trgm", "schema": "public", "ensure": "present"},
			map[string]any{"name": "unaccent", "schema": "plex", "ensure": "present"},
			map[string]any{"name": "fuzzystrmatch", "schema": "plex_fuzzy", "ensure": "present"},
		},
	}, spec(t, s, cnpg.KindDatabase, "plex-db-plex"),
		"what is held is declared as it is held; what is missing, as the need says")

	notes := strings.Join(s.Notes, "\n")
	assert.Contains(t, notes, "database plex stays with its owner media (the need names plex)")
	assert.Contains(t, notes, "database plex: schema plex stays with its owner media (the need names plex)")
	assert.Contains(t, notes, "database plex: extension pg_trgm stays in schema public (the need names plex)")
	assert.NotContains(t, notes, "fuzzystrmatch", "what is where the need would put it is not worth a line")
	assert.Contains(t, notes, "database plex exists with no Database of its own: plex-db-plex adopts it")
}

// The declaration of every later start is the one of the first: what the
// first made is held as the need said, and reads back as the same objects.
func TestSettlingOverWhatAFirstInstallMadeIsTheFirstInstallsDeclaration(t *testing.T) {
	d := parse(t, plex)
	made := &cnpg.Held{Databases: map[string]cnpg.HeldDatabase{"plex": {
		Owner:      "plex",
		Schemas:    map[string]string{"plex": "plex", "plex_fuzzy": "plex", "clusterplex": "plex"},
		Extensions: map[string]string{"pg_trgm": "plex", "unaccent": "plex", "fuzzystrmatch": "plex_fuzzy"},
	}}}
	later, err := d.Settle(cnpg.Live{
		Cluster:   first(t, d).Cluster.Spec,
		Databases: map[string]string{"plex": "plex-db-plex"},
		Postgres:  made,
	})
	require.NoError(t, err)
	assert.Equal(t, first(t, d).Objects("ns"), later.Objects("ns"))
	assert.Empty(t, later.Notes)
	assert.Empty(t, later.Adopted)
}

// What the file states about a need's database is the file's, held or not.
func TestTheFilesOwnEntryWinsOverWhatIsHeld(t *testing.T) {
	d := parse(t, plex)
	d.Databases = []cnpg.Object{{Spec: map[string]any{
		"name": "plex", "owner": "plex",
		"extensions": []any{map[string]any{"name": "pg_trgm", "schema": "plex", "ensure": "present"}},
	}}}
	s, err := d.Settle(cnpg.Live{Cluster: map[string]any{}, Postgres: &cnpg.Held{Databases: map[string]cnpg.HeldDatabase{"plex": {
		Owner: "media", Extensions: map[string]string{"pg_trgm": "public"},
	}}}})
	require.NoError(t, err)
	got := spec(t, s, cnpg.KindDatabase, "plex-db-plex")
	assert.Equal(t, "plex", got["owner"])
	assert.Equal(t, map[string]any{"name": "pg_trgm", "schema": "plex", "ensure": "present"}, got["extensions"].([]any)[0])
	assert.Contains(t, strings.Join(s.Notes, "\n"), "database plex: its owner changes from media to plex, as declared")
}

const twoObjects = `
cluster:
  metadata: {name: c}
roles:
- spec: {name: reader, login: true}
databases:
- spec: {name: reports, owner: reader}
`

func TestAnEntryIsAppliedToTheObjectThatDeclaresItAlready(t *testing.T) {
	live := cnpg.Live{
		Roles:     map[string]string{"reader": "made-by-hand"},
		Databases: map[string]string{"reports": "terraform-reports"},
	}

	t.Run("an entry that names no object takes the one that is there", func(t *testing.T) {
		s, err := parse(t, twoObjects).Settle(live)
		require.NoError(t, err)
		objs := s.Objects("ns")
		require.Len(t, objs, 2)
		assert.Equal(t, "made-by-hand", objs[0].GetName())
		assert.Equal(t, "terraform-reports", objs[1].GetName())
		assert.Nil(t, byKind(objs, cnpg.KindDatabase, "c-reports"), "no second object for the database")
	})

	t.Run("an entry that names the object that is there is that object", func(t *testing.T) {
		d := parse(t, twoObjects)
		d.Databases[0].Metadata.Name = "terraform-reports"
		s, err := d.Settle(live)
		require.NoError(t, err)
		assert.Equal(t, "terraform-reports", s.Objects("ns")[1].GetName())
	})

	t.Run("an entry that names another object is refused", func(t *testing.T) {
		d := parse(t, twoObjects)
		d.Roles[0].Metadata.Name = "mine"
		d.Databases[0].Metadata.Name = "mine"
		_, err := d.Settle(live)
		require.Error(t, err)
		assert.Contains(t, err.Error(), `role "reader": DatabaseRole made-by-hand declares it already, and the operator refuses a second one (mine)`)
		assert.Contains(t, err.Error(), `database "reports": Database terraform-reports declares it already`)
	})

	t.Run("an object that is there is not an adoption", func(t *testing.T) {
		live := live
		live.Postgres = &cnpg.Held{
			Roles:     map[string]cnpg.HeldRole{"reader": {Login: true, CreateDB: true}},
			Databases: map[string]cnpg.HeldDatabase{"reports": {Owner: "somebody"}},
		}
		d := parse(t, twoObjects)
		d.Databases[0].Spec["ensure"] = "absent"
		s, err := d.Settle(live)
		require.NoError(t, err, "a database an object declares may be declared absent: that is a declaration, not an adoption")
		assert.Empty(t, s.Adopted)
		assert.Empty(t, s.Notes)
	})
}

func TestARolePostgresHoldsIsAdoptedWithWhatItHas(t *testing.T) {
	held := cnpg.HeldRole{
		Login: true, CreateDB: true, Inherit: true, ConnectionLimit: 7,
		ValidUntil: "2031-01-02T03:04:05Z", Comment: "reads the reports", InRoles: []string{"pg_monitor", "pg_read_all_data"},
	}
	live := cnpg.Live{Cluster: map[string]any{}, Postgres: &cnpg.Held{Roles: map[string]cnpg.HeldRole{"reader": held}}}
	d := parse(t, `
cluster:
  metadata: {name: c}
roles:
- spec:
    name: reader
    passwordSecret: {name: reader-password}
`)
	s, err := d.Settle(live)
	require.NoError(t, err)

	require.Len(t, s.Adopted, 1)
	assert.Equal(t, "c-reader", s.Adopted[0].Metadata.Name, "the object the declaration's own DatabaseRole is")
	assert.Equal(t, map[string]any{
		"name":            "reader",
		"login":           true,
		"superuser":       false,
		"createdb":        true,
		"createrole":      false,
		"inherit":         true,
		"replication":     false,
		"bypassrls":       false,
		"connectionLimit": int64(7),
		"inRoles":         []any{"pg_monitor", "pg_read_all_data"},
		"validUntil":      "2031-01-02T03:04:05Z",
		"comment":         "reads the reports",
	}, s.Adopted[0].Spec, "every attribute the operator would otherwise set to its default")
	assert.Equal(t, map[string]any{
		"cluster":        map[string]any{"name": "c"},
		"name":           "reader",
		"passwordSecret": map[string]any{"name": "reader-password"},
	}, spec(t, s, cnpg.KindDatabaseRole, "c-reader"), "the declaration's own object states what the file states")

	notes := strings.Join(s.Notes, "\n")
	assert.Contains(t, notes, "role reader exists with no DatabaseRole of its own: c-reader adopts it with the attributes it has "+
		"(login, createdb, connection limit 7, member of pg_monitor, pg_read_all_data, password valid until 2031-01-02T03:04:05Z)")
	assert.Contains(t, notes, "role reader: its password becomes the one in the Secret the declaration names")

	t.Run("a role that is not held is made, not adopted", func(t *testing.T) {
		s, err := d.Settle(cnpg.Live{Cluster: map[string]any{}, Postgres: &cnpg.Held{}})
		require.NoError(t, err)
		assert.Empty(t, s.Adopted)
		assert.Empty(t, s.Notes)
	})
}

// CloudNativePG gives a role to one of the two: a Cluster that lists it in
// spec.managed.roles manages it, and a DatabaseRole for it is never applied.
func TestARoleTheClusterListsIsTheClusters(t *testing.T) {
	inline := map[string]any{"managed": map[string]any{"roles": []any{
		map[string]any{"name": "seaweedfs", "login": true},
	}}}
	const doc = `
cluster:
  metadata: {name: c}
  spec:
    instances: 1
roles:
- spec: {name: seaweedfs, login: true}
`
	t.Run("a role the Cluster that is there lists is refused as a DatabaseRole", func(t *testing.T) {
		_, err := parse(t, doc).Settle(cnpg.Live{Cluster: inline})
		require.Error(t, err)
		assert.Contains(t, err.Error(), `role "seaweedfs" is in Cluster c's spec.managed.roles, which manages it`)
	})

	t.Run("a role the file lists in both is refused on a first install too", func(t *testing.T) {
		d := parse(t, doc)
		d.Cluster.Spec["managed"] = inline["managed"]
		_, err := d.Settle(cnpg.Live{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), `role "seaweedfs" is in Cluster c's spec.managed.roles`)
	})

	t.Run("declared out of the Cluster's list, it is handed to the DatabaseRole as it is", func(t *testing.T) {
		d := parse(t, doc)
		d.Cluster.Spec["managed"] = map[string]any{"roles": []any{}}
		s, err := d.Settle(cnpg.Live{Cluster: inline, Postgres: &cnpg.Held{Roles: map[string]cnpg.HeldRole{
			"seaweedfs": {Login: true, Inherit: true, ConnectionLimit: 40},
		}}})
		require.NoError(t, err)
		require.Len(t, s.Adopted, 1)
		assert.EqualValues(t, 40, s.Adopted[0].Spec["connectionLimit"], "the limit the Cluster's entry gave it is kept")
	})

	t.Run("a Cluster that is somebody else's keeps its list", func(t *testing.T) {
		_, err := parse(t, "cluster: {metadata: {name: c}}\nroles: [{spec: {name: seaweedfs}}]\n").Settle(cnpg.Live{Cluster: inline})
		require.Error(t, err)
	})
}

func TestTheObjectThatAdoptsADatabaseDropsNothing(t *testing.T) {
	held := cnpg.Live{Cluster: map[string]any{}, Postgres: &cnpg.Held{Databases: map[string]cnpg.HeldDatabase{"reports": {Owner: "reader"}}}}
	for name, tc := range map[string]struct {
		change func(spec map[string]any)
		want   string
	}{
		"the database": {
			change: func(spec map[string]any) { spec["ensure"] = "absent" },
			want:   "the database is declared absent",
		},
		"a schema": {
			change: func(spec map[string]any) {
				spec["schemas"] = []any{map[string]any{"name": "kept"}, map[string]any{"name": "old", "ensure": "absent"}}
			},
			want: "schema old is declared absent",
		},
		"an extension": {
			change: func(spec map[string]any) {
				spec["extensions"] = []any{map[string]any{"name": "bloom", "ensure": "absent"}}
			},
			want: "extension bloom is declared absent",
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := parse(t, twoObjects)
			d.Roles = nil
			tc.change(d.Databases[0].Spec)
			_, err := d.Settle(held)
			require.Error(t, err)
			assert.Contains(t, err.Error(), `database "reports" exists with no Database of its own, and the object that adopts it may drop nothing`)
			assert.Contains(t, err.Error(), tc.want)

			// The same declaration of a database that is not there is a
			// declaration like any other.
			_, err = d.Settle(cnpg.Live{Cluster: map[string]any{}, Postgres: &cnpg.Held{}})
			assert.NoError(t, err)
		})
	}

	t.Run("a reclaim policy that would drop it later is said", func(t *testing.T) {
		d := parse(t, twoObjects)
		d.Roles = nil
		d.Databases[0].Spec["databaseReclaimPolicy"] = "delete"
		s, err := d.Settle(held)
		require.NoError(t, err)
		assert.Contains(t, strings.Join(s.Notes, "\n"), "database reports: its reclaim policy is delete, so deleting c-reports drops the database and what it holds")
	})
}

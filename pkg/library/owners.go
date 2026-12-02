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

package library

// The library's owner references, read by the leader's collector
// (pkg/library/readwrite): the owners a kind's objects name, and the
// objects that name one owner, through the kind's owners index.

// OwnersOfSQL reads the distinct owners a kind's objects name, objects
// already going left out: namespace, apiVersion, kind, name and uid.
func OwnersOfSQL(sch *Schema) string {
	return `
SELECT DISTINCT t.namespace, o->>'apiVersion', o->>'kind', o->>'name', o->>'uid'
FROM library.` + sch.Table + ` t, jsonb_array_elements(t.body->'metadata'->'ownerReferences') o
WHERE jsonb_typeof(t.body->'metadata'->'ownerReferences') = 'array'
  AND t.body->'metadata'->>'deletionTimestamp' IS NULL`
}

// OwnedByLookup holds to the letter: the table it reads (aliased w) and its
// condition on $1, a JSON array holding one object with the owner's uid.
// The condition is what the kind's GIN owners index over OwnersExpr
// answers, so a deleted owner costs a lookup and not a read of every row of
// every kind it may own.
func OwnedByLookup(sch *Schema) (table, cond string) {
	return `library.` + sch.Table + ` w`, `w.` + OwnersExpr + ` @> $1::jsonb`
}

// OwnedBySQL reads a kind's objects that name one owner ($1, as
// OwnedByLookup takes it) in a namespace ($2), a row per owner each has:
// namespace, name, uid, version, and the owner's apiVersion, kind, name and
// uid, ordered by namespace and name.
func OwnedBySQL(sch *Schema) string {
	table, cond := OwnedByLookup(sch)
	return `
SELECT w.namespace, w.name, w.body->'metadata'->>'uid', w.version,
       o->>'apiVersion', o->>'kind', o->>'name', o->>'uid'
FROM ` + table + `, jsonb_array_elements(w.` + OwnersExpr + `) o
WHERE ` + cond + `
  AND jsonb_typeof(w.` + OwnersExpr + `) = 'array'
  AND w.namespace = $2
  AND w.body->'metadata'->>'deletionTimestamp' IS NULL
ORDER BY w.namespace, w.name`
}

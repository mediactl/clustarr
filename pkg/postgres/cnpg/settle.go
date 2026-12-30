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

package cnpg

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// present is how a Database's schema or extension is declared to be there,
// written out on every entry a need makes: the entry reads as what it does.
const present = "present"

// Live is what was there before a declaration is applied.
type Live struct {
	// Cluster is the spec of the Cluster of the declaration's name as it
	// stood; nil when there was none.
	Cluster map[string]any
	// Roles and Databases are the DatabaseRole and Database objects of
	// that Cluster: the object's name, by the role or database it
	// declares.
	Roles, Databases map[string]string
	// Postgres is what the Cluster's server holds; nil when it was not
	// asked, which is right for a Cluster the declaration is about to
	// make: it holds nothing.
	Postgres *Held
}

// Held is what a PostgreSQL server holds of the things a declaration names.
// A role or database that is not in it is not on the server.
type Held struct {
	Roles     map[string]HeldRole
	Databases map[string]HeldDatabase
}

// HeldRole is a role's attributes as pg_roles has them, and the roles it is
// a member of.
type HeldRole struct {
	Login, Superuser, CreateDB, CreateRole, Inherit, Replication, BypassRLS bool
	ConnectionLimit                                                         int64
	// ValidUntil is when the role's password expires, in RFC 3339; empty
	// when it never does.
	ValidUntil string
	Comment    string
	InRoles    []string
}

// HeldDatabase is a database's owner and, of the schemas and extensions a
// [Need] names, the ones it has: each schema's owner, and the schema each
// extension is in.
type HeldDatabase struct {
	Owner               string
	Schemas, Extensions map[string]string
}

// Settled is a [Declaration] over what was there: its needs folded into its
// databases, and each role and database on the object that declares it.
type Settled struct {
	Declaration
	// Adopted are the roles PostgreSQL held with no DatabaseRole of their
	// own, each as a DatabaseRole stating every attribute the role had.
	// CloudNativePG sets an attribute a DatabaseRole leaves out to its
	// default, which would take login from a role that had it; applied
	// once, before the declaration and under a field manager of its own,
	// an Adopted object keeps what the file does not state.
	Adopted []Object
	// Scripts are the init SQL the declarer keeps for the Cluster it
	// makes: by ConfigMap, each key's script as it is run. Every one is
	// referenced by the Cluster's bootstrap.
	Scripts map[string]map[string]string
	// Notes say, a line each, what settling found that a person reading
	// the log would want to know.
	Notes []string
}

// Settle is d as it is applied over live.
//
// What the file states is kept as it is written, with two refusals: a role
// or database is declared by one object, so an entry that names a second
// one is refused, as the operator would; and the object that adopts a
// database may not drop it, nor a schema or extension in it.
//
// A [Need] is folded into its database's entry. Where the database, a
// schema or an extension is held already, the entry says what is held (the
// owner, the extension's schema) and not what the Need would have made, so
// a Need never alters what it finds; the file's own entry of a name wins
// over both.
//
// Over an empty Live it is the declaration of a first install.
func (d Declaration) Settle(live Live) (Settled, error) {
	out := Settled{Declaration: d.clone()}
	var errs []error
	foldNeeds(&out, live, &errs)
	settleRoles(&out, live, &errs)
	settleDatabases(&out, live, &errs)
	certify(&out, live, &errs)
	if err := errors.Join(errs...); err != nil {
		return Settled{}, fmt.Errorf("cnpg: the declaration: %w", err)
	}
	if err := out.validate(); err != nil {
		return Settled{}, err
	}
	return out, nil
}

func note(s *Settled, format string, args ...any) {
	s.Notes = append(s.Notes, fmt.Sprintf(format, args...))
}

func foldNeeds(s *Settled, live Live, errs *[]error) {
	needs := s.Needs
	s.Needs = nil
	for i, n := range needs {
		if n.Database == "" || n.Owner == "" {
			*errs = append(*errs, fmt.Errorf("needs[%d]: database and owner are both needed", i))
			return
		}
	}
	// A Cluster the declaration makes with no bootstrap of its own is
	// given one that creates the first need's database and owner, so the
	// Secret CloudNativePG writes for the application (<cluster>-app) is
	// that role's.
	if s.Cluster.Spec != nil && len(needs) > 0 {
		if _, has := s.Cluster.Spec["bootstrap"]; !has {
			s.Cluster.Spec["bootstrap"] = map[string]any{
				"initdb": map[string]any{"database": needs[0].Database, "owner": needs[0].Owner},
			}
		}
	}
	foldInit(s, live, needs, errs)
	for _, n := range needs {
		held, _ := live.database(n.Database)
		at := slices.IndexFunc(s.Databases, func(o Object) bool { return text(o.Spec, "name") == n.Database })
		if at < 0 {
			s.Databases = append(s.Databases, Object{Spec: map[string]any{"name": n.Database}})
			at = len(s.Databases) - 1
		}
		spec := s.Databases[at].Spec
		if text(spec, "owner") == "" {
			spec["owner"] = n.Owner
			if held.Owner != "" && held.Owner != n.Owner {
				spec["owner"] = held.Owner
				note(s, "database %s stays with its owner %s (the need names %s)", n.Database, held.Owner, n.Owner)
			}
		}
		for _, name := range n.Schemas {
			if named(spec["schemas"], name) {
				continue
			}
			owner := n.Owner
			if has, there := held.Schemas[name]; there && has != owner {
				owner = has
				note(s, "database %s: schema %s stays with its owner %s (the need names %s)", n.Database, name, has, n.Owner)
			}
			spec["schemas"] = add(spec["schemas"], map[string]any{"name": name, "owner": owner, "ensure": present})
		}
		for _, e := range n.Extensions {
			if named(spec["extensions"], e.Name) {
				continue
			}
			ext := map[string]any{"name": e.Name, "ensure": present}
			schema := e.Schema
			if in, there := held.Extensions[e.Name]; there && in != schema {
				schema = in
				if e.Schema != "" {
					note(s, "database %s: extension %s stays in schema %s (the need names %s)", n.Database, e.Name, in, e.Schema)
				}
			}
			if schema != "" {
				ext["schema"] = schema
			}
			spec["extensions"] = add(spec["extensions"], ext)
		}
	}
}

// foldInit puts each need's init SQL on the bootstrap of the Cluster the
// declaration makes, after whatever the file's own bootstrap lists, and
// keeps the scripts the declarer is to write.
//
// Only a Cluster that is not there yet is given a reference: the operator
// runs init SQL when it creates the database and never after, so one added
// to a Cluster that exists would state something that did not happen. A
// reference a Cluster was made with is stated again on every later apply,
// since a field this declaration stopped stating would be taken off the
// Cluster, and its script is kept as this build writes it, for the day the
// Cluster is made again.
func foldInit(s *Settled, live Live, needs []Need, errs *[]error) {
	cluster := s.Cluster.Metadata.Name
	for _, n := range needs {
		if len(n.Init) == 0 {
			continue
		}
		for i, sc := range n.Init {
			if err := sc.validate(); err != nil {
				*errs = append(*errs, fmt.Errorf("the need of database %s: init[%d]: %w", n.Database, i, err))
				return
			}
		}
		initdb, _ := nested(s.Cluster.Spec, "bootstrap", "initdb")
		into, _ := initdb.(map[string]any)
		switch {
		case s.Cluster.Spec == nil:
			note(s, "database %s: its init SQL is not run, since Cluster %s is not this declaration's to make; what needs the schema makes it", n.Database, cluster)
			continue
		case into == nil || text(into, "database") != n.Database:
			note(s, "database %s: its init SQL is not run, since Cluster %s is not initialised with that database (bootstrap.initdb.database); what needs the schema makes it", n.Database, cluster)
			continue
		}
		var left []string
		for _, sc := range n.Init {
			list, name := "configMapRefs", sc.ConfigMap
			switch {
			case sc.Secret != "":
				list, name = "secretRefs", sc.Secret
			case sc.SQL != "":
				name = ScriptsName(cluster, n.Database)
			}
			ref := map[string]any{"name": name, "key": sc.Key}
			if live.Cluster != nil {
				was, _ := nested(live.Cluster, "bootstrap", "initdb", "postInitApplicationSQLRefs", list)
				if !refers(was, ref) {
					left = append(left, name+"/"+sc.Key)
					continue
				}
			}
			refs, _ := into["postInitApplicationSQLRefs"].(map[string]any)
			if refs == nil {
				refs = map[string]any{}
				into["postInitApplicationSQLRefs"] = refs
			}
			if !refers(refs[list], ref) {
				refs[list] = add(refs[list], ref)
			}
			if sc.SQL != "" {
				if s.Scripts == nil {
					s.Scripts = map[string]map[string]string{}
				}
				if s.Scripts[name] == nil {
					s.Scripts[name] = map[string]string{}
				}
				s.Scripts[name][sc.Key] = asOwner(n.Owner, sc.SQL)
			}
		}
		if len(left) > 0 {
			note(s, "database %s: Cluster %s was made without its init SQL (%s), which is not run now; what needs the schema makes it",
				n.Database, cluster, strings.Join(left, ", "))
		}
	}
}

// ScriptsName is the ConfigMap the declarer keeps the init SQL of database
// in, for the Cluster called cluster.
func ScriptsName(cluster, database string) string {
	return ObjectName(cluster, database) + "-init-sql"
}

// asOwner is sql run as owner. CloudNativePG runs init SQL as the
// superuser, and what the superuser makes would be the superuser's: the
// code that connects as owner could then not alter its own tables.
func asOwner(owner, sql string) string {
	role := `"` + strings.ReplaceAll(owner, `"`, `""`) + `"`
	return "SET ROLE " + role + ";\n" + strings.TrimRight(sql, "\n") + "\nRESET ROLE;\n"
}

// refers reports whether list, a decoded list of references, has ref's
// name and key.
func refers(list any, ref map[string]any) bool {
	items, _ := list.([]any)
	for _, it := range items {
		if m, ok := it.(map[string]any); ok && text(m, "name") == text(ref, "name") && text(m, "key") == text(ref, "key") {
			return true
		}
	}
	return false
}

func settleRoles(s *Settled, live Live, errs *[]error) {
	cluster := s.Cluster.Metadata.Name
	inline := s.inlineRoles(live)
	for i := range s.Roles {
		r := &s.Roles[i]
		name := text(r.Spec, "name")
		if name == "" {
			continue // validate says so
		}
		if inline[name] {
			*errs = append(*errs, fmt.Errorf("role %q is in Cluster %s's spec.managed.roles, which manages it, and a DatabaseRole for it would never be applied: "+
				"leave it there, or declare cluster.spec.managed.roles without it for the DatabaseRole to take it over", name, cluster))
			continue
		}
		if object, declared := live.Roles[name]; declared {
			if err := onObject(&r.Metadata, KindDatabaseRole, "role", name, object); err != nil {
				*errs = append(*errs, err)
			}
			continue
		}
		held, there := live.role(name)
		if !there {
			continue
		}
		object := s.roleObject(*r)
		s.Adopted = append(s.Adopted, Object{Metadata: Metadata{Name: object}, Spec: held.spec(name)})
		note(s, "role %s exists with no DatabaseRole of its own: %s adopts it with the attributes it has (%s)", name, object, held)
		if _, sets := r.Spec["passwordSecret"]; sets {
			note(s, "role %s: its password becomes the one in the Secret the declaration names", name)
		}
	}
}

func settleDatabases(s *Settled, live Live, errs *[]error) {
	for i := range s.Databases {
		db := &s.Databases[i]
		name := text(db.Spec, "name")
		if name == "" {
			continue // validate says so
		}
		if object, declared := live.Databases[name]; declared {
			if err := onObject(&db.Metadata, KindDatabase, "database", name, object); err != nil {
				*errs = append(*errs, err)
			}
			continue
		}
		held, there := live.database(name)
		if !there {
			continue
		}
		object := s.databaseObject(*db)
		if drops := dropped(db.Spec); len(drops) > 0 {
			*errs = append(*errs, fmt.Errorf("database %q exists with no Database of its own, and the object that adopts it may drop nothing: "+
				"%s is declared absent. Declare it present, and absent once %s is applied", name, strings.Join(drops, ", "), object))
			continue
		}
		note(s, "database %s exists with no Database of its own: %s adopts it", name, object)
		if owner := text(db.Spec, "owner"); owner != held.Owner {
			note(s, "database %s: its owner changes from %s to %s, as declared", name, held.Owner, owner)
		}
		if text(db.Spec, "databaseReclaimPolicy") == "delete" {
			note(s, "database %s: its reclaim policy is delete, so deleting %s drops the database and what it holds", name, object)
		}
	}
}

// onObject puts an entry on the object that declares its role or database
// already. An entry that names another object is refused: CloudNativePG
// applies the first object of a name and refuses the second.
func onObject(m *Metadata, kind, what, name, object string) error {
	switch m.Name {
	case "":
		m.Name = object
	case object:
	default:
		return fmt.Errorf("%s %q: %s %s declares it already, and the operator refuses a second one (%s): name that object, or leave metadata.name out",
			what, name, kind, object, m.Name)
	}
	return nil
}

// inlineRoles are the roles the Cluster's own spec.managed.roles will list
// once the declaration is applied: the declared list when the file states
// one (the list is replaced whole), the list that is there otherwise.
func (d Declaration) inlineRoles(live Live) map[string]bool {
	list, stated := nested(d.Cluster.Spec, "managed", "roles")
	if !stated {
		list, _ = nested(live.Cluster, "managed", "roles")
	}
	out := map[string]bool{}
	items, _ := list.([]any)
	for _, it := range items {
		if m, ok := it.(map[string]any); ok {
			out[text(m, "name")] = true
		}
	}
	return out
}

// dropped names what spec declares absent: the database itself, or a
// schema, an extension, a foreign data wrapper or a server in it.
func dropped(spec map[string]any) []string {
	var out []string
	if text(spec, "ensure") == "absent" {
		out = append(out, "the database")
	}
	for _, list := range []struct{ key, what string }{
		{"schemas", "schema"}, {"extensions", "extension"}, {"fdws", "foreign data wrapper"}, {"servers", "server"},
	} {
		items, _ := spec[list.key].([]any)
		for _, it := range items {
			if m, ok := it.(map[string]any); ok && text(m, "ensure") == "absent" {
				out = append(out, list.what+" "+text(m, "name"))
			}
		}
	}
	return out
}

// asks is what must be read from PostgreSQL before a declaration can be
// settled over the objects that are there.
type asks struct {
	// roles and databases are the ones to look for.
	roles, databases []string
	// inside is, by database, the schemas and extensions to look for in
	// it.
	inside map[string]Need
}

func (a asks) any() bool { return len(a.roles)+len(a.databases) > 0 }

// asks is what d needs to know of the server, given the objects in live:
// each role and database no object declares yet, which is adopted if it is
// there, and each need's database with the schemas and extensions the need
// names, whose placement is what is there.
func (d Declaration) asks(live Live) asks {
	a := asks{inside: map[string]Need{}}
	for _, r := range d.Roles {
		if name := text(r.Spec, "name"); name != "" && live.Roles[name] == "" {
			a.roles = append(a.roles, name)
		}
	}
	for _, db := range d.Databases {
		if name := text(db.Spec, "name"); name != "" && live.Databases[name] == "" {
			a.databases = append(a.databases, name)
		}
	}
	for _, n := range d.Needs {
		if n.Database == "" {
			continue
		}
		a.databases = append(a.databases, n.Database)
		in := a.inside[n.Database]
		in.Database = n.Database
		in.Schemas = append(in.Schemas, n.Schemas...)
		in.Extensions = append(in.Extensions, n.Extensions...)
		a.inside[n.Database] = in
	}
	slices.Sort(a.databases)
	a.databases = slices.Compact(a.databases)
	return a
}

func (l Live) role(name string) (HeldRole, bool) {
	if l.Postgres == nil {
		return HeldRole{}, false
	}
	r, ok := l.Postgres.Roles[name]
	return r, ok
}

func (l Live) database(name string) (HeldDatabase, bool) {
	if l.Postgres == nil {
		return HeldDatabase{}, false
	}
	db, ok := l.Postgres.Databases[name]
	return db, ok
}

// spec is the DatabaseRole spec that states every attribute r has, so that
// applying it changes nothing about the role called name.
func (r HeldRole) spec(name string) map[string]any {
	spec := map[string]any{
		"name":            name,
		"login":           r.Login,
		"superuser":       r.Superuser,
		"createdb":        r.CreateDB,
		"createrole":      r.CreateRole,
		"inherit":         r.Inherit,
		"replication":     r.Replication,
		"bypassrls":       r.BypassRLS,
		"connectionLimit": r.ConnectionLimit,
	}
	if len(r.InRoles) > 0 {
		in := make([]any, len(r.InRoles))
		for i, g := range r.InRoles {
			in[i] = g
		}
		spec["inRoles"] = in
	}
	if r.ValidUntil != "" {
		spec["validUntil"] = r.ValidUntil
	}
	if r.Comment != "" {
		spec["comment"] = r.Comment
	}
	return spec
}

// String is the attributes that are not PostgreSQL's defaults for a new
// role, for a note.
func (r HeldRole) String() string {
	var out []string
	for _, a := range []struct {
		on   bool
		name string
	}{
		{r.Login, "login"},
		{r.Superuser, "superuser"},
		{r.CreateDB, "createdb"},
		{r.CreateRole, "createrole"},
		{!r.Inherit, "noinherit"},
		{r.Replication, "replication"},
		{r.BypassRLS, "bypassrls"},
	} {
		if a.on {
			out = append(out, a.name)
		}
	}
	if r.ConnectionLimit >= 0 {
		out = append(out, fmt.Sprintf("connection limit %d", r.ConnectionLimit))
	}
	if len(r.InRoles) > 0 {
		out = append(out, "member of "+strings.Join(r.InRoles, ", "))
	}
	if r.ValidUntil != "" {
		out = append(out, "password valid until "+r.ValidUntil)
	}
	if len(out) == 0 {
		return "no attribute beyond a new role's"
	}
	return strings.Join(out, ", ")
}

// nested is the value at keys in m, and whether every key was there.
func nested(m map[string]any, keys ...string) (any, bool) {
	var at any = m
	for _, k := range keys {
		mm, ok := at.(map[string]any)
		if !ok {
			return nil, false
		}
		if at, ok = mm[k]; !ok {
			return nil, false
		}
	}
	return at, true
}

// named reports whether list, a decoded list of maps, has an entry called
// name.
func named(list any, name string) bool {
	items, _ := list.([]any)
	for _, it := range items {
		if m, ok := it.(map[string]any); ok && text(m, "name") == name {
			return true
		}
	}
	return false
}

// add is list with entry at its end. list is a decoded list, or nil;
// anything else is returned as it is, for the apiserver to refuse.
func add(list any, entry map[string]any) any {
	items, ok := list.([]any)
	if list != nil && !ok {
		return list
	}
	return append(items, entry)
}

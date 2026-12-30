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

// Package cnpg declares an install's PostgreSQL to CloudNativePG
// (postgresql.cnpg.io/v1) and waits for the operator to have made it: the
// Cluster, its roles as DatabaseRole resources, its databases with their
// schemas and extensions as Database resources, and the password Secrets the
// roles name. It is the alternative to statements run by the application:
// no CREATE ROLE, CREATE DATABASE, CREATE SCHEMA or CREATE EXTENSION is
// needed where a [Declaration] says the same.
//
// A Declaration is a file. An installer (the chart) writes the part an
// operator chooses, the Cluster's spec among it, verbatim as the operator's
// own resources take it; the binary adds what its code needs
// ([Declaration.With]) and applies the whole by server-side apply under one
// field manager ([Client.Declare]). Nothing here deletes: a role or a
// database taken out of the file stays in Kubernetes and in PostgreSQL.
//
// A declaration is applied over what is there ([Declaration.Settle]). An
// object that declares one of its roles or databases already is the one it
// is applied to, whoever made it and whatever it is called. A role or a
// database that PostgreSQL holds with no object of its own gets one that
// changes nothing the file does not state, and an apply that adopts drops
// nothing.
//
// The objects are unstructured on purpose. A spec in the file is passed on
// as it is written, so every field the installed operator's resources have
// can be set, and the apiserver refuses one they do not.
package cnpg

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"sigs.k8s.io/yaml"
)

// Declaration is what one install asks CloudNativePG for.
type Declaration struct {
	// Labels go on every object the declaration makes, under each
	// object's own.
	Labels map[string]string `json:"labels,omitempty"`
	// Cluster is the Cluster the roles and databases are in. With a Spec it
	// is declared; with none it is someone else's, named and not touched.
	Cluster Object `json:"cluster"`
	// Roles are DatabaseRole resources: each Spec is a DatabaseRole's, less
	// its cluster. What a Spec states is done to the role.
	Roles []Object `json:"roles,omitempty"`
	// Databases are Database resources: each Spec is a Database's, less its
	// cluster. What a Spec states is done to the database.
	Databases []Object `json:"databases,omitempty"`
	// Needs are what code must find in a database: they are folded into
	// Databases when the declaration is settled, and place only what is
	// not there yet.
	Needs []Need `json:"needs,omitempty"`
	// Secrets are the password Secrets made when they are absent.
	Secrets []Password `json:"secrets,omitempty"`
	// ExternalSecrets, when set, has External Secrets make those Secrets,
	// and no password is drawn here.
	ExternalSecrets *ExternalSecrets `json:"externalSecrets,omitempty"`
	// CertManager, when set, has cert-manager issue the Cluster's
	// certificates, which the Cluster then names.
	CertManager *CertManager `json:"certManager,omitempty"`
}

// Object is one resource of the declaration: its name and labels, and its
// spec as CloudNativePG takes it.
type Object struct {
	Metadata Metadata       `json:"metadata,omitzero"`
	Spec     map[string]any `json:"spec,omitempty"`
}

// Metadata is the part of an object's metadata a declaration sets. A role's
// or database's Name may be left out: it is the name of the object that
// declares the role or database already, and with none the Cluster's name
// and the role's or database's own ([ObjectName]).
type Metadata struct {
	Name        string            `json:"name,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
	Annotations map[string]string `json:"annotations,omitempty"`
}

// Password is a kubernetes.io/basic-auth Secret holding a role's password,
// as a role's passwordSecret names it. It is made once, with a password
// drawn here, and never changed after: an existing Secret of the name is
// left as it is, whoever wrote it.
type Password struct {
	// Name is the Secret's.
	Name string `json:"name"`
	// Role is the PostgreSQL role the password is for.
	Role string `json:"role"`
	// Database, when set, adds the keys a client connects with: host, port,
	// dbname and uri, for that database through the Cluster's read-write
	// Service.
	Database string `json:"database,omitempty"`
	// Labels are added to the Secret's.
	Labels map[string]string `json:"labels,omitempty"`
}

// Need is a database some code needs, and what must be in it before that
// code's first statement. It is a requirement and not a Database's spec: a
// schema or an extension that is there already meets it where it is, under
// the owner it has, and only one that is missing is made as the Need says.
// So a database that was made by hand, or by the code itself before it was
// declared, is not rearranged by being declared.
type Need struct {
	// Database is the database, and Owner the role the code connects as:
	// the database's owner where the database is made.
	Database string `json:"database"`
	Owner    string `json:"owner"`
	// Schemas are made in the database, owned by Owner.
	Schemas []string `json:"schemas,omitempty"`
	// Extensions are installed in the database.
	Extensions []Extension `json:"extensions,omitempty"`
	// Init is SQL the Cluster runs in the database when it creates it, in
	// this order: the schema the code would otherwise make with its first
	// statements. See [Script] for when it runs and when it cannot.
	Init []Script `json:"init,omitempty"`
}

// Script is SQL a Cluster runs once in its application database, as
// CloudNativePG runs any bootstrap.initdb.postInitApplicationSQLRefs entry:
// when it creates the database, as the superuser, the whole of it as one
// batch that either all happens or leaves no Cluster.
//
// That is the only time it runs. A Cluster that was there before the script
// was declared never runs it, and a script that changes later is not run
// again, so it is the schema of a new install and never an upgrade: the code
// that needs the schema must still be able to make it, and to tell that it
// need not.
//
// A Script is one of three things. With SQL it is the script itself, and the
// declarer keeps it in a ConfigMap of its own under Key, run as the need's
// owner so that what it makes is the owner's. With ConfigMap or Secret it is
// Key of an object somebody else keeps, run as CloudNativePG runs it: as the
// superuser, so it sets its own role.
type Script struct {
	Key       string `json:"key"`
	ConfigMap string `json:"configMap,omitempty"`
	Secret    string `json:"secret,omitempty"`
	SQL       string `json:"sql,omitempty"`
}

// validate says what makes s no script.
func (s Script) validate() error {
	given := 0
	for _, v := range []string{s.ConfigMap, s.Secret, s.SQL} {
		if v != "" {
			given++
		}
	}
	switch {
	case s.Key == "":
		return errors.New("key is empty")
	case given != 1:
		return errors.New("one of sql, configMap and secret is needed, and only one")
	}
	return nil
}

// Extension is an extension a [Need] names, and the schema its objects go
// in where it is installed (empty leaves that to PostgreSQL).
type Extension struct {
	Name   string `json:"name"`
	Schema string `json:"schema,omitempty"`
}

// Load reads the declaration at path. A key the declaration does not have is
// refused, since a misspelt one would otherwise declare nothing.
func Load(path string) (Declaration, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // the operator's own file, named by a flag.
	if err != nil {
		return Declaration{}, fmt.Errorf("cnpg: read the declaration: %w", err)
	}
	return Parse(raw)
}

// Parse is [Load] of a document already read.
func Parse(raw []byte) (Declaration, error) {
	var d Declaration
	if err := yaml.UnmarshalStrict(raw, &d); err != nil {
		return Declaration{}, fmt.Errorf("cnpg: parse the declaration: %w", err)
	}
	return d, nil
}

// With is d with need put before the needs the file has: what a binary's
// own code needs. The first need of a declaration is the database a Cluster
// it makes is initialised with.
func (d Declaration) With(need Need) Declaration {
	out := d.clone()
	out.Needs = append([]Need{need.clone()}, out.Needs...)
	return out
}

// validate reports what makes a settled d undeclarable before any request
// is sent.
func (d Declaration) validate() error {
	var errs []error
	if d.Cluster.Metadata.Name == "" {
		errs = append(errs, errors.New("cluster.metadata.name is empty"))
	}
	names := map[string]string{}
	claim := func(kind, object, of string) {
		if prior, taken := names[kind+"/"+object]; taken {
			errs = append(errs, fmt.Errorf("%s %q is declared for both %s and %s", kind, object, prior, of))
			return
		}
		names[kind+"/"+object] = of
	}
	for i, r := range d.Roles {
		name := text(r.Spec, "name")
		if name == "" {
			errs = append(errs, fmt.Errorf("roles[%d].spec.name is empty", i))
			continue
		}
		if _, has := r.Spec["cluster"]; has {
			errs = append(errs, fmt.Errorf("role %q: spec.cluster is the declaration's own cluster, and is not set on a role", name))
		}
		claim("DatabaseRole", d.roleObject(r), "role "+name)
	}
	seen := map[string]bool{}
	for i, db := range d.Databases {
		name := text(db.Spec, "name")
		if name == "" {
			errs = append(errs, fmt.Errorf("databases[%d].spec.name is empty", i))
			continue
		}
		if text(db.Spec, "owner") == "" {
			errs = append(errs, fmt.Errorf("database %q: spec.owner is empty", name))
		}
		if _, has := db.Spec["cluster"]; has {
			errs = append(errs, fmt.Errorf("database %q: spec.cluster is the declaration's own cluster, and is not set on a database", name))
		}
		if seen[name] {
			errs = append(errs, fmt.Errorf("database %q is declared twice", name))
		}
		seen[name] = true
		claim("Database", d.databaseObject(db), "database "+name)
	}
	for i, p := range d.Secrets {
		if p.Name == "" || p.Role == "" {
			errs = append(errs, fmt.Errorf("secrets[%d]: name and role are both needed", i))
			continue
		}
		claim("Secret", p.Name, "role "+p.Role)
	}
	errs = append(errs, d.ExternalSecrets.validate(d)...)
	errs = append(errs, d.CertManager.validate(d)...)
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("cnpg: the declaration: %w", err)
	}
	return nil
}

// ObjectName is the name of the DatabaseRole or Database resource that
// declares the role or database called name in cluster, when the
// declaration gives none: the two joined, with every character a resource
// name cannot hold made a dash (PostgreSQL's names take underscores and
// capitals; Kubernetes' do not).
func ObjectName(cluster, name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			continue
		}
		b.WriteByte('-')
	}
	return cluster + "-" + strings.Trim(b.String(), "-")
}

func (d Declaration) roleObject(r Object) string {
	if r.Metadata.Name != "" {
		return r.Metadata.Name
	}
	return ObjectName(d.Cluster.Metadata.Name, text(r.Spec, "name"))
}

func (d Declaration) databaseObject(db Object) string {
	if db.Metadata.Name != "" {
		return db.Metadata.Name
	}
	return ObjectName(d.Cluster.Metadata.Name, text(db.Spec, "name"))
}

func (d Declaration) clone() Declaration {
	out := Declaration{
		Labels:  maps.Clone(d.Labels),
		Cluster: d.Cluster.clone(),
		Secrets: slices.Clone(d.Secrets),

		ExternalSecrets: d.ExternalSecrets.clone(),
		CertManager:     d.CertManager.clone(),
	}
	for _, n := range d.Needs {
		out.Needs = append(out.Needs, n.clone())
	}
	for _, r := range d.Roles {
		out.Roles = append(out.Roles, r.clone())
	}
	for _, db := range d.Databases {
		out.Databases = append(out.Databases, db.clone())
	}
	return out
}

func (n Need) clone() Need {
	n.Schemas = slices.Clone(n.Schemas)
	n.Extensions = slices.Clone(n.Extensions)
	n.Init = slices.Clone(n.Init)
	return n
}

func (o Object) clone() Object {
	return Object{
		Metadata: Metadata{
			Name:        o.Metadata.Name,
			Labels:      maps.Clone(o.Metadata.Labels),
			Annotations: maps.Clone(o.Metadata.Annotations),
		},
		Spec: copyMap(o.Spec),
	}
}

// copyMap is a deep copy of a decoded document's map; nil stays nil, which
// is how a Cluster with no spec is told from one with an empty spec.
func copyMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = copyValue(v)
	}
	return out
}

func copyValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		return copyMap(t)
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = copyValue(e)
		}
		return out
	default:
		return v
	}
}

// text is the string at key in m, or empty when there is none.
func text(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

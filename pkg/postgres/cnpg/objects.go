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
	"maps"
	"slices"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// CloudNativePG's API, and the three resources a declaration makes.
const (
	Group   = "postgresql.cnpg.io"
	Version = "v1"

	KindCluster      = "Cluster"
	KindDatabaseRole = "DatabaseRole"
	KindDatabase     = "Database"

	// KindConfigMap is what the init SQL a declaration keeps is kept as.
	KindConfigMap = "ConfigMap"
)

// resources maps each kind to the resource it is served as.
var resources = map[string]schema.GroupVersionResource{
	KindCluster:      {Group: Group, Version: Version, Resource: "clusters"},
	KindDatabaseRole: {Group: Group, Version: Version, Resource: "databaseroles"},
	KindDatabase:     {Group: Group, Version: Version, Resource: "databases"},
	KindConfigMap:    {Version: "v1", Resource: "configmaps"},

	KindExternalSecret: {Group: ExternalSecretsGroup, Version: ExternalSecretsVersion, Resource: "externalsecrets"},
	KindPassword:       {Group: GeneratorsGroup, Version: GeneratorsVersion, Resource: "passwords"},

	KindCertificate: {Group: CertManagerGroup, Version: CertManagerVersion, Resource: "certificates"},
	KindIssuer:      {Group: CertManagerGroup, Version: CertManagerVersion, Resource: "issuers"},
}

// Objects are the resources s declares in namespace, in the order they are
// applied: the init SQL the Cluster's bootstrap reads, the Cluster when s
// makes it, then each role, then each database. The operator makes them in
// whatever order it can (a database waits for its owner), so the order is
// only what a reader expects.
func (s Settled) Objects(namespace string) []*unstructured.Unstructured {
	out := append(s.external(namespace), s.certManager(namespace)...)
	out = append(out, s.scripts(namespace)...)
	if cluster := s.cluster(namespace); cluster != nil {
		out = append(out, cluster)
	}
	return append(out, s.inCluster(namespace)...)
}

// scripts are s's Scripts as ConfigMaps, by name.
func (s Settled) scripts(namespace string) []*unstructured.Unstructured {
	var out []*unstructured.Unstructured
	for _, name := range slices.Sorted(maps.Keys(s.Scripts)) {
		data := map[string]any{}
		for key, sql := range s.Scripts[name] {
			data[key] = sql
		}
		u := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": KindConfigMap, "data": data}}
		u.SetName(name)
		u.SetNamespace(namespace)
		if len(s.Labels) > 0 {
			u.SetLabels(maps.Clone(s.Labels))
		}
		out = append(out, u)
	}
	return out
}

// cluster is the Cluster s declares, nil when the Cluster is someone
// else's.
func (s Settled) cluster(namespace string) *unstructured.Unstructured {
	if s.Cluster.Spec == nil {
		return nil
	}
	return s.object(KindCluster, namespace, s.Cluster.Metadata.Name, s.Cluster, nil)
}

// inCluster are the roles and databases s declares.
func (s Settled) inCluster(namespace string) []*unstructured.Unstructured {
	var out []*unstructured.Unstructured
	ref := s.clusterRef()
	for _, r := range s.Roles {
		out = append(out, s.object(KindDatabaseRole, namespace, s.roleObject(r), r, ref))
	}
	for _, db := range s.Databases {
		out = append(out, s.object(KindDatabase, namespace, s.databaseObject(db), db, ref))
	}
	return out
}

// adoptions are s's Adopted roles as the objects that record them.
func (s Settled) adoptions(namespace string) []*unstructured.Unstructured {
	var out []*unstructured.Unstructured
	for _, r := range s.Adopted {
		out = append(out, s.object(KindDatabaseRole, namespace, r.Metadata.Name, r, s.clusterRef()))
	}
	return out
}

func (d Declaration) clusterRef() map[string]any {
	return map[string]any{"cluster": map[string]any{"name": d.Cluster.Metadata.Name}}
}

// object is o as the resource of kind called name, its spec with extra laid
// over it.
func (d Declaration) object(kind, namespace, name string, o Object, extra map[string]any) *unstructured.Unstructured {
	spec := copyMap(o.Spec)
	if spec == nil {
		spec = map[string]any{}
	}
	maps.Copy(spec, extra)
	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": Group + "/" + Version,
		"kind":       kind,
		"spec":       spec,
	}}
	u.SetName(name)
	u.SetNamespace(namespace)
	if labels := merged(d.Labels, o.Metadata.Labels); len(labels) > 0 {
		u.SetLabels(labels)
	}
	if len(o.Metadata.Annotations) > 0 {
		u.SetAnnotations(maps.Clone(o.Metadata.Annotations))
	}
	return u
}

// merged is base with over laid on it, in a map of its own.
func merged(base, over map[string]string) map[string]string {
	out := make(map[string]string, len(base)+len(over))
	maps.Copy(out, base)
	maps.Copy(out, over)
	return out
}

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

package dataserver_test

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// byMask are the services whose kinds are items of the library, added by
// an id elsewhere and changed by a mask, the ones that are requests of
// downloads and of items and no kind, the searches, which are made for
// something, the settings forms and the Secrets they fill, and the
// library page's query, which is of no one kind, and the sign-in's
// Access, which answers for an account: their own tests hold them.
var byMask = map[string]bool{
	"Movies": true, "Series": true, "Downloads": true, "Items": true, "Searches": true, "Files": true, "Events": true,
	"Artists": true, "Albums": true, "Authors": true, "Books": true, "Audiobooks": true, "Comics": true, "Issues": true,
	"SettingsForms": true, "Secrets": true, "Library": true, "Activity": true, "Lookup": true, "LiveTVGuide": true, "Access": true, "Recommend": true,
}

// readOnlyKinds are the settings kinds the data service only reads
// (ADR-0032: declared in the cluster), each made for the test as the
// cluster would hold one.
var readOnlyKinds = map[string]func() client.Object{
	"PlexServer": func() client.Object {
		return &catalogv1.PlexServer{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: catalogv1.PlexServerName}}
	},
	"PlexLibrary": func() client.Object {
		return &catalogv1.PlexLibrary{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "movies"},
			Spec: catalogv1.PlexLibrarySpec{
				Title: "Movies", Type: catalogv1.PlexLibraryMovie, Mode: catalogv1.PlexLibraryProjected,
				Agent: catalogv1.PlexAgentClustarr, Language: "en-US", RootFolderRefs: []string{"movies"},
			},
		}
	},
}

// call calls a method of a client with a request built by fill.
func call(t *testing.T, client reflect.Value, method string, fill func(req protoreflect.Message)) (proto.Message, error) {
	t.Helper()
	m := client.MethodByName(method)
	require.True(t, m.IsValid(), "no method %s", method)
	req := reflect.New(m.Type().In(1).Elem())
	if fill != nil {
		fill(req.Interface().(proto.Message).ProtoReflect())
	}
	out := m.Call([]reflect.Value{reflect.ValueOf(context.Background()), req})
	if err, _ := out[1].Interface().(error); err != nil {
		return nil, err
	}
	return out[0].Interface().(proto.Message), nil
}

func setID(id string) func(protoreflect.Message) {
	return func(req protoreflect.Message) {
		req.Set(req.Descriptor().Fields().ByName("id"), protoreflect.ValueOfString(id))
	}
}

// TestEverySettingsServiceAnswersThroughTheStore (ADR-0028, the design's
// §3A): every settings service the client holds is registered with the
// server and answers for its own kind -- an object made through it is read,
// listed, replaced and removed through it. What each call does is held by
// TestASettingsObjectIsMadeReadReplacedAndRemoved; this holds that none of
// the services is left out or wired to another's kind.
func TestEverySettingsServiceAnswersThroughTheStore(t *testing.T) {
	r := newRig(t, false, "", "")
	c := reflect.ValueOf(r.c).Elem()
	served := 0
	for i := range c.NumField() {
		field := c.Type().Field(i)
		if !field.IsExported() || byMask[field.Name] {
			continue
		}
		client := c.Field(i).Elem()
		var kind, plural string
		for j := range client.NumMethod() {
			name := client.Type().Method(j).Name
			if k, ok := strings.CutPrefix(name, "Get"); ok {
				kind = k
			}
			if k, ok := strings.CutPrefix(name, "List"); ok {
				plural = k
			}
		}
		require.NotEmpty(t, kind, field.Name)
		require.Equal(t, plural, field.Name, "a client's field is named for what its service lists")
		served++
		t.Run(kind, func(t *testing.T) {
			// The kinds a person makes are made here; a scan is made by
			// asking a root folder for one.
			if client.MethodByName("Create" + kind).IsValid() {
				made, err := call(t, client, "Create"+kind, func(req protoreflect.Message) {
					obj := req.Mutable(req.Descriptor().Fields().ByNumber(1)).Message()
					obj.Set(obj.Descriptor().Fields().ByName("id"), protoreflect.ValueOfString("probe"))
					// A channel is made for a provider's key, at a number.
					if kind == "IptvChannel" {
						for _, name := range []protoreflect.Name{"provider", "key"} {
							obj.Set(obj.Descriptor().Fields().ByName(name), protoreflect.ValueOfString("probe-"+string(name)))
						}
						obj.Set(obj.Descriptor().Fields().ByName("number"), protoreflect.ValueOfString("7"))
					}
				})
				require.NoError(t, err)
				assert.Equal(t, "probe", mapping.ID(made))
				assert.NotEmpty(t, mapping.Version(made))
			} else if readOnly := readOnlyKinds[kind]; readOnly != nil {
				// A kind declared in the cluster is read here and never
				// written: it is made through the manager's client.
				obj := readOnly()
				require.NoError(t, r.api.Create(t.Context(), obj))
				got, err := call(t, client, "Get"+kind, setID(obj.GetName()))
				require.NoError(t, err)
				assert.Equal(t, obj.GetName(), mapping.ID(got))
				listed, err := call(t, client, "List"+plural, nil)
				require.NoError(t, err)
				l := listed.ProtoReflect()
				assert.Equal(t, 1, l.Get(l.Descriptor().Fields().ByNumber(1)).List().Len(), "the list is of this kind's objects, and no other's")
				for _, verb := range []string{"Update", "Delete"} {
					assert.False(t, client.MethodByName(verb+kind).IsValid(), "%s is read only", kind)
				}
				return
			} else {
				require.Equal(t, "LibraryScan", kind)
				_, err := r.c.RootFolders.CreateRootFolder(t.Context(), &pb.CreateRootFolderRequest{RootFolder: &pb.RootFolder{Id: "root"}})
				require.NoError(t, err)
				scanned, err := r.c.RootFolders.ScanRootFolder(t.Context(), &pb.ScanRootFolderRequest{
					Id: "root", Rename: pb.ScanRename_SCAN_RENAME_DRY_RUN, Mode: pb.ScanMode_SCAN_MODE_INCREMENTAL,
				})
				require.NoError(t, err)
				scan, err := r.c.LibraryScans.GetLibraryScan(t.Context(), &pb.GetLibraryScanRequest{Id: scanned.GetScan()})
				require.NoError(t, err)
				assert.Equal(t, "root", scan.GetRootFolder())
				assert.Equal(t, pb.ScanRename_SCAN_RENAME_DRY_RUN, scan.GetRename())
				assert.Equal(t, pb.ScanMode_SCAN_MODE_INCREMENTAL, scan.GetMode())
				listed, err := r.c.LibraryScans.ListLibraryScans(t.Context(), &pb.ListLibraryScansRequest{RootFolder: "root"})
				require.NoError(t, err)
				assert.Len(t, listed.GetLibraryScans(), 1)
				listed, err = r.c.LibraryScans.ListLibraryScans(t.Context(), &pb.ListLibraryScansRequest{RootFolder: "another"})
				require.NoError(t, err)
				assert.Empty(t, listed.GetLibraryScans())
				_, err = r.c.LibraryScans.DeleteLibraryScan(t.Context(), &pb.DeleteLibraryScanRequest{Id: scanned.GetScan()})
				require.NoError(t, err)
				_, err = r.c.LibraryScans.GetLibraryScan(t.Context(), &pb.GetLibraryScanRequest{Id: scanned.GetScan()})
				assert.Equal(t, codes.NotFound, status.Code(err), "%v", err)
				return
			}

			got, err := call(t, client, "Get"+kind, setID("probe"))
			require.NoError(t, err)
			assert.Equal(t, "probe", mapping.ID(got))

			listed, err := call(t, client, "List"+plural, nil)
			require.NoError(t, err)
			l := listed.ProtoReflect()
			assert.Equal(t, 1, l.Get(l.Descriptor().Fields().ByNumber(1)).List().Len(), "the list is of this kind's objects, and no other's")

			changed, err := call(t, client, "Update"+kind, func(req protoreflect.Message) {
				req.Set(req.Descriptor().Fields().ByNumber(1), protoreflect.ValueOfMessage(got.ProtoReflect()))
			})
			require.NoError(t, err)
			assert.NotEqual(t, mapping.Version(got), mapping.Version(changed), "an update is a write")

			_, err = call(t, client, "Delete"+kind, setID("probe"))
			require.NoError(t, err)
			_, err = call(t, client, "Get"+kind, setID("probe"))
			assert.Equal(t, codes.NotFound, status.Code(err), "%v", err)
		})
	}
	assert.Equal(t, 25, served, "the settings services the client holds")
}

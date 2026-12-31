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

package mapping

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/mediactl/clustarr/pkg/data/pb"
)

func child(t *testing.T, f *pb.SettingField, name string) *pb.SettingField {
	t.Helper()
	for _, c := range f.GetFields() {
		if c.GetName() == name {
			return c
		}
	}
	require.Failf(t, "no field", "%s has no %s", f.GetName(), name)
	return nil
}

// fieldsAreTheMessages holds every field of a form to a field of md: an
// object's fields to its message's, an array's or a map's to its
// element's.
func fieldsAreTheMessages(t *testing.T, f *pb.SettingField, md protoreflect.MessageDescriptor, at string) {
	t.Helper()
	for _, c := range f.GetFields() {
		fd := md.Fields().ByName(protoreflect.Name(c.GetField()))
		require.NotNil(t, fd, "%s.%s: %s has no field %q", at, c.GetName(), md.FullName(), c.GetField())
		elem := c
		switch c.GetType() {
		case "array":
			elem = c.GetItems()
		case "map":
			elem = c.GetValues()
			if fd.IsMap() {
				fd = fd.MapValue()
			}
		}
		if elem.GetType() == "object" && fd.Kind() == protoreflect.MessageKind {
			fieldsAreTheMessages(t, elem, fd.Message(), at+"."+c.GetName())
		}
		for _, w := range c.GetEnum() {
			if fd.Kind() == protoreflect.EnumKind {
				assert.NotNil(t, fd.Enum().Values().ByName(protoreflect.Name(w.GetValue())), "%s.%s: %q", at, c.GetName(), w.GetValue())
			} else {
				assert.Equal(t, w.GetWord(), w.GetValue())
			}
		}
	}
}

// TestASettingsFormIsTheSchemaInTheMessagesFields (clustarr.v1
// SettingsFormService): a settings kind's form is its spec's schema --
// what the apiserver checks: types, descriptions, requirements, defaults,
// enumerations -- each property under the custom resource's name beside
// the message field it is (a reference's without its Ref), and each word
// of an enumerated one beside the message's value for it. What the
// message does not carry is left out.
func TestASettingsFormIsTheSchemaInTheMessagesFields(t *testing.T) {
	f, err := RootFolders.SettingsForm()
	require.NoError(t, err)
	assert.Equal(t, "object", f.GetType())
	path := child(t, f, "path")
	assert.Equal(t, "path", path.GetField())
	assert.True(t, path.GetRequired())
	assert.NotEmpty(t, path.GetDescription())
	kind := child(t, f, "kind")
	assert.Contains(t, kind.GetEnum(), &pb.EnumWord{Word: "series", Value: "ROOT_FOLDER_KIND_SERIES"}, "%v", kind.GetEnum())
	defaults := child(t, f, "defaults")
	assert.Equal(t, "object", defaults.GetType())
	assert.Equal(t, "quality_profile", child(t, defaults, "qualityProfileRef").GetField())
	assert.Equal(t, `"jellyfin"`, child(t, child(t, f, "naming"), "dialect").GetDefaultJson())

	indexer, err := Indexers.SettingsForm()
	require.NoError(t, err)
	settings := child(t, indexer, "settings")
	assert.Equal(t, "map", settings.GetType())

	provider, err := IptvProviders.SettingsForm()
	require.NoError(t, err)
	creds := child(t, child(t, child(t, provider, "guideSources"), "plex"), "credentialsRef")
	assert.Equal(t, "credentials", creds.GetField())
	for _, c := range creds.GetFields() {
		assert.NotEqual(t, "optional", c.GetName(), "a setting the message leaves out is not drawn")
	}

	for name, form := range map[string]struct {
		form func() (*pb.SettingField, error)
		msg  proto.Message
	}{
		"RootFolder": {RootFolders.SettingsForm, &pb.RootFolder{}}, "QualityProfile": {QualityProfiles.SettingsForm, &pb.QualityProfile{}},
		"MetadataProvider": {MetadataProviders.SettingsForm, &pb.MetadataProvider{}}, "ImportList": {ImportLists.SettingsForm, &pb.ImportList{}},
		"Indexer": {Indexers.SettingsForm, &pb.Indexer{}}, "IndexerProxy": {IndexerProxies.SettingsForm, &pb.IndexerProxy{}},
		"DownloadClient": {DownloadClients.SettingsForm, &pb.DownloadClient{}}, "SubtitleProvider": {SubtitleProviders.SettingsForm, &pb.SubtitleProvider{}},
		"SubtitleProfile": {SubtitleProfiles.SettingsForm, &pb.SubtitleProfile{}}, "TranscodeProfile": {TranscodeProfiles.SettingsForm, &pb.TranscodeProfile{}},
		"IptvProvider": {IptvProviders.SettingsForm, &pb.IptvProvider{}}, "IptvChannel": {IptvChannels.SettingsForm, &pb.IptvChannel{}},
		"Model": {Models.SettingsForm, &pb.Model{}},
	} {
		got, err := form.form()
		require.NoError(t, err, name)
		require.NotEmpty(t, got.GetFields(), name)
		fieldsAreTheMessages(t, got, form.msg.ProtoReflect().Descriptor(), name)
	}
}

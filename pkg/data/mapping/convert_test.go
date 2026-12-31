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
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// filler sets every JSON field of a value to something that is not its
// zero value and differs from its neighbours, so a field the mapping drops,
// or crosses with another, shows in what comes back.
type filler struct {
	n    int
	skip map[string]bool
}

func (f *filler) fill(v reflect.Value, path string) {
	f.n++
	switch v.Type() {
	case timeType:
		v.Set(reflect.ValueOf(metav1.NewTime(time.Unix(1_790_000_000+int64(f.n)*3600, 0).UTC())))
		return
	case durationType:
		v.Set(reflect.ValueOf(metav1.Duration{Duration: time.Duration(f.n) * time.Minute}))
		return
	case quantityType:
		v.Set(reflect.ValueOf(resource.MustParse(fmt.Sprintf("%dMi", f.n))))
		return
	case localRefType:
		v.Set(reflect.ValueOf(corev1.LocalObjectReference{Name: fmt.Sprintf("ref%d", f.n)}))
		return
	}
	switch v.Kind() {
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		f.n--
		f.fill(v.Elem(), path)
	case reflect.Struct:
		for _, g := range goFields(v.Type()) {
			at := path + "." + g.json
			if f.skip[strings.TrimPrefix(at, ".")] || neverExposed[g.json] {
				continue
			}
			f.fill(v.FieldByIndex(g.index), at)
		}
	case reflect.String:
		if t := enums[v.Type()]; t != nil {
			names := make([]string, 0, len(t.number))
			for name := range t.number {
				names = append(names, name)
			}
			sort.Strings(names)
			v.SetString(names[f.n%len(names)])
			return
		}
		v.SetString(fmt.Sprintf("v%d", f.n))
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(int64(f.n))
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		v.SetUint(uint64(f.n))
	case reflect.Slice:
		if v.Type().Elem().Kind() == reflect.Uint8 {
			v.SetBytes([]byte(fmt.Sprintf("b%d", f.n)))
			return
		}
		v.Set(reflect.MakeSlice(v.Type(), 2, 2))
		f.fill(v.Index(0), path)
		f.fill(v.Index(1), path)
	case reflect.Map:
		v.Set(reflect.MakeMap(v.Type()))
		el := reflect.New(v.Type().Elem()).Elem()
		f.fill(el, path)
		v.SetMapIndex(reflect.ValueOf(fmt.Sprintf("k%d", f.n)).Convert(v.Type().Key()), el)
	default:
		panic(fmt.Sprintf("filler: %s at %s", v.Type(), path))
	}
}

func asJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	return string(raw)
}

// held holds one settings kind to its message: the message has a field for
// every field of the kind's spec and status but the ones the kind lists as
// left out, and none the kind has not; and a spec with every field set
// comes back from its message as it went in, as a status does from the
// message's state.
func held[T any, PT Object[T], M proto.Message](t *testing.T, k Kind[T, PT, M]) {
	t.Helper()
	t.Run(k.GVK.Kind, func(t *testing.T) {
		unexposed, problems := k.Check()
		assert.Empty(t, problems)
		want := append([]string{}, k.Unexposed...)
		sort.Strings(want)
		if unexposed == nil {
			unexposed = []string{}
		}
		assert.Equal(t, want, unexposed, "what the message leaves out is what the kind lists")

		skip := map[string]bool{}
		for _, p := range k.Unexposed {
			skip[p] = true
		}
		obj := PT(new(T))
		v := reflect.ValueOf(obj).Elem()
		(&filler{skip: skip}).fill(v.FieldByName("Spec"), "spec")
		if st := v.FieldByName("Status"); st.IsValid() {
			(&filler{n: 500, skip: skip}).fill(st, "status")
		}
		obj.SetName("named")
		obj.SetResourceVersion("7")
		msg := k.Message(obj)
		assert.Equal(t, "named", ID(msg))
		assert.Equal(t, "7", Version(msg))

		back := PT(new(T))
		require.NoError(t, k.Apply(msg, back))
		bv := reflect.ValueOf(back).Elem()
		assert.JSONEq(t, asJSON(t, v.FieldByName("Spec").Interface()), asJSON(t, bv.FieldByName("Spec").Interface()), "the spec, there and back")
		if st := bv.FieldByName("Status"); st.IsValid() {
			assert.True(t, st.IsZero(), "a message's state is not applied")
		}

		if fd := msg.ProtoReflect().Descriptor().Fields().ByName(fieldState); fd != nil {
			status := reflect.New(v.FieldByName("Status").Type()).Elem()
			require.NoError(t, fromMessage(msg.ProtoReflect().Get(fd).Message(), status, k.ofState()))
			// What is lifted beside the state comes back from where it was put.
			byName := messageFields(msg.ProtoReflect().Descriptor())
			for _, json := range k.Lifted {
				into, ok := statusField(status, json)
				require.True(t, ok, json)
				require.NoError(t, getField(msg.ProtoReflect(), find(byName, json, nil), into))
			}
			assert.JSONEq(t, asJSON(t, v.FieldByName("Status").Interface()), asJSON(t, status.Interface()), "the status, there and back")
		}

		// The message of what came back is the message that went in.
		back.SetName("named")
		back.SetResourceVersion("7")
		if st := reflect.ValueOf(back).Elem().FieldByName("Status"); st.IsValid() {
			st.Set(v.FieldByName("Status"))
		}
		assert.True(t, proto.Equal(msg, k.Message(back)), "the message, there and back")
	})
}

// Every settings kind is held to its message (the design's §3A): a field
// added to a kind without its message field, or the other way, fails here.
func TestEverySettingsKindIsItsMessage(t *testing.T) {
	held(t, RootFolders)
	held(t, PlexCollections)
	held(t, PlexHubLayouts)
	held(t, PlexUsers)
	held(t, PlexInvites)
	held(t, PlexSharings)
	held(t, PlexServers)
	held(t, PlexLibraries)
	held(t, QualityProfiles)
	held(t, DelayProfiles)
	held(t, TranscodeProfiles)
	held(t, SubtitleProfiles)
	held(t, OverlayProfiles)
	held(t, MetadataProviders)
	held(t, SubtitleProviders)
	held(t, ImportLists)
	held(t, ImportExclusions)
	held(t, BacklogSearches)
	held(t, LibraryScans)
	held(t, Indexers)
	held(t, IndexerDefinitions)
	held(t, IndexerProxies)
	held(t, DownloadClients)
	held(t, Searches)
	held(t, Movies)
	held(t, Shows)
	held(t, Episodes)
	held(t, Artists)
	held(t, Albums)
	held(t, Authors)
	held(t, Books)
	held(t, Audiobooks)
	held(t, Comics)
	held(t, Issues)
	held(t, IptvProviders)
	held(t, IptvChannels)
	held(t, Models)
}

// The mapping by name, shown on a root folder: a reference loses its Ref,
// an enum is its value's name, a pointer is a field with presence, a
// struct a message, a map a map, a time a Timestamp.
func TestAKindIsMappedToItsMessageByName(t *testing.T) {
	scanned := metav1.NewTime(time.Date(2026, 12, 1, 4, 0, 0, 0, time.UTC))
	rf := &catalogv1.RootFolder{
		ObjectMeta: metav1.ObjectMeta{Name: "tv", ResourceVersion: "12", CreationTimestamp: scanned},
		Spec: catalogv1.RootFolderSpec{
			Path: "/data/media/tv", Kind: catalogv1.RootFolderKindSeries, MinFreeBytes: 50 << 30,
			Defaults: catalogv1.RootDefaults{
				QualityProfileRef: "hd", Monitored: ptr.To(false), SeriesType: catalogv1.SeriesTypeAnime,
				Anime: &catalogv1.AnimeDefaults{QualityProfileRef: "anime", RootFolderRef: "anime"}, Tags: []string{"a", "b"},
			},
			Naming: catalogv1.NamingSpec{
				Dialect: catalogv1.NamingDialectPlex, ColonReplacement: catalogv1.ColonReplacementSpaceDashSpace,
				Overrides: map[string]string{catalogv1.NamingTokenEpisodeFile: "{series} - {episode}"}, WriteNFO: ptr.To(true),
			},
			Permissions: catalogv1.Perms{Group: ptr.To(int64(0))},
		},
		Status: catalogv1.RootFolderStatus{
			ObservedGeneration: 4, Accessible: true, FreeBytes: 1 << 40, ItemCount: 509, LastScannedAt: &scanned,
			Conditions: []metav1.Condition{{Type: "Ready", Status: metav1.ConditionFalse, Reason: "Unreachable", Message: "the mount is gone", LastTransitionTime: scanned}},
		},
	}
	got := RootFolders.Message(rf)
	want := &pb.RootFolder{
		Id: "tv", Path: "/data/media/tv", Kind: pb.RootFolderKind_ROOT_FOLDER_KIND_SERIES, MinFreeBytes: 50 << 30,
		Defaults: &pb.RootFolderDefaults{
			QualityProfile: "hd", Monitored: ptr.To(false), SeriesType: pb.SeriesType_SERIES_TYPE_ANIME,
			Anime: &pb.AnimeDefaults{QualityProfile: "anime", RootFolder: "anime"}, Tags: []string{"a", "b"},
		},
		Naming: &pb.Naming{
			Dialect: pb.NamingDialect_NAMING_DIALECT_PLEX, ColonReplacement: pb.ColonReplacement_COLON_REPLACEMENT_SPACE_DASH_SPACE,
			Overrides: map[string]string{"episodeFile": "{series} - {episode}"}, WriteNfo: ptr.To(true),
		},
		Permissions: &pb.Permissions{Group: ptr.To(int64(0))},
		State: &pb.RootFolderState{
			Accessible: true, FreeBytes: 1 << 40, ItemCount: 509, LastScannedAt: timestamppb.New(scanned.Time),
			Conditions: []*pb.Condition{{
				Type: "Ready", Status: pb.ConditionStatus_CONDITION_STATUS_FALSE, Reason: "Unreachable",
				Message: "the mount is gone", LastTransitionTime: timestamppb.New(scanned.Time),
			}},
		},
		CreatedAt: timestamppb.New(scanned.Time), Version: "12",
	}
	assert.True(t, proto.Equal(want, got), "got %v", got)
	assert.Nil(t, got.GetRecycleBin(), "a part with nothing set is not sent")
	assert.Nil(t, got.GetNaming().RenameFiles, "a setting left to its default is unset, not false")

	// And back: the message's settings are the spec's, an unset one
	// cleared, a state ignored.
	edited := proto.Clone(want).(*pb.RootFolder)
	edited.Defaults.Monitored, edited.Defaults.Anime, edited.Naming.Overrides, edited.MinFreeBytes = nil, nil, nil, 0
	edited.Defaults.Tags = nil
	edited.Naming.RenameFiles = ptr.To(false)
	edited.State = &pb.RootFolderState{Accessible: false, ItemCount: 1}
	into := rf.DeepCopy()
	require.NoError(t, RootFolders.Apply(edited, into))
	assert.Nil(t, into.Spec.Defaults.Monitored)
	assert.Nil(t, into.Spec.Defaults.Anime)
	assert.Nil(t, into.Spec.Naming.Overrides)
	assert.Nil(t, into.Spec.Defaults.Tags)
	assert.Zero(t, into.Spec.MinFreeBytes)
	assert.Equal(t, ptr.To(false), into.Spec.Naming.RenameFiles, "false is set, not left to the default")
	assert.Equal(t, ptr.To(int64(0)), into.Spec.Permissions.Group, "group 0 is a group")
	assert.Equal(t, catalogv1.SeriesTypeAnime, into.Spec.Defaults.SeriesType)
	assert.Equal(t, rf.Status, into.Status, "the state of a message is not written")

	edited.Kind = pb.RootFolderKind(77)
	err := RootFolders.Apply(edited, into)
	assert.True(t, apierrors.IsBadRequest(err), "a number that is no value of an enum is refused: %v", err)

	made, err := RootFolders.New(want, "media")
	require.NoError(t, err)
	assert.Equal(t, "RootFolder", made.Kind)
	assert.Equal(t, "media/tv", made.Namespace+"/"+made.Name)
	assert.Equal(t, rf.Spec, made.Spec)
	_, err = RootFolders.New(&pb.RootFolder{Path: "/x"}, "media")
	assert.True(t, apierrors.IsBadRequest(err), "a new object names its id: %v", err)
}

// Copying from a message is an overlay: a field of the kind the message
// has none for is left as it is, where a field the message leaves unset is
// cleared.
func TestApplyingAMessageKeepsWhatItDoesNotExpose(t *testing.T) {
	type inner struct {
		Field   string `json:"field"`
		Private string `json:"private"`
	}
	type spec struct {
		Field      string `json:"field"`
		Descending bool   `json:"descending"`
		Hidden     string `json:"hidden"`
		Skipped    string `json:"-"`
		Nested     inner  `json:"nested"`
	}
	got := spec{Field: "year", Descending: true, Hidden: "kept", Skipped: "kept", Nested: inner{Field: "x", Private: "kept"}}
	require.NoError(t, fromMessage((&pb.PlexSort{Field: "title"}).ProtoReflect(), reflect.ValueOf(&got).Elem(), nil))
	assert.Equal(t, spec{Field: "title", Hidden: "kept", Skipped: "kept", Nested: inner{Field: "x", Private: "kept"}}, got)

	// A message's own fields (its id, its state, ...) are not a spec's,
	// though a spec has a field of the name.
	type named struct {
		ID      string `json:"id"`
		Version string `json:"version"`
		Path    string `json:"path"`
	}
	own := named{ID: "the spec's", Version: "the spec's"}
	require.NoError(t, fromMessage((&pb.RootFolder{Id: "tv", Version: "9", Path: "/tv"}).ProtoReflect(), reflect.ValueOf(&own).Elem(), reservedFields))
	assert.Equal(t, named{ID: "the spec's", Version: "the spec's", Path: "/tv"}, own)
	out := &pb.RootFolder{}
	toMessage(reflect.ValueOf(own), out.ProtoReflect(), reservedFields)
	assert.True(t, proto.Equal(&pb.RootFolder{Path: "/tv"}, out), "%v", out)

	unexposed, problems := Check(reflect.TypeFor[spec](), (&pb.PlexSort{}).ProtoReflect().Descriptor(), "spec.", nil)
	assert.Equal(t, []string{"spec.hidden", "spec.nested"}, unexposed)
	assert.Empty(t, problems)
}

// Check names every way a kind and a message do not fit: a pointer with no
// presence, an enum that is not registered, a type that is another, a
// message field the kind has none for.
func TestCheckNamesWhatDoesNotFit(t *testing.T) {
	type unregistered string
	type spec struct {
		Path         *string           `json:"path"`         // a plain string in the message
		Kind         unregistered      `json:"kind"`         // an enum in the message
		MinFreeBytes string            `json:"minFreeBytes"` // an int64 in the message
		ScanSchedule []string          `json:"scanSchedule"` // one string in the message
		Naming       map[string]string `json:"naming"`       // a message in the message
		Dialect      catalogv1.NamingDialect
	}
	_, problems := Check(reflect.TypeFor[spec](), (&pb.RootFolder{}).ProtoReflect().Descriptor(), "spec.", reservedFields)
	joined := strings.Join(problems, "\n")
	for _, want := range []string{
		"spec.path: a pointer in the kind needs an optional field",
		"spec.kind: mapping.unregistered is not registered as enum RootFolderKind",
		"spec.minFreeBytes: a int64 in the message, string in the kind",
		"spec.scanSchedule: []string in the kind, one value in the message",
		"spec.naming: map[string]string in the kind, one value in the message",
		"RootFolder.defaults: no field of spec is it",
	} {
		assert.Contains(t, joined, want)
	}
	assert.NotContains(t, joined, "RootFolder.state", "a reserved field is not the spec's")

	type narrow struct {
		Dialect   catalogv1.ColonReplacement `json:"dialect"`
		ItemCount int64                      `json:"itemCount"`
	}
	_, problems = Check(reflect.TypeFor[narrow](), (&pb.Naming{}).ProtoReflect().Descriptor(), "", nil)
	assert.Contains(t, strings.Join(problems, "\n"), "dialect: v1alpha1.ColonReplacement is registered as enum ColonReplacement, and the field is NamingDialect")
	_, problems = Check(reflect.TypeFor[narrow](), (&pb.RootFolderState{}).ProtoReflect().Descriptor(), "", nil)
	assert.Contains(t, strings.Join(problems, "\n"), "itemCount: int64 in the kind does not fit a int32")
}

// An enum registered by name stands for the enum value of each of its
// values' names, whatever their case.
func TestAnEnumIsRegisteredByItsValuesNames(t *testing.T) {
	assert.Equal(t, "spaceDashSpace", EnumName[catalogv1.ColonReplacement](pb.ColonReplacement_COLON_REPLACEMENT_SPACE_DASH_SPACE))
	assert.Equal(t, "True", EnumName[metav1.ConditionStatus](pb.ConditionStatus_CONDITION_STATUS_TRUE))
	assert.Equal(t, "series", RootFolderKindName(pb.RootFolderKind_ROOT_FOLDER_KIND_SERIES))
	assert.Empty(t, RootFolderKindName(pb.RootFolderKind_ROOT_FOLDER_KIND_UNSPECIFIED))
	assert.Empty(t, RootFolderKindName(pb.RootFolderKind(77)))
	assert.Panics(t, func() { enum[catalogv1.PlexMatch, pb.PlexMatch](catalogv1.PlexMatchAll) }, "a value of the enum with no value of the type")
	assert.Panics(t, func() { enum[catalogv1.PlexMatch, pb.PlexMatch](catalogv1.PlexMatchAll, "some") }, "a value of the type that is none of the enum")
	enum[catalogv1.PlexMatch, pb.PlexMatch](catalogv1.PlexMatchAll, catalogv1.PlexMatchAny)
}

func TestTheHubsResetIsTheAnnotationClusterPlexActsOn(t *testing.T) {
	patch, err := HubsResetPatch(time.Unix(1796200000, 0))
	require.NoError(t, err)
	assert.JSONEq(t, `{"metadata":{"annotations":{"catalog.clustarr.io/hubs-reset":"2026-12-02T08:26:40Z"}},"spec":{"hubs":null}}`, string(patch))
}

// A mask names a part of a setting that is a message by a dotted path:
// those parts are set from the message and the rest of the setting kept,
// so the Edit dialog changes an author's filters without the popularity
// floor it has no control for. A name of the whole wins over its parts; a
// part of what has no parts, and a part that is not there, are refused.
func TestAMaskNamesPartsOfASetting(t *testing.T) {
	floor := resource.MustParse("5")
	stored := func() *catalogv1.Author {
		return &catalogv1.Author{Spec: catalogv1.AuthorSpec{
			OpenLibraryID: "OL1A", QualityProfileRef: "ebook", RootFolderRef: "books", Monitored: ptr.To(true),
			MetadataProfile: catalogv1.BookMetadataProfile{MinPopularity: &floor, MinPages: 100, AllowedLanguages: []string{"en"}},
		}}
	}
	msg := &pb.Author{Id: "le-guin", Monitored: ptr.To(false), MetadataProfile: &pb.BookMetadataProfile{MinPages: 50, SkipMissingDate: true}}

	obj := stored()
	require.NoError(t, Authors.ApplyMasked(msg, obj, []string{"metadata_profile.min_pages", "metadata_profile.skip_missing_date"}))
	mp := obj.Spec.MetadataProfile
	assert.Equal(t, int32(50), mp.MinPages)
	assert.True(t, mp.SkipMissingDate)
	require.NotNil(t, mp.MinPopularity, "a part the mask does not name is kept")
	assert.Equal(t, "5", mp.MinPopularity.String())
	assert.Equal(t, []string{"en"}, mp.AllowedLanguages)
	assert.Equal(t, ptr.To(true), obj.Spec.Monitored, "a setting the mask does not name is kept")

	obj = stored()
	require.NoError(t, Authors.ApplyMasked(msg, obj, []string{"metadata_profile.min_pages", "metadata_profile"}))
	assert.Nil(t, obj.Spec.MetadataProfile.MinPopularity, "the whole named, the whole is replaced")
	assert.Empty(t, obj.Spec.MetadataProfile.AllowedLanguages)

	for _, path := range []string{"monitored.value", "metadata_profile.nothing", "state.path", "metadata_profile.allowed_languages.x"} {
		err := Authors.ApplyMasked(msg, stored(), []string{path})
		assert.True(t, apierrors.IsBadRequest(err), "%s: %v", path, err)
	}
}

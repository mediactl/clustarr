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

package forms_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/ui/actions"
	"github.com/mediactl/clustarr/ui/forms"
	"github.com/mediactl/clustarr/ui/schema"
)

func rootOf(t *testing.T, k forms.Kind) *schema.Field {
	t.Helper()
	form, ok := mapping.SettingsForms[k.Message]
	require.True(t, ok, "the data service serves no form of %s", k.Message)
	f, err := form()
	require.NoError(t, err)
	return schema.FromForm(f)
}

func kind(t *testing.T, slug string) forms.Kind {
	t.Helper()
	k, ok := forms.Lookup(slug)
	require.True(t, ok, slug)
	return k
}

func section(t *testing.T, f *forms.Form, title string) forms.Section {
	t.Helper()
	for _, s := range f.Sections {
		if s.Title == title {
			return s
		}
	}
	titles := make([]string, 0, len(f.Sections))
	for _, s := range f.Sections {
		titles = append(titles, s.Title)
	}
	require.Failf(t, "no section", "%q not among %v", title, titles)
	return forms.Section{}
}

func control(t *testing.T, s forms.Section, name string) forms.Control {
	t.Helper()
	for _, c := range s.Controls {
		if c.Name == name {
			return c
		}
	}
	names := make([]string, 0, len(s.Controls))
	for _, c := range s.Controls {
		names = append(names, c.Name)
	}
	require.Failf(t, "no control", "%q not among %v in %q", name, names, s.Title)
	return forms.Control{}
}

// Every kind the Settings page configures has a form definition, in the
// page's order, and every path an overlay names exists in that kind's CRD
// schema -- an overlay typo would otherwise silently drop a field.
func TestEveryConfigKindHasAnOverlayWhosePathsExist(t *testing.T) {
	require.Len(t, forms.Kinds(), len(actions.ConfigKinds()))
	for i, ck := range actions.ConfigKinds() {
		k := forms.Kinds()[i]
		require.Equal(t, ck, k.ConfigKind, "the forms follow actions.ConfigKinds' order")
		require.NotEmpty(t, k.Title)
		require.NotEmpty(t, k.Singular)
		require.NotEmpty(t, k.Groups, "%s has groups", k.Slug)
		root := rootOf(t, k)
		for _, g := range k.Groups {
			require.NotEmpty(t, g.Title, "%s: a group has a title", k.Slug)
			for _, p := range g.Paths {
				require.NotNil(t, root.Lookup(p), "%s: group %q names %q, which the CRD has not", k.Slug, g.Title, p)
			}
			// a group may depend on the kind's Choice, which the CRD has not
			if g.When != nil && (k.Choice == nil || g.When.Path != k.Choice.ControlName()) {
				require.NotNil(t, root.Lookup(g.When.Path), "%s: group %q shows when %q, which the CRD has not", k.Slug, g.Title, g.When.Path)
			}
		}
		for _, p := range k.Hidden {
			require.NotNil(t, root.Lookup(p), "%s hides %q, which the CRD has not", k.Slug, p)
		}
		for p := range k.Labels {
			require.NotNil(t, root.Lookup(p), "%s labels %q, which the CRD has not", k.Slug, p)
		}
		for p, ref := range k.Refs {
			f := root.Lookup(p)
			require.NotNil(t, f, "%s: ref %q", k.Slug, p)
			require.Equal(t, schema.TypeString, f.Type, "%s: a ref field is a string", k.Slug)
			require.NotEmpty(t, ref)
		}
		for _, s := range k.Secrets {
			f := root.Lookup(s.Path)
			require.NotNil(t, f, "%s: secret at %q", k.Slug, s.Path)
			require.Equal(t, schema.TypeObject, f.Type)
			require.NotNil(t, f.Lookup("name"), "%s: %q is a LocalObjectReference", k.Slug, s.Path)
			require.NotEmpty(t, s.Keys)
		}
		for _, p := range k.ReadOnlyOnEdit {
			require.NotNil(t, root.Lookup(p), "%s: read-only %q", k.Slug, p)
		}
		// Every kind builds an empty form and one from a nil spec.
		f := forms.Build(k, root, nil, nil, forms.ModeNew)
		require.NotEmpty(t, f.Sections)
	}
}

// The download-client form: the overlay's groups in order, each control
// typed from the schema and filled from the object, the torrent and usenet
// groups conditional on the protocol, providers as rows with credentials,
// workload plumbing hidden, and whatever the overlay did not place in an
// Other section at the end.
func TestBuildRendersTheDownloadClientForm(t *testing.T) {
	k := kind(t, "downloadclients")
	root := rootOf(t, k)
	spec := map[string]any{
		"protocol":   "usenet",
		"enabled":    false,
		"priority":   int64(5),
		"categories": map[string]any{"movie": "films"},
		"usenet": map[string]any{
			"providers": []any{
				map[string]any{"name": "eweka", "host": "news.eweka.nl", "port": int64(563), "tls": true, "secretRef": map[string]any{"name": "eweka-creds"}},
			},
			"postProcess": map[string]any{"cleanupPatterns": []any{"*.nfo", "*.sfv"}},
		},
	}
	f := forms.Build(k, root, spec, nil, forms.ModeEdit)
	require.Equal(t, forms.ModeEdit, f.Mode)
	require.Equal(t, k.Slug, f.Kind.Slug)

	client := section(t, f, "Client")
	protocol := control(t, client, "protocol")
	require.Equal(t, forms.ControlSelect, protocol.Type)
	require.Equal(t, "usenet", protocol.Value)
	require.True(t, protocol.Required)
	require.True(t, protocol.ReadOnly, "protocol is immutable: read-only on edit")
	require.Equal(t, []forms.Option{{Value: "torrent", Label: "Torrent"}, {Value: "usenet", Label: "Usenet"}, {Value: "direct", Label: "Direct"}}, protocol.Options)
	enabled := control(t, client, "enabled")
	require.Equal(t, forms.ControlCheckbox, enabled.Type)
	require.False(t, enabled.Checked)
	require.Equal(t, "Enabled", enabled.Label)
	priority := control(t, client, "priority")
	require.Equal(t, forms.ControlNumber, priority.Type)
	require.Equal(t, "5", priority.Value)
	require.InDelta(t, 1, *priority.Min, 0)
	require.InDelta(t, 50, *priority.Max, 0)
	require.Contains(t, priority.Help, "Priority orders clients")
	categories := control(t, client, "categories")
	require.Equal(t, forms.ControlMap, categories.Type)
	require.Equal(t, []forms.Pair{{Key: "movie", Value: "films"}}, categories.Pairs)

	torrent := section(t, f, "Torrent")
	require.Equal(t, &forms.When{Path: "protocol", Values: []string{"torrent"}}, torrent.When)
	port := control(t, torrent, "torrent.listenPort")
	require.Equal(t, forms.ControlNumber, port.Type)
	require.Equal(t, "", port.Value, "unset on this object")
	require.Equal(t, "42069", port.Placeholder, "the schema default shows as the placeholder")
	require.Equal(t, "Listen port", port.Label)
	require.Equal(t, "Enable DHT", control(t, torrent, "torrent.enableDHT").Label)
	ratio := control(t, torrent, "torrent.seed.ratio")
	require.Equal(t, forms.ControlText, ratio.Type, "a quantity is typed as text")

	usenet := section(t, f, "Usenet")
	require.Equal(t, &forms.When{Path: "protocol", Values: []string{"usenet"}}, usenet.When)
	providers := control(t, usenet, "usenet.providers")
	require.Equal(t, forms.ControlRows, providers.Type)
	require.Len(t, providers.Rows, 1)
	row := providers.Rows[0]
	require.Equal(t, 0, row.Index)
	host := control(t, forms.Section{Controls: row.Controls}, "usenet.providers.0.host")
	require.Equal(t, "news.eweka.nl", host.Value)
	require.True(t, host.Required)
	require.Equal(t, forms.ControlNumber, control(t, forms.Section{Controls: row.Controls}, "usenet.providers.0.port").Type)
	require.True(t, control(t, forms.Section{Controls: row.Controls}, "usenet.providers.0.tls").Checked)
	secretName := control(t, forms.Section{Controls: row.Controls}, "usenet.providers.0.secretRef.name")
	require.Equal(t, forms.ControlText, secretName.Type)
	require.Equal(t, "eweka-creds", secretName.Value)
	user := control(t, forms.Section{Controls: row.Controls}, "__secret.usenet.providers.0.secretRef.username")
	require.Equal(t, forms.ControlPassword, user.Type)
	require.Equal(t, "", user.Value, "a credential is never read back")
	require.Equal(t, "Username", user.Label)
	require.True(t, user.Required)
	require.Equal(t, forms.ControlPassword, control(t, forms.Section{Controls: row.Controls}, "__secret.usenet.providers.0.secretRef.password").Type)
	require.NotEmpty(t, providers.Template, "a row template for the Add button")
	require.Equal(t, "usenet.providers.__i__.host", control(t, forms.Section{Controls: providers.Template}, "usenet.providers.__i__.host").Name)
	patterns := control(t, usenet, "usenet.postProcess.cleanupPatterns")
	require.Equal(t, forms.ControlLines, patterns.Type)
	require.Equal(t, []string{"*.nfo", "*.sfv"}, patterns.Lines)

	for _, s := range f.Sections {
		for _, c := range s.Controls {
			require.False(t, strings.HasPrefix(c.Name, "resources"), "workload plumbing stays a YAML concern: %s", c.Name)
			require.False(t, strings.HasPrefix(c.Name, "nodeSelector"), c.Name)
			require.False(t, strings.HasPrefix(c.Name, "tolerations"), c.Name)
		}
	}
	last := f.Sections[len(f.Sections)-1]
	require.NotEqual(t, "Other", last.Title, "the download-client overlay places every field it shows")
}

// A new form has no values, secret inputs still render, an immutable field
// is editable, and the Other section collects what an overlay left out.
func TestBuildNewFormAndTheOtherSection(t *testing.T) {
	k := kind(t, "downloadclients")
	root := rootOf(t, k)
	f := forms.Build(k, root, nil, nil, forms.ModeNew)
	require.False(t, control(t, section(t, f, "Client"), "protocol").ReadOnly)
	require.Empty(t, control(t, section(t, f, "Usenet"), "usenet.providers").Rows)

	// A kind with a deliberately sparse overlay puts the rest under More settings.
	sparse := k
	sparse.Groups = []forms.Group{{Title: "Client", Paths: []string{"protocol"}}}
	sparse.Hidden = nil
	f = forms.Build(sparse, root, nil, nil, forms.ModeNew)
	other := section(t, f, "More settings")
	require.NotEmpty(t, control(t, other, "enabled").Name)
	require.NotEmpty(t, control(t, other, "torrent.listenPort").Name, "an object's children are expanded")
	require.Equal(t, "More settings", f.Sections[len(f.Sections)-1].Title)
	_, has := lookupControl(f, "protocol", "More settings")
	require.False(t, has, "a placed field is not repeated")
}

func lookupControl(f *forms.Form, name, title string) (forms.Control, bool) {
	for _, s := range f.Sections {
		if s.Title != title {
			continue
		}
		for _, c := range s.Controls {
			if c.Name == name {
				return c, true
			}
		}
	}
	return forms.Control{}, false
}

// Reference fields take their choices from live objects; a missing list
// leaves a plain text input so the form still works without a cluster.
func TestBuildFillsReferenceChoices(t *testing.T) {
	k := kind(t, "rootfolders")
	root := rootOf(t, k)
	choices := forms.Choices{forms.RefQualityProfiles: {{Value: "hd-bluray-web", Label: "hd-bluray-web"}, {Value: "web-1080p", Label: "web-1080p"}}}
	f := forms.Build(k, root, map[string]any{"defaults": map[string]any{"qualityProfileRef": "web-1080p"}}, choices, forms.ModeEdit)
	qp := control(t, section(t, f, "Defaults for new items"), "defaults.qualityProfileRef")
	require.Equal(t, forms.ControlSelect, qp.Type)
	require.Equal(t, "web-1080p", qp.Value)
	require.Equal(t, []forms.Option{{Value: "", Label: forms.NoneLabel}, {Value: "hd-bluray-web", Label: "hd-bluray-web"}, {Value: "web-1080p", Label: "web-1080p"}}, qp.Options)
	f = forms.Build(k, root, nil, nil, forms.ModeNew)
	require.Equal(t, forms.ControlText, control(t, section(t, f, "Defaults for new items"), "defaults.qualityProfileRef").Type)

	path := control(t, section(t, f, "Folder"), "path")
	require.True(t, path.Required)
	require.False(t, path.ReadOnly)
	require.True(t, control(t, section(t, forms.Build(k, root, map[string]any{"path": "/data/media/movies"}, nil, forms.ModeEdit), "Folder"), "path").ReadOnly)
}

// The RootFolder form's Naming group carries the probe-driven naming
// design's renameFiles switch (§5): a checkbox, labelled, defaulting to the
// CRD's off (false) with no spec value and reflecting a spec value of true.
func TestBuildRendersTheRootFolderRenameFilesSwitch(t *testing.T) {
	k := kind(t, "rootfolders")
	root := rootOf(t, k)

	f := forms.Build(k, root, nil, nil, forms.ModeNew)
	c := control(t, section(t, f, "Naming"), "naming.renameFiles")
	require.Equal(t, forms.ControlCheckbox, c.Type)
	require.Equal(t, "Rename files to their canonical names", c.Label)
	require.False(t, c.Checked, "off by default (CRD default false)")

	f = forms.Build(k, root, map[string]any{"naming": map[string]any{"renameFiles": true}}, nil, forms.ModeEdit)
	require.True(t, control(t, section(t, f, "Naming"), "naming.renameFiles").Checked)
}

// Ensure fixes what a form cannot express: a torrent client needs an
// empty torrent object for the CRD's rule, and never a usenet one.
func TestEnsureCompletesADownloadClientSpec(t *testing.T) {
	k := kind(t, "downloadclients")
	spec := map[string]any{"protocol": "torrent", "usenet": map[string]any{"preCheck": true}}
	k.Ensure(spec)
	require.Equal(t, map[string]any{"protocol": "torrent", "torrent": map[string]any{}}, spec)
	spec = map[string]any{"protocol": "usenet", "torrent": map[string]any{"listenPort": int64(1)}}
	k.Ensure(spec)
	require.Equal(t, map[string]any{"protocol": "usenet", "usenet": map[string]any{}}, spec)
	// A direct client is its own sub-object and one engine: a count typed
	// before the protocol was changed does not reach the CRD's rule.
	spec = map[string]any{"protocol": "direct", "replicas": int64(2), "usenet": map[string]any{"preCheck": true}, "torrent": map[string]any{}}
	k.Ensure(spec)
	require.Equal(t, map[string]any{"protocol": "direct", "direct": map[string]any{}}, spec)
	spec = map[string]any{"protocol": "torrent", "direct": map[string]any{"maxActive": int64(2)}}
	k.Ensure(spec)
	require.Equal(t, map[string]any{"protocol": "torrent", "torrent": map[string]any{}}, spec)
}

// TestBuildRendersTheDirectSection: a direct client's fields are one
// section the protocol shows, and it has no engine count to set.
func TestBuildRendersTheDirectSection(t *testing.T) {
	k := kind(t, "downloadclients")
	f := forms.Build(k, rootOf(t, k), map[string]any{"protocol": "direct", "direct": map[string]any{"maxActive": int64(3)}}, nil, forms.ModeEdit)
	direct := section(t, f, "Direct")
	require.Equal(t, &forms.When{Path: "protocol", Values: []string{"direct"}}, direct.When)
	require.Equal(t, "3", control(t, direct, "direct.maxActive").Value)
	require.Equal(t, "Largest file", control(t, direct, "direct.maxFileSize").Label)
	// a default is a placeholder, never in the label; every row has one help line
	for name, ph := range map[string]string{"direct.maxActive": "2", "direct.maxFileSize": "8Gi", "direct.sourceTimeout": "60s", "direct.stallTimeout": "30m"} {
		require.Equal(t, ph, control(t, direct, name).Placeholder, name)
	}
	for _, c := range direct.Controls {
		require.NotEmptyf(t, c.Help, "%s has a help line", c.Name)
	}
	require.Equal(t, forms.ControlText, control(t, direct, "direct.stallTimeout").Type)
	engines := section(t, f, "Engines")
	require.Equal(t, &forms.When{Path: "protocol", Values: []string{"direct"}, Not: true}, engines.When)
	for _, s := range f.Sections {
		require.NotEqual(t, "Other", s.Title, "every DownloadClient field is placed")
	}
}

// TestAnIndexersSourceShapesItsSpec: Library Genesis is the libgen
// sub-object and nothing of a tracker's, and a tracker carries no libgen;
// the CRD admits exactly one source.
func TestAnIndexersSourceShapesItsSpec(t *testing.T) {
	k := kind(t, "indexers")
	require.NotNil(t, k.Choice)
	require.Equal(t, "tracker", k.Choice.Current(map[string]any{}), "a new form opens on a tracker")
	require.Equal(t, "libgen", k.Choice.Current(map[string]any{"libgen": map[string]any{}}))

	spec := map[string]any{
		"definition": "1337x", "generic": map[string]any{"protocol": "usenet"}, "secretRef": map[string]any{"name": "x"},
		"settings": map[string]any{"sort": "created"}, "minimumSeeders": int64(2), "priority": int64(30), "downloadClientRef": "direct",
	}
	k.Choice.Shape(spec, "libgen")
	k.Ensure(spec)
	require.Equal(t, map[string]any{
		"libgen": map[string]any{}, "priority": int64(30), "downloadClientRef": "direct",
	}, spec, "and no base URL of the form's own: the address is the person's to give")

	spec = map[string]any{"libgen": map[string]any{"mirrors": []any{"https://shelf.xc"}}, "baseURL": "https://shelf.xb"}
	k.Choice.Shape(spec, "libgen")
	require.Equal(t, map[string]any{"libgen": map[string]any{"mirrors": []any{"https://shelf.xc"}}, "baseURL": "https://shelf.xb"}, spec, "a mirror given is kept")

	spec = map[string]any{"definition": "1337x", "libgen": map[string]any{}, "generic": map[string]any{"protocol": "torrent"}}
	k.Choice.Shape(spec, "tracker")
	k.Ensure(spec)
	require.Equal(t, map[string]any{"definition": "1337x"}, spec, "a tracker carries no libgen, and a definition no generic upstream")
}

// Humanize turns a JSON field name into a label.
func TestHumanize(t *testing.T) {
	for in, want := range map[string]string{
		"listenPort": "Listen port", "enableDHT": "Enable DHT", "baseURL": "Base URL", "maxUnverifiedBytes": "Max unverified bytes",
		"tls": "TLS", "crf": "CRF", "hdr10Plus": "HDR10 plus", "path": "Path", "requestsPerSecondMilli": "Requests per second milli",
		"qualityProfileRef": "Quality profile", "secretRef": "Secret", "downloadClientRef": "Download client", "apiPath": "API path",
	} {
		require.Equal(t, want, forms.Humanize(in), in)
	}
}

// The ImportList overlay (Import Lists page, 2026-09-24): the provider is
// which sub-object exists, which no schema field names, so the kind
// carries a Choice -- a synthetic select ahead of the groups that the
// provider sections and the Secret keys depend on, read off a stored spec
// on edit and applied to a decoded one on submit.
func TestBuildRendersTheImportListFormWithAProviderChoice(t *testing.T) {
	k := kind(t, "importlists")
	root := rootOf(t, k)
	spec := map[string]any{
		"kinds":     []any{"movie"},
		"trakt":     map[string]any{"listType": "watchlist"},
		"secretRef": map[string]any{"name": "trakt-creds"},
		"defaults":  map[string]any{"qualityProfileRef": "hd", "rootFolderRef": "movies"},
	}
	f := forms.Build(k, root, spec, forms.Choices{forms.RefRootFolders: {{Value: "movies", Label: "movies (/data/media/movies)"}}}, forms.ModeEdit)
	require.NotNil(t, k.Choice)
	require.Equal(t, "Provider", f.Sections[0].Title, "the choice comes first")
	choice := control(t, f.Sections[0], "__choice.provider")
	require.Equal(t, forms.ControlSelect, choice.Type)
	require.Equal(t, "trakt", choice.Value, "Current reads the variant off the stored spec")
	require.True(t, choice.ReadOnly, "the provider is fixed once created")
	var values []string
	for _, o := range choice.Options {
		values = append(values, o.Value)
	}
	require.Equal(t, []string{"trakt", "plex", "tmdb", "mdblist", "stevenLu", "imdbCSV", "custom", "letterboxd", "llm", "recommended", "arr"}, values)

	trakt := section(t, f, "Trakt")
	require.Equal(t, &forms.When{Path: "__choice.provider", Values: []string{"trakt"}}, trakt.When)
	require.Equal(t, "watchlist", control(t, trakt, "trakt.listType").Value)
	creds := section(t, f, "Credentials")
	require.Equal(t, "trakt-creds", control(t, creds, "secretRef.name").Value)
	clientID := control(t, creds, "__secret.secretRef.clientID")
	require.Equal(t, forms.ControlPassword, clientID.Type)
	require.Equal(t, &forms.When{Path: "__choice.provider", Values: []string{"trakt", "plex"}}, clientID.When)
	require.Equal(t, &forms.When{Path: "__choice.provider", Values: []string{"plex"}}, control(t, creds, "__secret.secretRef.token").When)
	// A Plex Home member's PIN is asked for only by a list of the Home's
	// managed members, and typed like any other secret.
	pins := control(t, creds, "__secret.secretRef.pins")
	require.Equal(t, forms.ControlPassword, pins.Type)
	require.Equal(t, "__choice.provider=plex&plex.accounts=managed", pins.When.Attr())
	defaults := section(t, f, "Defaults")
	rootFolder := control(t, defaults, "defaults.rootFolderRef")
	require.Equal(t, forms.ControlSelect, rootFolder.Type, "a root folder picker from live RootFolders")
	require.Equal(t, "movies", rootFolder.Value)
	for _, s := range f.Sections {
		require.NotEqual(t, "Other", s.Title, "every ImportList field is placed")
	}
}

func TestImportListChoiceShapesTheProvider(t *testing.T) {
	k := kind(t, "importlists")
	spec := map[string]any{"trakt": map[string]any{"listType": "watchlist"}, "tmdb": map[string]any{}, "kinds": []any{"movie"}}
	k.Choice.Shape(spec, "plex")
	require.Equal(t, map[string]any{"plex": map[string]any{}, "kinds": []any{"movie"}}, spec, "the chosen provider exists, the others are gone")
	require.Equal(t, "plex", k.Choice.Current(spec))
	require.Equal(t, "", k.Choice.Current(map[string]any{}))
	k.Choice.Shape(spec, "")
	require.Equal(t, map[string]any{"plex": map[string]any{}, "kinds": []any{"movie"}}, spec, "no choice leaves the spec alone")
}

// A Plex list's member names are its Home's managed members': turned back
// to its own account, the hidden field still posts the names it held, and
// they go with the choice (the CRD refuses names without managed).
func TestAPlexListKeepsItsMembersOnlyWhileItFollowsManagedMembers(t *testing.T) {
	k := kind(t, "importlists")
	managed := map[string]any{"plex": map[string]any{"accounts": "managed", "members": []any{"Robin"}}}
	k.Choice.Shape(managed, "plex")
	require.Equal(t, map[string]any{"plex": map[string]any{"accounts": "managed", "members": []any{"Robin"}}}, managed)

	for _, plex := range []map[string]any{
		{"accounts": "own", "members": []any{"Robin"}},
		{"members": []any{"Robin"}},
	} {
		spec := map[string]any{"plex": plex}
		k.Choice.Shape(spec, "plex")
		got, _ := spec["plex"].(map[string]any)
		require.NotContains(t, got, "members", "%v", plex)
	}
}

// TestAListsCollectionIsKeptOnlyWithATitle: the visibility checkboxes
// always decode to an object, so the form's collection title is its
// switch; an untitled one is no collection.
func TestAListsCollectionIsKeptOnlyWithATitle(t *testing.T) {
	k := kind(t, "importlists")
	untitled := map[string]any{"collection": map[string]any{"title": " ", "visibility": map[string]any{"home": false}}}
	k.Ensure(untitled)
	require.NotContains(t, untitled, "collection")
	titled := map[string]any{"collection": map[string]any{"title": "Best of", "visibility": map[string]any{"home": true}}}
	k.Ensure(titled)
	require.Contains(t, titled, "collection")

	f := forms.Build(k, rootOf(t, k), map[string]any{"llm": map[string]any{"prompt": "cozy mysteries", "limit": int64(5)}}, nil, forms.ModeEdit)
	require.Equal(t, "llm", f.Sections[0].Controls[0].Value, "the stored provider is chosen")
	llm := section(t, f, "AI (LLM)")
	require.Equal(t, "5", control(t, llm, "llm.limit").Value)
	prompt := control(t, llm, "llm.prompt")
	require.Equal(t, forms.ControlTextarea, prompt.Type, "a prompt is a paragraph")
	require.Equal(t, "cozy mysteries", prompt.Value)
	require.Equal(t, forms.ControlCheckbox, control(t, llm, "llm.freeform").Type)
	require.Equal(t, forms.ControlCheckbox, control(t, llm, "llm.ignoreHistory").Type)
	require.Equal(t, forms.ControlLines, control(t, llm, "llm.users").Type)
	require.Equal(t, "Collection title", control(t, section(t, f, "Plex collection"), "collection.title").Label)
}

// TestBuildRendersTheTorrentProxy: a torrent client's proxy is its own
// group in qBittorrent's words, and its credentials go through the Secret
// path, both optional (Mullvad's proxy takes none).
func TestBuildRendersTheTorrentProxy(t *testing.T) {
	k := kind(t, "downloadclients")
	spec := map[string]any{
		"protocol": "torrent",
		"torrent": map[string]any{"proxy": map[string]any{
			"host": "10.64.0.1", "port": int64(1080), "secretRef": map[string]any{"name": "mullvad"},
		}},
	}
	f := forms.Build(k, rootOf(t, k), spec, nil, forms.ModeEdit)

	proxy := section(t, f, "Proxy")
	require.Equal(t, &forms.When{Path: "protocol", Values: []string{"torrent"}}, proxy.When)
	require.Equal(t, "10.64.0.1", control(t, proxy, "torrent.proxy.host").Value)
	require.Equal(t, "1080", control(t, proxy, "torrent.proxy.port").Value)
	require.Equal(t, "Perform hostname lookup via proxy", control(t, proxy, "torrent.proxy.hostnameLookup").Label)
	require.Equal(t, "Use proxy for peer connections", control(t, proxy, "torrent.proxy.peerConnections").Label)
	require.Equal(t, "Proxy UDP traffic", control(t, proxy, "torrent.proxy.udp").Label)
	// No proxy type is no proxy: its settings are drawn, and host and port
	// required, only once a type is chosen (R6-settings-1).
	for _, name := range []string{"torrent.proxy.host", "torrent.proxy.port", "torrent.proxy.secretRef.name", "torrent.proxy.hostnameLookup", "torrent.proxy.dnsServer", "torrent.proxy.peerConnections", "torrent.proxy.udp"} {
		c := control(t, proxy, name)
		require.Falsef(t, shownFor(c.When, "torrent.proxy.type", ""), "%s with no proxy", name)
		require.Truef(t, shownFor(c.When, "torrent.proxy.type", "http"), "%s with an HTTP proxy", name)
	}
	require.True(t, control(t, proxy, "torrent.proxy.host").Required)
	require.True(t, control(t, proxy, "torrent.proxy.port").Required)
	require.Nil(t, control(t, proxy, "torrent.proxy.type").When, "the type is always drawn")
	user := control(t, proxy, "__secret.torrent.proxy.secretRef.username")
	require.False(t, user.Required, "a proxy may take no authentication")
	require.Equal(t, forms.ControlPassword, control(t, proxy, "__secret.torrent.proxy.secretRef.password").Type)
}

// TestEnsureDropsAProxyWithNoHost: the proxy's three switches post true
// whenever the form renders, so a torrent client saved without a proxy
// decoded as a proxy with no host or port, which the CRD refuses. A proxy
// without a host is no proxy -- and emptying the host is how one is removed.
func TestEnsureDropsAProxyWithNoHost(t *testing.T) {
	k := kind(t, "downloadclients")
	spec := map[string]any{"protocol": "torrent", "torrent": map[string]any{
		"listenPort": int64(42069),
		"proxy":      map[string]any{"hostnameLookup": true, "peerConnections": true, "udp": true},
	}}
	k.Ensure(spec)
	require.Equal(t, map[string]any{"protocol": "torrent", "torrent": map[string]any{"listenPort": int64(42069)}}, spec)

	kept := map[string]any{"protocol": "torrent", "torrent": map[string]any{
		"proxy": map[string]any{"host": "10.64.0.1", "port": int64(1080)},
	}}
	k.Ensure(kept)
	require.Contains(t, kept["torrent"], "proxy")
}

// spec.torrent.scratch and publishDir (2026-09-30) sit in a Storage group of
// their own, shown for a torrent client, with usenet's labels.
func TestBuildRendersTheTorrentStorage(t *testing.T) {
	k := kind(t, "downloadclients")
	spec := map[string]any{
		"protocol": "torrent",
		"torrent": map[string]any{
			"publishDir": "/data/torrents/complete",
			"scratch":    map[string]any{"path": "/data/torrents/incomplete"},
		},
	}
	f := forms.Build(k, rootOf(t, k), spec, nil, forms.ModeEdit)

	storage := section(t, f, "Storage")
	require.Equal(t, &forms.When{Path: "protocol", Values: []string{"torrent"}}, storage.When)
	require.Equal(t, "Publish directory", control(t, storage, "torrent.publishDir").Label)
	require.Equal(t, "/data/torrents/complete", control(t, storage, "torrent.publishDir").Value)
	require.Equal(t, "Scratch path", control(t, storage, "torrent.scratch.path").Label)
	require.Equal(t, "/data/torrents/incomplete", control(t, storage, "torrent.scratch.path").Value)
}

// IndexerProxy is a Settings kind (2026-09-30): type, host, port, timeout
// and optional credentials; the selector stays kubectl-only, since a proxy
// is attached by an Indexer's proxyRef.
func TestBuildRendersTheIndexerProxyForm(t *testing.T) {
	k := kind(t, "indexerproxies")
	spec := map[string]any{"type": "socks5", "host": "10.64.0.1", "port": int64(1080), "secretRef": map[string]any{"name": "vpn"}}
	f := forms.Build(k, rootOf(t, k), spec, nil, forms.ModeEdit)

	proxy := section(t, f, "Proxy")
	require.Equal(t, "socks5", control(t, proxy, "type").Value)
	require.Equal(t, "10.64.0.1", control(t, proxy, "host").Value)
	require.Equal(t, "1080", control(t, proxy, "port").Value)
	require.NotNil(t, control(t, proxy, "requestTimeout"))
	user := control(t, proxy, "__secret.secretRef.username")
	require.False(t, user.Required, "a proxy may take no authentication")
	require.Equal(t, forms.ControlPassword, control(t, proxy, "__secret.secretRef.password").Type)
	for _, sec := range f.Sections {
		for _, c := range sec.Controls {
			require.NotContains(t, c.Name, "selector", "the selector is not a form field")
		}
	}
}

// A quality profile form always posts audio.graft (a checkbox's hidden
// false), so without this an empty audio policy reached the apiserver as
// {graft: false} and every create or edit was refused for want of
// audio.languages (the phase 2 review).
func TestEnsureDropsAnAudioPolicyWithNoLanguages(t *testing.T) {
	k := kind(t, "qualityprofiles")
	spec := map[string]any{"cutoff": "WEB 1080p", "audio": map[string]any{"graft": false}}
	k.Ensure(spec)
	require.Equal(t, map[string]any{"cutoff": "WEB 1080p"}, spec)

	kept := map[string]any{"audio": map[string]any{"languages": []any{"en", "original"}, "graft": true}}
	k.Ensure(kept)
	require.Contains(t, kept, "audio")

	f := forms.Build(k, rootOf(t, k), map[string]any{}, nil, forms.ModeNew)
	_ = section(t, f, "Audio") // fails the test unless audio has a group of its own, not Other
}

// TestEnsureDropsAPlexGuideWithNoLineup: the form's checkbox always posts
// plexGuide.enabled, which alone would be a plexGuide the CRD refuses
// (lineup and credentialsRef are required): no lineup, no plexGuide.
func TestEnsureDropsAPlexGuideWithNoLineup(t *testing.T) {
	k := kind(t, "iptvproviders")
	require.NotNil(t, k.Ensure)
	spec := map[string]any{"server": "panel.example", "plexGuide": map[string]any{"enabled": false, "credentialsRef": map[string]any{"name": "", "key": ""}}}
	k.Ensure(spec)
	require.Equal(t, map[string]any{"server": "panel.example"}, spec)

	g := map[string]any{"lineup": "657c8183afd0f02cd353633f", "enabled": true, "credentialsRef": map[string]any{"name": "plex-token", "key": "token"}}
	spec = map[string]any{"plexGuide": g}
	k.Ensure(spec)
	require.Equal(t, map[string]any{"plexGuide": g}, spec, "a lineup is a Plex guide")
}

// TestEntryPatternsFollowTheSchema (R5-settings-7): a text field whose schema
// has a Pattern renders it as the pattern attribute, the browser matching
// the whole value, so a pattern closed at both ends is the schema's with its
// anchors stripped, and one open at an end gains ".*" there.
func TestEntryPatternsFollowTheSchema(t *testing.T) {
	seen := 0
	for _, k := range forms.Kinds() {
		root := rootOf(t, k)
		f := forms.Build(k, root, nil, nil, forms.ModeNew)
		var walk func(cs []forms.Control)
		walk = func(cs []forms.Control) {
			for _, c := range cs {
				walk(c.Template)
				fl := root.Lookup(strings.ReplaceAll(c.Name, ".__i__", "[]"))
				if c.Type != forms.ControlText || fl == nil || fl.Pattern == "" {
					continue
				}
				seen++
				require.Equal(t, forms.HTMLPattern(fl.Pattern), c.Entry.Pattern, "%s %s", k.Slug, c.Name)
				if strings.HasPrefix(fl.Pattern, "^") && strings.HasSuffix(fl.Pattern, "$") && !strings.ContainsAny(fl.Pattern, "[]") {
					require.Equal(t, strings.TrimSuffix(strings.TrimPrefix(fl.Pattern, "^"), "$"), c.Entry.Pattern, "%s %s", k.Slug, c.Name)
				}
				require.NotEmpty(t, c.Entry.Message, "%s %s", k.Slug, c.Name)
			}
		}
		for _, s := range f.Sections {
			walk(s.Controls)
		}
	}
	require.Positive(t, seen, "some field carries a schema pattern")
}

func TestHTMLPattern(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{`^0[0-7]{3}$`, `0[0-7]{3}`},
		{`^/`, `/.*`},
		{`^https?://`, `https?://.*`},
		{`^[^,|=]+$`, `[^,\|=]+`},
		{`^([a-z0-9]([-a-z0-9]*[a-z0-9])?)$`, `([a-z0-9]([\-a-z0-9]*[a-z0-9])?)`},
		{`^[A-Za-z0-9_.]+$`, `[A-Za-z0-9_.]+`},
		{`abc`, `.*abc.*`},
		{`^(hf://[a-z][a-z._-]*|pvc://[a-z]([-a-z.]*[a-z])?/.+\.gguf)$`, `(hf://[a-z][a-z._\-]*|pvc://[a-z]([\-a-z.]*[a-z])?/.+\.gguf)`},
	} {
		require.Equal(t, tc.want, forms.HTMLPattern(tc.in), tc.in)
	}
}

// TestRequiredOnlyWhereItsBlockApplies (R6-settings-1, -2) is the census of
// the controls each kind's form requires, new and edit alike: a field is
// required only where its block applies -- every object between it and the
// spec root (or its row) is itself required, or the kind draws it only
// while its block applies (Kind.Only). Against the census before the rule,
// a torrent proxy's host and port became conditional on its type; the
// usenet autoscale limits, the anime defaults' profile, a video quality
// profile's audio languages and an IPTV provider's Plex guide blocks became
// optional, as the forms' own Ensure already treated them.
func TestRequiredOnlyWhereItsBlockApplies(t *testing.T) {
	want := map[string][]string{
		"rootfolders":       {"path", "kind"},
		"qualityprofiles":   {"mediaKind", "cutoff", "tiers.__i__.name", "tiers.__i__.qualities", "sizeLimits.__i__.quality", "bitrateLimits.__i__.resolution"},
		"metadataproviders": {"type"},
		"importlists": {
			"__choice.provider", "kinds", "trakt.listType when __choice.provider=trakt", "mdblist.url when __choice.provider=mdblist",
			"imdbCSV.configMapRef.name when __choice.provider=imdbCSV", "custom.url when __choice.provider=custom",
			"arr.baseURL when __choice.provider=arr", "arr.kind when __choice.provider=arr",
			"letterboxd.url when __choice.provider=letterboxd", "llm.prompt when __choice.provider=llm",
			"recommended.user when __choice.provider=recommended", "defaults.qualityProfileRef", "defaults.rootFolderRef",
		},
		"indexers":       {"__choice.source", "baseURL", "generic.protocol when definition=&__choice.source!=libgen"},
		"indexerproxies": {"type", "host", "port"},
		"downloadclients": {
			"protocol", "torrent.proxy.host when torrent.proxy.type!=", "torrent.proxy.port when torrent.proxy.type!=",
			"usenet.providers.__i__.host", "usenet.providers.__i__.name",
			"__secret.usenet.providers.__i__.secretRef.username", "__secret.usenet.providers.__i__.secretRef.password",
			"usenet.connectionPools.__i__.connections", "usenet.connectionPools.__i__.name",
		},
		"subtitleproviders": {"type"},
		"subtitleprofiles":  {"languages.__i__.key", "languages.__i__.language"},
		"transcodeprofiles": nil,
		"models":            {"source"},
		"iptvproviders":     {"filters.__i__.match", "filters.__i__.name", "filters.__i__.type", "lineup.categories.__i__.name"},
		"iptvchannels":      {"providerRef", "key", "number"},
	}
	var census func(cs []forms.Control, out *[]string)
	census = func(cs []forms.Control, out *[]string) {
		for _, c := range cs {
			if c.Required && c.Type != forms.ControlRows {
				name := c.Name
				if c.When != nil {
					name += " when " + c.When.Attr()
				}
				*out = append(*out, name)
			}
			census(c.Template, out)
			for _, r := range c.Rows {
				census(r.Controls, out)
			}
		}
	}
	for _, k := range forms.Kinds() {
		for _, mode := range []forms.Mode{forms.ModeNew, forms.ModeEdit} {
			var got []string
			for _, s := range forms.Build(k, rootOf(t, k), nil, nil, mode).Sections {
				census(s.Controls, &got)
			}
			require.Equalf(t, want[k.Slug], got, "%s, %s", k.Slug, mode)
		}
	}
}

// TestEveryLabelIsAName (R6-settings-3): a label is a name, optionally
// followed by a unit in brackets; a default is a placeholder and an
// explanation the field's help.
func TestEveryLabelIsAName(t *testing.T) {
	units := []string{"(%)", "(bytes)", "(bytes/s)", "(cron)"}
	bracket := regexp.MustCompile(`\([^)]*\)`)
	for _, k := range forms.Kinds() {
		for path, label := range k.Labels {
			for _, b := range bracket.FindAllString(label, -1) {
				require.Containsf(t, units, b, "%s: %s's label %q", k.Slug, path, label)
			}
		}
	}
}

// TestAnIndexersCustomDefinitionSaysItOnce (R6-settings-8): one title, one
// help line, no group footer and no Kubernetes words.
func TestAnIndexersCustomDefinitionSaysItOnce(t *testing.T) {
	k := kind(t, "indexers")
	f := forms.Build(k, rootOf(t, k), nil, nil, forms.ModeNew)
	s := section(t, f, "Custom definition")
	require.Empty(t, s.Help)
	require.Empty(t, s.Footer)
	c := control(t, s, "definitionRef")
	require.Equal(t, "Definition name", c.Label)
	require.Equal(t, "A definition you keep yourself, used in place of a bundled one.", c.Help)
	for _, k := range forms.Kinds() {
		for _, sec := range forms.Build(k, rootOf(t, k), nil, nil, forms.ModeNew).Sections {
			require.NotContains(t, sec.Help+sec.Footer, "cluster object", k.Slug)
			for _, c := range sec.Controls {
				require.NotContainsf(t, c.Label+" "+c.Help, "cluster object", "%s: %s", k.Slug, c.Name)
			}
		}
	}
}

// MediUX's API has taken no credentials since it moved to api.mediux.io
// (2026-12-30): a mediux provider's form offers neither the Secret nor a
// key in it, as a keyless provider's does, while a plex provider's still
// asks for its token.
func TestAMediuxProviderIsOfferedNoCredentials(t *testing.T) {
	k, ok := forms.Lookup("metadataproviders")
	require.True(t, ok)
	offered := func(typ string) (section bool, keys []string) {
		values := func(path string) []string {
			if path == "type" {
				return []string{typ}
			}
			return nil
		}
		for _, g := range k.Groups {
			if g.Title == "Credentials" {
				section = g.When.Holds(values)
			}
		}
		for _, s := range k.Secrets {
			for _, key := range s.Keys {
				if key.When.Holds(values) {
					keys = append(keys, key.Key)
				}
			}
		}
		return section, keys
	}
	section, keys := offered("plex")
	require.True(t, section)
	require.Equal(t, []string{"token"}, keys)
	for _, typ := range []string{"mediux", "openlibrary"} {
		section, keys = offered(typ)
		require.False(t, section, typ)
		require.Empty(t, keys, typ)
	}
}

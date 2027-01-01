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

package ownership

import catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"

// The shares, by the field managers pkg/k8s/fieldmanager.go declares.
var (
	catalogMain    = Share{Manager: "catalog"}
	catalogStatus  = Share{Manager: "catalog", Subresource: "status"}
	grabStatus     = Share{Manager: "catalog-grab", Subresource: "status"}
	metadataStatus = Share{Manager: "catalog-metadata", Subresource: "status"}
	seriesMain     = Share{Manager: "catalog-series"}
	seriesStatus   = Share{Manager: "catalog-series", Subresource: "status"}
	fanoutStatus   = Share{Manager: "catalog-fanout", Subresource: "status"}
	nfoStatus      = Share{Manager: "catalog-nfo", Subresource: "status"}
	importMain     = Share{Manager: "import"}
	importWorker   = Share{Manager: "import-worker"}
	ui             = UI
	dlqProjector   = Share{Manager: "clustarr-dlq-projector"}
	defaultOwner   = Share{Manager: DefaultOwner}
)

// UI is the web UI's share: the main resource as clustarr-ui. The
// database grants its role exactly the columns this share writes.
var UI = Share{Manager: "clustarr-ui"}

func exclusive(path string, owner Share) Rule {
	return Rule{Path: path, Class: Exclusive, Shares: []Share{owner}}
}

func shared(path string, holders ...Share) Rule {
	return Rule{Path: path, Class: Shared, Shares: holders}
}

func keyed(path string, setters []Share, consumers ...Share) Rule {
	return Rule{Path: path, Class: Keyed, Shares: setters, Consumers: consumers}
}

// The annotation keys the application defines outside api/ (pkg/ may not
// import app/): held equal to their constants by test/guards
// (TestTheOwnershipTablesKeysAreTheApplications).
const (
	// AnnotationReplay is app/catalog/history.AnnotationReplay.
	AnnotationReplay = "clustarr.io/replay"
	// AnnotationImportTarget and AnnotationImportOverride are
	// app/import/importtarget's.
	AnnotationImportTarget   = "catalog.clustarr.io/import-target"
	AnnotationImportOverride = "catalog.clustarr.io/import-override"
	// AnnotationObservedFingerprint is app/import/mediafilespec's.
	AnnotationObservedFingerprint = "catalog.clustarr.io/observed-fingerprint"
)

// metadataRules are every kind's: the default owner creates an object with
// its owner references and its finalizers and removes a finalizer when its
// work is done (pkg/k8s.RemoveFinalizer, an update). A person's labels are
// free-form and the ui's. Annotations are declared key by key (the
// architect, 2026-12-01: a week measured against "any key" could not show
// an unexpected writer): a person's intents are the ui's, whatever tool
// sets them for a person, and an intent its handler consumes (a JSON patch
// that tests the value it handled) names the default owner its consumer;
// the dead-letter projector marks an object it could not deliver for, which
// a retry clears; the delete controller records why a delete failed, which
// the ui clears to retry. A key no rule names is refused.
func metadataRules() []Rule {
	rules := []Rule{
		exclusive("metadata.ownerReferences", defaultOwner),
		keyed("metadata.finalizers[*]", []Share{defaultOwner}),
		keyed("metadata.labels[*]", []Share{ui}),
		keyed("metadata.annotations["+catalogv1alpha1.AnnotationRefreshMetadata+"]", []Share{ui}, defaultOwner),
		keyed("metadata.annotations["+AnnotationReplay+"]", []Share{ui}, defaultOwner),
		keyed("metadata.annotations["+catalogv1alpha1.AnnotationSearchNow+"]", []Share{ui}, defaultOwner),
		keyed("metadata.annotations["+catalogv1alpha1.AnnotationDelete+"]", []Share{ui}),
		keyed("metadata.annotations["+catalogv1alpha1.AnnotationDeleteAddExclusion+"]", []Share{ui}),
		keyed("metadata.annotations["+catalogv1alpha1.AnnotationDeleteError+"]", []Share{defaultOwner}, ui),
		keyed("metadata.annotations["+AnnotationImportTarget+"]", []Share{ui}),
		keyed("metadata.annotations["+AnnotationImportOverride+"]", []Share{ui}),
		keyed("metadata.annotations[clustarr.io/dead-letter*]", []Share{dlqProjector}, ui, defaultOwner),
	}
	for _, k := range append(catalogv1alpha1.IntentAnnotations(), catalogv1alpha1.DownloadIntentAnnotations()...) {
		rules = append(rules, keyed("metadata.annotations["+k+"]", []Share{ui}))
	}
	return rules
}

// itemStatusRules are the item kinds' status: catalog's, the kind's own
// pass, apart from the search and grab bookkeeping catalog-grab declares
// (the grab and search stages, one set a pass) and the provider document
// the metadata gateway writes.
func itemStatusRules() []Rule {
	return []Rule{
		exclusive("status", catalogStatus),
		exclusive("status.pendingGrab", grabStatus),
		exclusive("status.searchDispatch", grabStatus),
		exclusive("status.lastSearchedAt", grabStatus),
		exclusive("status.lastLiveSearchAt", grabStatus),
		exclusive("status.searchAttempts", grabStatus),
		exclusive("status.donorSearchAttempts", grabStatus),
	}
}

// documentRules are the kinds the metadata gateway fills a document of
// their own for (Album, Book, Audiobook).
func documentRules() []Rule {
	return []Rule{
		exclusive("status.metadata", metadataStatus),
		exclusive("status.artwork", metadataStatus),
	}
}

func join(groups ...[]Rule) []Rule {
	var out []Rule
	for _, g := range groups {
		out = append(out, g...)
	}
	return out
}

// Default is the table of the six library kinds, from talos's census
// (testdata/census-2026-12-01.tsv) and fieldmanager.go's declared sets.
func Default() *Table {
	return &Table{kinds: map[string][]Rule{
		// MediaFile: import observes the file (spec), the remediation loop
		// keeps its status and its mirror labels; after a transcode or a
		// graft swaps the bytes, catalog takes the file's identity over,
		// so path, size, time and the original flag are shared with
		// import, which observes the same values at its next rescan
		// (app/remediation/main.go, renderMain). The source size is
		// catalog's alone: an apply without it releases it on a re-point.
		"MediaFile": join(metadataRules(), []Rule{
			exclusive("spec", importWorker),
			shared("spec.path", importWorker, catalogMain),
			shared("spec.sizeBytes", importWorker, catalogMain),
			shared("spec.modTime", importWorker, catalogMain),
			shared("spec.original", importWorker, catalogMain),
			exclusive("spec.sourceSizeBytes", catalogMain),
			exclusive("status", catalogStatus),
			keyed("metadata.labels[catalog.clustarr.io/*]", []Share{catalogMain}),
			keyed("metadata.annotations["+AnnotationObservedFingerprint+"]", []Share{importMain}),
			// A person's: read a transcoded file as its release, so it may
			// be replaced (set by hand; found by the guard on every key the
			// code names, 2026-12-01 -- the conversion would have removed it).
			keyed("metadata.annotations["+catalogv1alpha1.AnnotationUpgradeable+"]", []Share{ui}),
		}),
		// Episode: the Series' fan-out writes what the provider says of
		// it; monitored is set by the fan-out the first time and is the
		// person's after that.
		"Episode": join(metadataRules(), itemStatusRules(), []Rule{
			exclusive("spec", ui),
			shared("spec.monitored", seriesMain, ui),
			exclusive("status.title", seriesStatus),
			exclusive("status.overview", seriesStatus),
			exclusive("status.airDate", seriesStatus),
			exclusive("status.tvdbID", seriesStatus),
			exclusive("status.runtimeMinutes", seriesStatus),
			exclusive("status.absoluteNumber", seriesStatus),
			exclusive("status.plexID", seriesStatus),
			exclusive("status.images", seriesStatus),
			exclusive("status.finaleType", seriesStatus),
			exclusive("status.sceneNumbering", seriesStatus),
		}),
		// Album: its own document from the gateway, bar the release
		// catalog chose of it; its NFO files' record.
		"Album": join(metadataRules(), itemStatusRules(), documentRules(), []Rule{
			exclusive("spec", ui),
			exclusive("status.metadata.selectedReleaseID", catalogStatus),
			exclusive("status.nfo", nfoStatus),
		}),
		"Book": join(metadataRules(), itemStatusRules(), documentRules(), []Rule{
			exclusive("spec", ui),
		}),
		"Audiobook": join(metadataRules(), itemStatusRules(), documentRules(), []Rule{
			exclusive("spec", ui),
			// A person's, or the author its document credits or its Book
			// names, set once while it has none (app/catalog/controller/
			// audiobook/author.go; owner, 2026-12-13).
			shared("spec.authorRef", catalogMain, ui),
			exclusive("status.nfo", nfoStatus),
		}),
		// Issue: the Comic's fan-out writes what the provider says of it,
		// as the Series' does an Episode's (fieldmanager.go,
		// ManagerCatalogFanout).
		"Issue": join(metadataRules(), itemStatusRules(), []Rule{
			exclusive("spec", ui),
			exclusive("status.sourceID", fanoutStatus),
			exclusive("status.sourceIDs", fanoutStatus),
			exclusive("status.title", fanoutStatus),
			exclusive("status.date", fanoutStatus),
			exclusive("status.storeDate", fanoutStatus),
			exclusive("status.overview", fanoutStatus),
			exclusive("status.coverURL", fanoutStatus),
			exclusive("status.credits", fanoutStatus),
			exclusive("status.volume", fanoutStatus),
		}),
	}}
}

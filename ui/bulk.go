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

package ui

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/ui/actions"
	"github.com/mediactl/clustarr/ui/forms"
	"github.com/mediactl/clustarr/ui/views"
)

// Select, then one Edit's bulk sheets (style guide §4.5.3-4.5.4): a
// configuration list's "Edit 3 Indexers" and "Edit 4 Collections". Every
// field starts at Leave As Is and Save writes only what changed, one spec
// patch per object through the same actions a single object's sheet uses;
// Delete N deletes each. The first failure stops the run and is said.

// bulkEnabledKinds are the settings kinds whose spec carries enabled, which
// their bulk sheet sets On or Off.
var bulkEnabledKinds = map[string]bool{
	"indexers": true, "downloadclients": true, "metadataproviders": true,
	"subtitleproviders": true, "importlists": true,
}

// bulkItems are a bulk request's namespace/name refs, deduplicated, the
// malformed dropped.
func bulkItems(vs []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, v := range vs {
		ns, name, ok := strings.Cut(v, "/")
		if !ok || ns == "" || name == "" || strings.Contains(name, "/") || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

// splitRef is a ref's namespace, "" for the cluster-scoped placeholder,
// and name.
func splitRef(ref string) (namespace, name string) {
	ns, name, _ := strings.Cut(ref, "/")
	if ns == clusterScopedNamespace {
		ns = ""
	}
	return ns, name
}

// titleWords is a kind's section title in title case: "Download clients"
// is "Download Clients".
func titleWords(s string) string {
	words := strings.Fields(s)
	for i, w := range words {
		words[i] = strings.ToUpper(w[:1]) + w[1:]
	}
	return strings.Join(words, " ")
}

// bulkSettingsKind is the bulk routes' kind, nil when it is none.
func bulkSettingsKind(w http.ResponseWriter, r *http.Request) (forms.Kind, bool) {
	k, ok := forms.Lookup(r.PathValue("kind"))
	if !ok {
		notFound(w, r)
	}
	return k, ok
}

// handleSettingsBulkEdit is GET /settings/bulk/{kind}/edit?item=ns/name...:
// the kind's bulk sheet; a direct navigation goes to the list with the
// sheet in its hash.
func (s *Server) handleSettingsBulkEdit(w http.ResponseWriter, r *http.Request) {
	k, ok := bulkSettingsKind(w, r)
	if !ok {
		return
	}
	ret := returnPath(r)
	if ret == "" {
		ret = "/settings/" + k.Slug
	}
	if !isHTMX(r) {
		redirectToModal(w, r, ret)
		return
	}
	items := bulkItems(r.URL.Query()["item"])
	if len(items) == 0 {
		http.Error(w, "choose what to edit", http.StatusBadRequest)
		return
	}
	b := views.BulkSheet{Plural: titleWords(k.Title), Action: "/settings/bulk/" + k.Slug, Return: ret, Items: items}
	if bulkEnabledKinds[k.Slug] {
		b.Toggles = []views.BulkToggle{{Name: "enabled", Label: "Enabled"}}
	}
	s.renderModal(w, r, views.SettingsBulkSheet(b))
}

// handleSettingsBulk is POST /settings/bulk/{kind}: op=edit sets enabled
// (true or false; empty leaves it) on every item, op=delete deletes them.
func (s *Server) handleSettingsBulk(w http.ResponseWriter, r *http.Request) {
	k, ok := bulkSettingsKind(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	items := bulkItems(r.PostForm["item"])
	what := views.BulkPlural(len(items), k.Singular, k.Title)
	var err error
	done := ""
	switch op := r.PostFormValue("op"); {
	case len(items) == 0:
		err = fmt.Errorf("%w: choose what to edit", actions.ErrInvalid)
	case op == "delete":
		for _, it := range items {
			ns, name := splitRef(it)
			if err = s.opts.Actions.DeleteConfig(r.Context(), k.ConfigKind, ns, name); err != nil {
				err = fmt.Errorf("%s: %w", name, err)
				break
			}
		}
		done = capitalise(what) + " deleted"
	case op == "edit":
		v := r.PostFormValue("enabled")
		switch {
		case v == "":
			done = "Nothing changed"
		case !bulkEnabledKinds[k.Slug] || (v != "true" && v != "false"):
			err = fmt.Errorf("%w: enabled %q", actions.ErrInvalid, v)
		default:
			for _, it := range items {
				ns, name := splitRef(it)
				if _, err = s.opts.Actions.UpdateConfig(r.Context(), k.ConfigKind, ns, name, map[string]any{"enabled": v == "true"}); err != nil {
					err = fmt.Errorf("%s: %w", name, err)
					break
				}
			}
			done = capitalise(what) + map[string]string{"true": " enabled", "false": " disabled"}[v]
		}
	default:
		err = fmt.Errorf("%w: bulk op %q", actions.ErrInvalid, op)
	}
	s.finishSettings(w, r, err, done)
}

// collectionToggles are a collection's three visibility flags, as its
// switches name them.
var collectionToggles = []views.BulkToggle{
	{Name: actions.HubFlagLibraryRecommended, Label: "Library Recommended"},
	{Name: actions.HubFlagHome, Label: "Home"},
	{Name: actions.HubFlagFriendsHome, Label: "Friends' Home"},
}

// handleCollectionsBulkEdit is GET /library/collections/bulk/edit: Edit N
// Collections, their three visibility flags and Delete.
func (s *Server) handleCollectionsBulkEdit(w http.ResponseWriter, r *http.Request) {
	if !isHTMX(r) {
		redirectToModal(w, r, "/library/collections")
		return
	}
	items := bulkItems(r.URL.Query()["item"])
	if len(items) == 0 {
		http.Error(w, "choose what to edit", http.StatusBadRequest)
		return
	}
	s.renderModal(w, r, views.SettingsBulkSheet(views.BulkSheet{
		Plural: "Collections", Action: "/library/collections/bulk", Return: "/library/collections",
		Items: items, Toggles: collectionToggles, Group: "Show In",
	}))
}

// handleCollectionsBulk is POST /library/collections/bulk: op=edit sets
// each visibility flag given (true or false) on every collection, through
// its library's hub layout as a row's switch does; op=delete deletes the
// collections (and their Plex collections).
func (s *Server) handleCollectionsBulk(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	items := bulkItems(r.PostForm["item"])
	what := views.BulkPlural(len(items), "collection", "collections")
	var err error
	done := ""
	switch op := r.PostFormValue("op"); {
	case len(items) == 0:
		err = fmt.Errorf("%w: choose what to edit", actions.ErrInvalid)
	case op == "delete":
		for _, it := range items {
			ns, name := splitRef(it)
			if err = s.opts.Actions.DeletePlexCollection(r.Context(), ns, name); err != nil {
				err = fmt.Errorf("%s: %w", name, err)
				break
			}
		}
		done = capitalise(what) + " deleted"
	case op == "edit":
		flags := map[string]*views.HubFlags{}
		for _, lib := range s.collectionsPage(r.Context()).Libraries {
			for _, row := range lib.Rows {
				flags[row.Namespace+"/"+row.Name] = &row.Hub
			}
		}
		changed := 0
		for _, t := range collectionToggles {
			v := r.PostFormValue(t.Name)
			if v == "" {
				continue
			}
			if v != "true" && v != "false" {
				err = fmt.Errorf("%w: %s %q", actions.ErrInvalid, t.Name, v)
				break
			}
			for _, it := range items {
				f := flags[it]
				if f == nil {
					err = fmt.Errorf("%w: no collection %s", actions.ErrInvalid, it)
					break
				}
				ref, _ := actions.ParseHubRef("col:" + f.Collection)
				if _, err = s.opts.Actions.EditPlexHubLayout(r.Context(), f.Namespace, f.Layout, f.Library,
					actions.HubEdit{Op: actions.HubSetFlag, Ref: ref, Flag: t.Name, On: v == "true"}); err != nil {
					err = fmt.Errorf("%s: %w", f.Collection, err)
					break
				}
			}
			if err != nil {
				break
			}
			changed++
		}
		done = capitalise(what) + " updated"
		if changed == 0 && err == nil {
			done = "Nothing changed"
		}
	default:
		err = fmt.Errorf("%w: bulk op %q", actions.ErrInvalid, op)
	}
	if err != nil {
		s.finishActionWith(w, r, err, "")
		return
	}
	if !isHTMX(r) {
		http.Redirect(w, r, "/library/collections", http.StatusSeeOther)
		return
	}
	modalSaved(w, "collections-changed")
	if rerr := views.ActionStatus(done).Render(r.Context(), w); rerr != nil {
		logging.FromContext(r.Context()).Error("render action status", "err", rerr)
	}
}

// capitalise is s with its first letter upper case.
func capitalise(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

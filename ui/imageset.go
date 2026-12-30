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
	"regexp"
	"strings"

	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/ui/actions"
)

// imageSetMaxBytes bounds the YAML one Image Set post carries: JoJo's two
// hundred episodes are a few tens of kilobytes.
const imageSetMaxBytes = 1 << 20

// handleImageSet is the item page's Image Set dialog
// (docs/superpowers/specs/2026-10-21-image-sets-design.md): POST
// /library/{namespace}/{kind}/{name}/imageset with "yaml", a MediUX or
// ThePosterDB set in Kometa's image-files format, through
// Options.Actions.ApplyImageSet: the data service takes the set's entry for
// the item's own provider id (the set's only entry when it names another)
// and keeps the item's overrides of types the set leaves alone.
func (s *Server) handleImageSet(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, imageSetMaxBytes)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	kind := mediakind.Kind(r.PathValue("kind"))
	if _, ok := s.libraryItem(r.Context(), ns, string(kind), name); !ok {
		notFound(w, r)
		return
	}
	// The Images sheet posts its MediUX choice with the set (policy): the
	// choice is applied, and the set only when one is pasted.
	if r.FormValue("policy") != "" {
		if err := s.applyImageSetPolicy(r, kind, name); err != nil || strings.TrimSpace(r.FormValue("yaml")) == "" {
			s.finishSheet(w, r, err)
			return
		}
	}
	s.finishSheet(w, r, s.opts.Actions.ApplyImageSet(r.Context(), kind, name, r.FormValue("yaml")))
}

// setURLRE is a MediUX set's page, as the dialog accepts it beside a bare
// id: https://mediux.io/sets/<id>, the page the item page links, or one of
// the shapes it had before and that still turn up pasted:
// https://mediux.pro/sets/<id> (until MediUX's move to mediux.io, seen
// 2026-12-30) and https://mediux.io/<kind>-set/<id> (AURA's, until
// 2026-11-04), which is also the path of the set's YAML export on
// api.mediux.io, with .yaml.
var setURLRE = regexp.MustCompile(`^(?:https?://)?(?:www\.)?(?:mediux\.(?:io|pro)/sets|(?:api\.)?mediux\.io/(?:show|movie|collection)-set)/([0-9]+)(?:\.yaml)?/?(?:[?#].*)?$`)

// ParseSetID reads a MediUX set id from s: the id itself, or the set's page
// URL; "" for an empty s. Anything else is an error.
func ParseSetID(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	if m := setURLRE.FindStringSubmatch(s); m != nil {
		return m[1], nil
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return "", fmt.Errorf("%w: %q is neither a MediUX set id nor a MediUX set URL", actions.ErrInvalid, s)
		}
	}
	return s, nil
}

// handleImageSetPolicy is the Image Set dialog's second form (spec
// 2026-10-22): POST /library/{namespace}/{kind}/{name}/imageset/policy with
// "auto" (present to let the mediux provider choose, absent to opt the item
// out) and "set" (a MediUX set id or its page URL to pin, empty to unpin),
// through Options.Actions.SetImageSetPolicy.
func (s *Server) handleImageSetPolicy(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	kind := mediakind.Kind(r.PathValue("kind"))
	if _, ok := s.libraryItem(r.Context(), ns, string(kind), name); !ok {
		notFound(w, r)
		return
	}
	s.finishAction(w, r, s.applyImageSetPolicy(r, kind, name))
}

// applyImageSetPolicy writes the form's MediUX choice: automatic or not,
// and the pinned set.
func (s *Server) applyImageSetPolicy(r *http.Request, kind mediakind.Kind, name string) error {
	setID, err := ParseSetID(r.FormValue("set"))
	if err != nil {
		return err
	}
	return s.opts.Actions.SetImageSetPolicy(r.Context(), kind, name, r.FormValue("auto") != "", setID)
}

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

// Package lookup is what the Plex provider's reads look items up by (the
// stateless ui design, 2026-12-03, phase 4): the keys of each kind -- its
// lasting id, its ids at providers and at Plex, its titles' keys, a file's
// base name -- one function for each, which the manager registers as field
// indexes (a library kind's are kept in the store's index tables) and the
// data service reads by, or applies itself to a kind it holds in memory.
package lookup

import (
	"path"
	"reflect"
	"strconv"

	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/plex/titles"
)

// The index names.
const (
	// UID is an item's or a file's lasting id.
	UID = "data.lookup.uid"
	// PlexID is the ids Plex's own metadata service knows an item by: a
	// movie's, a series' and each of its seasons' ("<id>"), an episode's.
	PlexID = "data.lookup.plexid"
	// External is an item's ids at its providers, as "<source>:<id>"
	// (ExternalKey).
	External = "data.lookup.external"
	// Title is an item's titles' keys (pkg/plex/titles).
	Title = "data.lookup.title"
	// Base is a file's base name.
	Base = "data.lookup.base"
	// Collection is a movie's TMDB collection, by its id ("tmdb:<id>"), its
	// Plex id ("plex:<id>") and its name's key ("name:<key>").
	Collection = "data.lookup.collection"
)

// ExternalKey is an External index's value.
func ExternalKey(source, id string) string { return source + ":" + id }

// Index is one field index: the kind it indexes, its name, and its
// extractor.
type Index struct {
	Object  client.Object
	Name    string
	Extract func(client.Object) []string
}

// Kind is the index's kind's name ("Movie").
func (i Index) Kind() string { return reflect.TypeOf(i.Object).Elem().Name() }

// Extractor is the function of the index named name of the kind named
// kind; nil for none.
func Extractor(kind, name string) func(client.Object) []string {
	for _, i := range Indexes() {
		if i.Name == name && i.Kind() == kind {
			return i.Extract
		}
	}
	return nil
}

// Indexes are every index the lookups read, of every kind.
func Indexes() []Index {
	var out []Index
	add := func(obj client.Object, name string, fn func(client.Object) []string) {
		out = append(out, Index{Object: obj, Name: name, Extract: fn})
	}
	uid := func(o client.Object) []string {
		if u := o.GetUID(); u != "" {
			return []string{string(u)}
		}
		return nil
	}
	for _, obj := range []client.Object{
		&catalogv1.Movie{}, &catalogv1.Series{}, &catalogv1.Episode{}, &catalogv1.Artist{}, &catalogv1.Album{},
		&catalogv1.Author{}, &catalogv1.Audiobook{}, &catalogv1.MediaFile{},
	} {
		add(obj, UID, uid)
	}
	add(&catalogv1.Movie{}, PlexID, typed(func(m *catalogv1.Movie) []string {
		if md := m.Status.Metadata; md != nil {
			return nonEmpty(md.ExternalIDs["plex"])
		}
		return nil
	}))
	add(&catalogv1.Series{}, PlexID, typed(func(s *catalogv1.Series) []string {
		md := s.Status.Metadata
		if md == nil {
			return nil
		}
		out := nonEmpty(md.ExternalIDs["plex"])
		for _, ps := range md.PlexSeasons {
			out = append(out, nonEmpty(ps.ID)...)
		}
		return out
	}))
	add(&catalogv1.Episode{}, PlexID, typed(func(e *catalogv1.Episode) []string { return nonEmpty(e.Status.PlexID) }))
	add(&catalogv1.Movie{}, External, typed(func(m *catalogv1.Movie) []string {
		var out []string
		if m.Spec.TmdbID != 0 {
			out = prefixed("tmdb", strconv.FormatInt(m.Spec.TmdbID, 10))
		}
		if md := m.Status.Metadata; md != nil {
			out = append(out, prefixed("imdb", md.ExternalIDs["imdb"])...)
		}
		return out
	}))
	add(&catalogv1.Series{}, External, typed(func(s *catalogv1.Series) []string {
		var out []string
		if s.Spec.TvdbID != 0 {
			out = prefixed("tvdb", strconv.FormatInt(s.Spec.TvdbID, 10))
		}
		if md := s.Status.Metadata; md != nil {
			if tmdb, err := strconv.ParseInt(md.ExternalIDs["tmdb"], 10, 64); err == nil && tmdb != 0 {
				out = append(out, prefixed("tmdb", strconv.FormatInt(tmdb, 10))...)
			}
			out = append(out, prefixed("imdb", md.ExternalIDs["imdb"])...)
		}
		return out
	}))
	add(&catalogv1.Artist{}, External, typed(func(a *catalogv1.Artist) []string { return prefixed("musicbrainz", a.Spec.MusicBrainzID) }))
	add(&catalogv1.Album{}, External, typed(func(a *catalogv1.Album) []string { return prefixed("musicbrainz", a.Spec.ReleaseGroupID) }))
	add(&catalogv1.Audiobook{}, External, typed(func(a *catalogv1.Audiobook) []string { return prefixed("asin", a.Spec.ASIN) }))
	add(&catalogv1.Movie{}, Title, typed(func(m *catalogv1.Movie) []string {
		md := m.Status.Metadata
		if md == nil {
			return nil
		}
		return titles.VideoKeys(append([]string{md.Title}, md.AlternateTitles...)...)
	}))
	add(&catalogv1.Series{}, Title, typed(func(s *catalogv1.Series) []string {
		md := s.Status.Metadata
		if md == nil {
			return nil
		}
		ts := []string{md.Title}
		for _, a := range md.AlternateTitles {
			ts = append(ts, a.Title)
		}
		return titles.VideoKeys(ts...)
	}))
	add(&catalogv1.Artist{}, Title, typed(func(a *catalogv1.Artist) []string {
		md := a.Status.Metadata
		if md == nil {
			return nil
		}
		return titles.NameKeys(append([]string{md.Name, md.SortName}, md.Aliases...)...)
	}))
	add(&catalogv1.Album{}, Title, typed(func(a *catalogv1.Album) []string {
		if md := a.Status.Metadata; md != nil {
			return titles.NameKeys(md.Title)
		}
		return nil
	}))
	add(&catalogv1.Author{}, Title, typed(func(a *catalogv1.Author) []string {
		if md := a.Status.Metadata; md != nil {
			return titles.NameKeys(md.Name, md.SortName)
		}
		return nil
	}))
	add(&catalogv1.Audiobook{}, Title, typed(func(a *catalogv1.Audiobook) []string {
		md := a.Status.Metadata
		if md == nil {
			return nil
		}
		names := []string{md.Title}
		if md.Subtitle != "" {
			names = append(names, md.Title+": "+md.Subtitle)
		}
		return titles.NameKeys(names...)
	}))
	add(&catalogv1.Movie{}, Collection, typed(func(m *catalogv1.Movie) []string {
		md := m.Status.Metadata
		if md == nil || md.Collection == nil || md.Collection.TmdbID == 0 {
			return nil
		}
		c := md.Collection
		out := append(prefixed("tmdb", strconv.FormatInt(c.TmdbID, 10)), prefixed("plex", c.PlexID)...)
		return append(out, prefixed("name", titles.VideoNorm(c.Name))...)
	}))
	add(&catalogv1.MediaFile{}, Base, func(o client.Object) []string {
		if mf, ok := o.(*catalogv1.MediaFile); ok && mf.Spec.Path != "" {
			return []string{path.Base(mf.Spec.Path)}
		}
		return nil
	})
	return out
}

// typed adapts an extractor of one kind's object.
func typed[O client.Object](keys func(O) []string) func(client.Object) []string {
	return func(o client.Object) []string {
		t, ok := o.(O)
		if !ok {
			return nil
		}
		return keys(t)
	}
}

func nonEmpty(s string) []string {
	if s == "" {
		return nil
	}
	return []string{s}
}

func prefixed(source, id string) []string {
	if id == "" {
		return nil
	}
	return []string{ExternalKey(source, id)}
}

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

package importlist

import (
	"context"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/import/importliststate"
)

// defaultsFor is what il gives an entry of lib: spec.defaults with the
// library's root folder and quality profile laid over them, and for Anime
// the anime series type and, with no profile of its own, the anime root
// folder's. Anime naming no root folder is TV's: the anime goes where any
// series would, and its root folder's anime defaults move it as they move
// any anime.
//
// A library's root folder is read and held to its library -- a movie root
// for Movies, a series root that is no anime root for TV, an anime root
// for Anime -- since a series created under the wrong one would be moved
// afterwards, or never moved, by the catalog's classification. A library
// whose root folder fails that adds nothing: the error is the kind's.
func (r *Reconciler) defaultsFor(
	ctx context.Context, il *catalogv1alpha1.ImportList, lib importliststate.Library,
) (catalogv1alpha1.ListDefaults, error) {
	d := il.Spec.Defaults
	ll := lib.Of(il.Spec)
	if lib == importliststate.LibraryAnime && (ll == nil || ll.RootFolderRef == "") {
		return r.defaultsFor(ctx, il, importliststate.LibraryTV)
	}
	if ll == nil {
		return d, nil
	}
	if ll.QualityProfileRef != "" {
		d.QualityProfileRef = ll.QualityProfileRef
	}
	if ll.RootFolderRef == "" {
		return d, nil
	}
	d.RootFolderRef = ll.RootFolderRef
	var rf catalogv1alpha1.RootFolder
	if err := r.Client.Get(ctx, client.ObjectKey{Namespace: il.Namespace, Name: ll.RootFolderRef}, &rf); err != nil {
		if apierrors.IsNotFound(err) {
			return d, fmt.Errorf("libraries.%s.rootFolderRef: root folder %q not found", lib, ll.RootFolderRef)
		}
		return d, fmt.Errorf("libraries.%s.rootFolderRef: read root folder %q: %w", lib, ll.RootFolderRef, err)
	}
	switch lib {
	case importliststate.LibraryMovies:
		if rf.Spec.Kind != catalogv1alpha1.RootFolderKindMovie {
			return d, fmt.Errorf("libraries.movies.rootFolderRef: root folder %q holds %s, not movies", rf.Name, rf.Spec.Kind)
		}
	case importliststate.LibraryTV:
		if rf.Spec.Kind != catalogv1alpha1.RootFolderKindSeries || rf.Spec.AnimeRoot() {
			return d, fmt.Errorf("libraries.tv.rootFolderRef: root folder %q is no TV series root (an anime root is Anime's)", rf.Name)
		}
	case importliststate.LibraryAnime:
		if !rf.Spec.AnimeRoot() {
			return d, fmt.Errorf("libraries.anime.rootFolderRef: root folder %q is no anime root (a series root folder whose default series type is anime)", rf.Name)
		}
		d.SeriesType = catalogv1alpha1.SeriesTypeAnime
		if ll.QualityProfileRef == "" && rf.Spec.Defaults.QualityProfileRef != "" {
			d.QualityProfileRef = rf.Spec.Defaults.QualityProfileRef
		}
	}
	return d, nil
}

// placements memoizes defaultsFor for one diff: each library's root folder
// is read once, and its error reported once.
type placements struct {
	r    *Reconciler
	il   *catalogv1alpha1.ImportList
	done map[importliststate.Library]placed
}

type placed struct {
	defaults catalogv1alpha1.ListDefaults
	err      error
}

func newPlacements(r *Reconciler, il *catalogv1alpha1.ImportList) *placements {
	return &placements{r: r, il: il, done: map[importliststate.Library]placed{}}
}

// of is defaultsFor(lib); first is true the first time lib is asked for,
// so its error is reported once a diff.
func (p *placements) of(ctx context.Context, lib importliststate.Library) (d catalogv1alpha1.ListDefaults, first bool, err error) {
	if got, ok := p.done[lib]; ok {
		return got.defaults, false, got.err
	}
	d, err = p.r.defaultsFor(ctx, p.il, lib)
	p.done[lib] = placed{defaults: d, err: err}
	return d, true, err
}

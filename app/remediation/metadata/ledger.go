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

package metadata

import (
	"context"
	"fmt"
	"math"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	cataloghistory "github.com/mediactl/clustarr/app/catalog/history"
	"github.com/mediactl/clustarr/app/catalog/itemread"
	"github.com/mediactl/clustarr/app/catalog/metadatainputs"
	"github.com/mediactl/clustarr/app/dispatch"
)

// LedgerSource rebuilds the metadata durable's outstanding asks from every
// item whose ask is on record (status.metadataDispatch), after a leader
// change: a kind admits its ask through the dispatch ledger (ruling R23),
// and until 2026-11-28 a new leader started with none. Its slots lapse all
// the same, counted from the ask (dispatch.LapsingSource).
type LedgerSource struct{}

var (
	_ dispatch.KeyedSource   = LedgerSource{}
	_ dispatch.LapsingSource = LedgerSource{}
)

// Durable implements dispatch.Source.
func (LedgerSource) Durable() string { return metadatainputs.Durable }

// Lapses implements dispatch.LapsingSource.
func (LedgerSource) Lapses() bool { return true }

// metadataKinds are the kinds that ask for a document of their own.
func metadataKinds() []client.ObjectList {
	return []client.ObjectList{
		&catalogv1alpha1.MovieList{}, &catalogv1alpha1.SeriesList{}, &catalogv1alpha1.AlbumList{}, &catalogv1alpha1.ArtistList{},
		&catalogv1alpha1.AuthorList{}, &catalogv1alpha1.BookList{}, &catalogv1alpha1.AudiobookList{}, &catalogv1alpha1.ComicList{},
	}
}

// Rebuild implements dispatch.Source: the items the index marks, only.
func (LedgerSource) Rebuild(ctx context.Context, r client.Reader) ([]dispatch.Outstanding, error) {
	var out []dispatch.Outstanding
	for _, l := range metadataKinds() {
		if err := r.List(ctx, l, client.MatchingFields{itemread.MetadataAskedIndex: itemread.IndexTrue}); err != nil {
			return nil, fmt.Errorf("metadata: rebuild the ledger: %w", err)
		}
		items, err := objectsOf(l)
		if err != nil {
			return nil, err
		}
		for _, o := range items {
			d := itemread.MetadataDispatch(o)
			if d == nil {
				continue
			}
			out = append(out, dispatch.Outstanding{
				Key: dispatch.Key{Kind: itemread.Kind(o), Namespace: o.GetNamespace(), Name: o.GetName()},
				Seq: d.Seq, At: d.DispatchedAt.Time,
			})
		}
	}
	return out, nil
}

// InFlight implements dispatch.KeyedSource: k's ask on record.
func (LedgerSource) InFlight(ctx context.Context, r client.Reader, k dispatch.Key) (int64, bool, error) {
	o, ok := objectOf(k.Kind)
	if !ok {
		return 0, false, nil
	}
	if err := r.Get(ctx, client.ObjectKey{Namespace: k.Namespace, Name: k.Name}, o); err != nil {
		if apierrors.IsNotFound(err) {
			return 0, false, nil
		}
		return 0, false, fmt.Errorf("metadata: read %s for the ledger audit: %w", k, err)
	}
	d := itemread.MetadataDispatch(o)
	if d == nil {
		return 0, false, nil
	}
	return d.Seq, true, nil
}

func objectOf(kind string) (client.Object, bool) {
	switch kind {
	case "Movie":
		return &catalogv1alpha1.Movie{}, true
	case "Series":
		return &catalogv1alpha1.Series{}, true
	case "Album":
		return &catalogv1alpha1.Album{}, true
	case "Artist":
		return &catalogv1alpha1.Artist{}, true
	case "Author":
		return &catalogv1alpha1.Author{}, true
	case "Book":
		return &catalogv1alpha1.Book{}, true
	case "Audiobook":
		return &catalogv1alpha1.Audiobook{}, true
	case "Comic":
		return &catalogv1alpha1.Comic{}, true
	}
	return nil, false
}

func objectsOf(l client.ObjectList) ([]client.Object, error) {
	var out []client.Object
	switch t := l.(type) {
	case *catalogv1alpha1.MovieList:
		for i := range t.Items {
			out = append(out, &t.Items[i])
		}
	case *catalogv1alpha1.SeriesList:
		for i := range t.Items {
			out = append(out, &t.Items[i])
		}
	case *catalogv1alpha1.AlbumList:
		for i := range t.Items {
			out = append(out, &t.Items[i])
		}
	case *catalogv1alpha1.ArtistList:
		for i := range t.Items {
			out = append(out, &t.Items[i])
		}
	case *catalogv1alpha1.AuthorList:
		for i := range t.Items {
			out = append(out, &t.Items[i])
		}
	case *catalogv1alpha1.BookList:
		for i := range t.Items {
			out = append(out, &t.Items[i])
		}
	case *catalogv1alpha1.AudiobookList:
		for i := range t.Items {
			out = append(out, &t.Items[i])
		}
	case *catalogv1alpha1.ComicList:
		for i := range t.Items {
			out = append(out, &t.Items[i])
		}
	default:
		return nil, fmt.Errorf("metadata: no items of %T", l)
	}
	return out, nil
}

// ReleaseDeadLetters is the dead-letter projector's release for the
// metadata asks (historyworker.DLQDeps.Release): a metadata task the stream
// gave up on frees its item's slot at once. The slot would otherwise stand
// until it lapsed, and a metadata task's lapse is the stream's whole
// delivery schedule (dispatch.StreamHoldsFor, about 25 hours), so a few
// failing asks could hold the durable's budget for a day. Dead letters of
// other durables are not this release's: their ledger keys follow other
// conventions.
func ReleaseDeadLetters(l *dispatch.Ledger) func(consumer string, t cataloghistory.Target) {
	return func(consumer string, t cataloghistory.Target) {
		if l == nil || consumer != metadatainputs.Durable {
			return
		}
		// Every slot of the item's: the task carries no sequence of its own,
		// and an ask made since is a retry of the same document.
		l.Answered(metadatainputs.Durable, dispatch.Key{Kind: t.Kind, Namespace: t.Namespace, Name: t.Name}, math.MaxInt64)
	}
}

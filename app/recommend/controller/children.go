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

package controller

import (
	"context"
	"fmt"
	"slices"

	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1ac "k8s.io/client-go/applyconfigurations/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogac "github.com/mediactl/clustarr/api/applyconfiguration/catalog/v1alpha1"
	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/rows"
)

// +kubebuilder:rbac:groups=catalog.clustarr.io,resources=plexcollections,verbs=get;list;watch;create;patch;delete
// +kubebuilder:rbac:groups=catalog.clustarr.io,resources=plexcollections/status,verbs=get;update;patch

const (
	// LabelFamily is the declared collection's UID, on each collection made
	// for one of its rows, and LabelRow the row's key.
	LabelFamily = "clustarr.io/recommend-family"
	LabelRow    = "clustarr.io/recommend-row"
)

// rowsOf is how many rows pc's person is given (the recommender design,
// 2026-12-16, §5.10): 1 is Top picks alone.
func rowsOf(pc *catalogv1.PlexCollection) int {
	r := pc.Spec.Recommended
	if r == nil || r.Rows < 1 {
		return 1
	}
	return int(min(r.Rows, recommend.MaxRows))
}

// children keeps the PlexCollections of pc's rows beside Top picks
// (picks.Rows): one for each row, owned by pc, and none for a row that is
// gone or holds fewer than recommend.MinRowPicks titles the library has
// (§5.10, "Made by the manager"). pc carries the person's Plex label, and
// its status lists the rows. A nil picks is an answer not read: nothing is
// changed. shows leaves out of a row what its person may no longer be shown;
// nil leaves out nothing.
func (c *Collections) children(ctx context.Context, pc *catalogv1.PlexCollection, picks *recommend.Picks, who string, allow [][]string, rating string, shows showing) error {
	if picks == nil {
		return nil
	}
	var label string
	if picks.Account != 0 {
		label = recommend.RowLabel(picks.Account)
	}
	var rows []recommend.Row
	if rowsOf(pc) > 1 {
		rows = rowsFor(pc, picks)
	}

	var have catalogv1.PlexCollectionList
	if err := c.Client.List(ctx, &have, client.InNamespace(pc.Namespace),
		client.MatchingLabels{LabelFamily: string(pc.UID)}); err != nil {
		return fmt.Errorf("recommend: the rows of %s: %w", pc.Name, err)
	}
	existing := map[string]*catalogv1.PlexCollection{}
	for i := range have.Items {
		existing[have.Items[i].Name] = &have.Items[i]
	}

	base := pc.Spec.Title
	if pc.Spec.SortTitle != nil && *pc.Spec.SortTitle != "" {
		base = *pc.Spec.SortTitle
	}
	// A smart family is titled alike for everyone, and so is each of its
	// rows (two people's "Up next"): Plex keeps a smart collection of
	// members apart by its filter, and merges two normal ones of one
	// title, so a row is smart too and names nobody.
	smart := pc.Spec.Recommended != nil && pc.Spec.Recommended.Smart != nil
	if smart {
		who = ""
	}
	var status []catalogv1.PlexRecommendedRow
	for i, row := range rows {
		if shows != nil {
			row.Picks = slices.DeleteFunc(slices.Clone(row.Picks), func(p recommend.Pick) bool { return !shows(row.Key, p) })
		}
		names, certs, err := c.memberNames(ctx, pc, row)
		if err != nil {
			return err
		}
		sortTitle := rowSortTitle(base, i+1, row)
		row.Title = rowTitle(row.Title, who)
		st := catalogv1.PlexRecommendedRow{
			Kind: string(row.Kind), Key: row.Key, Seed: row.Seed, Pool: row.Pool,
			Title: row.Title, Titles: int32(len(names)), //nolint:gosec // at most the row's limit
		}
		if len(names) >= recommend.MinRowPicks && validRowKey(row.Key) {
			name := pc.Name + "-" + row.Key
			if err := c.keepChild(ctx, pc, existing[name], name, row, names, sortTitle, label, contentRatingOf(allow, certs)); err != nil {
				return err
			}
			st.Collection = name
			delete(existing, name)
		}
		status = append(status, st)
	}

	// What is left of the family has lost its place.
	for name, child := range existing {
		if child.DeletionTimestamp != nil {
			continue
		}
		if err := c.Client.Delete(ctx, child); err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("recommend: delete the row %s: %w", name, err)
		}
		logging.FromContext(ctx).InfoContext(ctx, "recommend: row collection deleted", "collection", name)
	}

	if err := c.labelDeclared(ctx, pc, label, rating); err != nil {
		return err
	}
	return c.rowsStatus(ctx, pc, status)
}

// rowsFor are the rows beside Top picks the collection is given, in the
// order Plex shows them: Up next and the panels as the settling formed
// them, then Something different, last, when the collection asks for
// rows.FarFromRows rows or more and the row holds recommend.MinRowPicks titles
// (the library's, which children checks again). The row takes the last
// place when it stands and the panels give it theirs.
func rowsFor(pc *catalogv1.PlexCollection, picks *recommend.Picks) []recommend.Row {
	n := rowsOf(pc) - 1
	far := picks.Far
	if rowsOf(pc) < rows.FarFromRows || far == nil || far.Kind != recommend.RowFar || len(far.Picks) < recommend.MinRowPicks {
		far = nil
	} else {
		n--
	}
	out := picks.Rows
	if len(out) > n {
		out = out[:n]
	}
	if far != nil {
		out = append(slices.Clone(out), *far)
	}
	return out
}

// validRowKey keeps a key that is not a name apart from a collection's.
func validRowKey(key string) bool {
	if key == "" || len(key) > 63 {
		return false
	}
	for _, r := range key {
		if r != '-' && (r < 'a' || r > 'z') && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}

// rowTitle is a row's title in Plex: the row's own, and whose it is.
// Two people's rows are titled alike (each has an "Up next"), and
// cluster-plex keeps one PlexCollection of a title in a library: the
// younger of two changes nothing in Plex. The person's name, which no two
// managed people share, keeps them apart. A row for no one person keeps
// its title bare.
//
// talos, 2026-12-17: the owner's Up next of TV Shows had read Conflict for
// seventeen hours, "the older PlexCollection ... holds "Up next" (show) in
// "TV Shows"": another person's, made five minutes before it.
func rowTitle(title, who string) string {
	if who == "" {
		return title
	}
	return title + " (" + who + ")"
}

// rowSortTitle keeps a family together and in order: the declared
// collection's own sort title, then the row's place and title.
func rowSortTitle(base string, place int, row recommend.Row) string {
	return fmt.Sprintf("%s %02d %s", base, place, row.Title)
}

// memberNames are the library names of row's titles, at most the
// collection's limit, in the row's order, and their certifications.
func (c *Collections) memberNames(ctx context.Context, pc *catalogv1.PlexCollection, row recommend.Row) ([]string, []string, error) {
	limit := recommend.MaxLimit
	if r := pc.Spec.Recommended; r != nil && r.Limit > 0 {
		limit = int(r.Limit)
	}
	var names, certs []string
	for _, p := range row.Picks {
		if len(names) == limit {
			break
		}
		obj, err := c.find(ctx, p.Kind, p.TmdbID)
		if err != nil {
			return nil, nil, err
		}
		if obj != nil && !slices.Contains(names, obj.GetName()) {
			names = append(names, obj.GetName())
			certs = append(certs, certification(obj))
		}
	}
	return names, certs, nil
}

// keepChild applies row's collection whole, unless it already stands so.
func (c *Collections) keepChild(ctx context.Context, pc *catalogv1.PlexCollection, have *catalogv1.PlexCollection, name string, row recommend.Row, names []string, sortTitle, label, rating string) error {
	member := "Movie"
	if pc.Spec.ItemType == catalogv1.PlexItemShow {
		member = "Series"
	}
	items := make([]catalogv1.PlexMember, len(names))
	for i, n := range names {
		items[i] = catalogv1.PlexMember{Kind: member, Name: n}
	}
	spec := catalogv1.PlexCollectionSpec{
		Library:    pc.Spec.Library,
		Title:      row.Title,
		ItemType:   pc.Spec.ItemType,
		Members:    &catalogv1.PlexMembers{Items: items},
		SortTitle:  &sortTitle,
		Settings:   pc.Spec.Settings,
		Visibility: pc.Spec.Visibility,
	}
	if r := pc.Spec.Recommended; r != nil && r.Smart != nil {
		// The same apply as the members: a row is never, for a moment, a
		// normal collection of a title another person's shares.
		smart := *r.Smart
		spec.Members.Smart = &smart
		if pc.Spec.Sort != nil {
			sort := *pc.Spec.Sort
			spec.Sort = &sort
		}
	}
	if row.Summary != "" {
		spec.Summary = &row.Summary
	}
	if label != "" {
		spec.Labels = []string{label}
	}
	if rating != "" {
		spec.ContentRating = &rating
	}
	if have != nil && have.DeletionTimestamp == nil && equality.Semantic.DeepEqual(have.Spec, spec) &&
		have.Labels[LabelRow] == row.Key && ownedBy(have, pc) {
		return nil
	}
	acs, err := k8s.ApplyConfigurationsFrom[catalogac.PlexCollectionSpecApplyConfiguration]([]catalogv1.PlexCollectionSpec{spec})
	if err != nil {
		return err
	}
	ac := catalogac.PlexCollection(name, pc.Namespace).
		WithLabels(map[string]string{
			clustarrv1.LabelOrigin: clustarrv1.OriginRecommend,
			LabelFamily:            string(pc.UID),
			LabelRow:               row.Key,
		}).
		WithOwnerReferences(metav1ac.OwnerReference().
			WithAPIVersion(catalogv1.GroupVersion.String()).WithKind("PlexCollection").
			WithName(pc.Name).WithUID(pc.UID).WithController(true).WithBlockOwnerDeletion(true)).
		WithSpec(acs[0])
	if _, err := k8s.Apply(ctx, c.Client, k8s.ManagerCatalogRecommendRows, ac); err != nil {
		return fmt.Errorf("recommend: the row %s: %w", name, err)
	}
	logging.FromContext(ctx).InfoContext(ctx, "recommend: row collection kept", "collection", name, "members", len(names))
	return nil
}

func ownedBy(child, parent *catalogv1.PlexCollection) bool {
	return controlledBy(child, string(parent.UID))
}

// controlledBy says whether the object with uid is pc's controller.
func controlledBy(pc *catalogv1.PlexCollection, uid string) bool {
	for _, o := range pc.OwnerReferences {
		if string(o.UID) == uid && o.Controller != nil && *o.Controller {
			return true
		}
	}
	return false
}

// labelDeclared puts on pc what shows it to its person and to nobody else:
// the person's Plex label, taken off when the collection is for no one
// person, and the content rating a person held to a list of ratings is
// shown a collection by (contentRatingOf), "" for none. One apply of spec.labels
// and spec.contentRating under the rows' own field manager, so the
// members' apply stays whole.
func (c *Collections) labelDeclared(ctx context.Context, pc *catalogv1.PlexCollection, label, rating string) error {
	var labelled bool
	switch {
	case label != "":
		labelled = slices.Contains(pc.Spec.Labels, label)
	default:
		labelled = !slices.ContainsFunc(pc.Spec.Labels, recommend.IsRowLabel)
	}
	var has string
	if pc.Spec.ContentRating != nil {
		has = *pc.Spec.ContentRating
	}
	// With no rating to give, the apply sends none: one this manager gave
	// is released, and one somebody else declared is theirs and stays. (The
	// cache holds no managed fields, so whose it is cannot be read here.)
	if labelled && rating == has {
		return nil
	}
	spec := catalogac.PlexCollectionSpec()
	if label != "" {
		spec.WithLabels(label)
	}
	if rating != "" {
		spec.WithContentRating(rating)
	}
	if _, err := k8s.Apply(ctx, c.Client, k8s.ManagerCatalogRecommendRows, catalogac.PlexCollection(pc.Name, pc.Namespace).WithSpec(spec)); err != nil {
		return fmt.Errorf("recommend: the label of %s: %w", pc.Name, err)
	}
	return nil
}

// rowsStatus writes status.recommended.rows of pc, whole, under the rows'
// field manager; nothing when it already says so.
func (c *Collections) rowsStatus(ctx context.Context, pc *catalogv1.PlexCollection, rows []catalogv1.PlexRecommendedRow) error {
	var have []catalogv1.PlexRecommendedRow
	if r := pc.Status.Recommended; r != nil {
		have = r.Rows
	}
	if equality.Semantic.DeepEqual(have, rows) {
		return nil
	}
	st := catalogac.PlexCollectionStatus()
	if len(rows) > 0 {
		rs := catalogac.PlexRecommendedStatus()
		for _, r := range rows {
			row := catalogac.PlexRecommendedRow().WithKind(r.Kind).WithKey(r.Key).WithTitle(r.Title).WithTitles(r.Titles)
			if r.Seed != "" {
				row.WithSeed(r.Seed)
			}
			if r.Pool != "" {
				row.WithPool(r.Pool)
			}
			if r.Collection != "" {
				row.WithCollection(r.Collection)
			}
			rs.WithRows(row)
		}
		st.WithRecommended(rs)
	}
	if _, err := k8s.PatchStatus(ctx, c.Client, k8s.ManagerCatalogRecommendRows, catalogac.PlexCollection(pc.Name, pc.Namespace).WithStatus(st)); err != nil {
		return fmt.Errorf("recommend: the rows' status of %s: %w", pc.Name, err)
	}
	return nil
}

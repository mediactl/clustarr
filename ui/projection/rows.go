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

package projection

import (
	"sort"
	"strconv"
	"strings"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/ui/mirror"
)

// DownloadRow is one grab entry on the Downloads and Activity pages
// (ADR-0019 §6.12): the item that holds it, its kind, the entry as the
// data service carries it, and the children it covers by name (a series'
// episodes, a comic's issues).
type DownloadRow struct {
	Owner     schema.ItemRef
	OwnerKind mediakind.Kind
	Entry     *pb.Download
	Covered   []string
}

// owner is one item that holds grabs: its kind, id, lasting id and grabs.
type owner struct {
	kind     mediakind.Kind
	id, uid  string
	children map[string]string // episode "<season>x<number>" or issue number -> its id
	grabs    []*pb.Download
}

// owners are the items of the mirror that hold grabs, with the children a
// series' and a comic's grabs name.
func owners(m *mirror.Mirror) []owner {
	var out []owner
	for _, v := range mirror.All[*pb.Movie](m, mirror.Movies) {
		out = append(out, owner{kind: mediakind.Movie, id: v.GetId(), uid: v.GetUid(), grabs: v.GetState().GetDownloads()})
	}
	episodes := map[string]map[string]string{}
	for _, e := range mirror.All[*pb.Episode](m, mirror.Episodes) {
		if episodes[e.GetSeries()] == nil {
			episodes[e.GetSeries()] = map[string]string{}
		}
		episodes[e.GetSeries()][episodeKey(e.GetSeasonNumber(), e.GetEpisodeNumber())] = e.GetId()
	}
	for _, v := range mirror.All[*pb.Series](m, mirror.Series) {
		out = append(out, owner{kind: mediakind.Series, id: v.GetId(), uid: v.GetUid(), grabs: v.GetState().GetDownloads(), children: episodes[v.GetId()]})
	}
	for _, v := range mirror.All[*pb.Album](m, mirror.Albums) {
		out = append(out, owner{kind: mediakind.Album, id: v.GetId(), uid: v.GetUid(), grabs: v.GetState().GetDownloads()})
	}
	for _, v := range mirror.All[*pb.Book](m, mirror.Books) {
		out = append(out, owner{kind: mediakind.Book, id: v.GetId(), uid: v.GetUid(), grabs: v.GetState().GetDownloads()})
	}
	for _, v := range mirror.All[*pb.Audiobook](m, mirror.Audiobooks) {
		out = append(out, owner{kind: mediakind.Audiobook, id: v.GetId(), uid: v.GetUid(), grabs: v.GetState().GetDownloads()})
	}
	issues := map[string]map[string]string{}
	for _, i := range mirror.All[*pb.Issue](m, mirror.Issues) {
		if issues[i.GetComic()] == nil {
			issues[i.GetComic()] = map[string]string{}
		}
		issues[i.GetComic()][i.GetNumber()] = i.GetId()
	}
	for _, v := range mirror.All[*pb.Comic](m, mirror.Comics) {
		out = append(out, owner{kind: mediakind.Comic, id: v.GetId(), uid: v.GetUid(), grabs: v.GetState().GetDownloads(), children: issues[v.GetId()]})
	}
	return out
}

func episodeKey(season, number int32) string {
	return strconv.Itoa(int(season)) + "x" + strconv.Itoa(int(number))
}

// rowsOf is one DownloadRow per grab of every owner the mirror holds, in
// namespace ns, sorted by entry id (then uid) for a stable render.
func rowsOf(m *mirror.Mirror, ns string) []DownloadRow {
	var out []DownloadRow
	for _, o := range owners(m) {
		ref := schema.ItemRef{Kind: objectKind(o.kind), Ref: schema.Ref{Namespace: ns, Name: o.id, UID: o.uid}}
		for _, g := range o.grabs {
			r := DownloadRow{Owner: ref, OwnerKind: o.kind, Entry: g}
			for _, n := range g.GetEpisodes() {
				if id, ok := o.children[episodeKey(n.GetSeason(), n.GetNumber())]; ok {
					r.Covered = append(r.Covered, id)
				}
			}
			for _, n := range g.GetIssues() {
				if id, ok := o.children[n]; ok {
					r.Covered = append(r.Covered, id)
				}
			}
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Entry.GetId() != out[j].Entry.GetId() {
			return out[i].Entry.GetId() < out[j].Entry.GetId()
		}
		return out[i].Entry.GetUid() < out[j].Entry.GetUid()
	})
	return out
}

// objectKind is a media kind as its object kind ("audiobook" -> "Audiobook").
func objectKind(k mediakind.Kind) string {
	s := string(k)
	if s == "" {
		return ""
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

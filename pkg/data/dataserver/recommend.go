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

package dataserver

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data"
	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
	"github.com/mediactl/clustarr/pkg/recommend/wants"
	"github.com/mediactl/clustarr/pkg/recommend/why"
)

// Recommend is the recommender's key/value buckets, which the Why call reads
// and nothing writes through the service.
type Recommend struct {
	// Memory is clustarr-recommend-memory, Picks clustarr-recommend,
	// Signals clustarr-recommend-signals, Catalog
	// clustarr-recommend-catalog and Wants clustarr-recommend-wants.
	Memory, Picks, Signals, Catalog, Wants events.KV
	// Search is the bus the recommend agent answers a description on
	// (LibraryService.DescribeLibrary).
	Search events.Requester
}

// The labels the recommend keeper puts on the collections it makes
// (app/recommend/controller: LabelFamily, LabelEveryone, LabelPerson).
const (
	labelFamily   = "clustarr.io/recommend-family"
	labelEveryone = "clustarr.io/recommend-everyone"
	labelPerson   = "clustarr.io/recommend-person"
)

// recommendService is clustarr.v1.RecommendService.
type recommendService struct {
	pb.UnimplementedRecommendServiceServer
	*Server
}

// Why implements clustarr.v1.RecommendService.
func (s recommendService) Why(ctx context.Context, req *pb.WhyRequest) (*pb.WhyResponse, error) {
	r := s.recommend
	if r == nil || r.Memory == nil || r.Picks == nil || r.Signals == nil || r.Catalog == nil || r.Wants == nil {
		return nil, status.Error(codes.Unavailable, "the recommender's records are not served here")
	}
	pc := &catalogv1.PlexCollection{}
	if err := s.read(ctx, mapping.PlexCollections.GVK, req.GetId(), pc); err != nil {
		return nil, refusal(err)
	}
	all, err := s.collectionsOf(ctx)
	if err != nil {
		return nil, err
	}
	// A row's collection belongs to the one it was made for.
	decl := pc
	if uid := pc.Labels[labelFamily]; uid != "" {
		for _, c := range all {
			if string(c.UID) == uid {
				decl = c
			}
		}
	}
	out := &pb.WhyResponse{Collection: decl.Name, Title: decl.Spec.Title}
	if decl.Spec.Recommended == nil {
		return out, nil
	}
	out.Recommended = true

	people, err := signals.All(ctx, r.Signals)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "%v", err)
	}
	titles := &catalogTitles{kv: r.Catalog, memo: map[string]*recommend.Title{}}
	// who are the collections to explain and the accounts each is for: the
	// collection itself, or for one that says everyone each person's.
	type who struct {
		pc       *catalogv1.PlexCollection
		accounts []int64
	}
	var whos []who
	if decl.Spec.Recommended.Everyone {
		for _, c := range all {
			if c.Labels[labelEveryone] != string(decl.UID) {
				continue
			}
			if a, err := strconv.ParseInt(c.Labels[labelPerson], 10, 64); err == nil && a > 0 {
				whos = append(whos, who{c, []int64{a}})
			}
		}
	} else {
		whos = append(whos, who{decl, accountsOf(decl, people)})
	}
	for _, w := range whos {
		picks, _, err := readPicks(ctx, r.Picks, string(w.pc.UID))
		if err != nil {
			return nil, err
		}
		accounts := w.accounts
		if len(accounts) == 0 && picks != nil && picks.Account != 0 {
			accounts = []int64{picks.Account}
		}
		for _, a := range accounts {
			p, err := s.person(ctx, r, why.Input{
				Now: s.now(), UID: string(w.pc.UID), Picks: picks, Status: statusOf(w.pc), Title: titles.get,
			}, a, people)
			if err != nil {
				return nil, err
			}
			out.People = append(out.People, p)
		}
	}
	slices.SortStableFunc(out.People, func(a, b *pb.WhyPerson) int {
		return strings.Compare(strings.ToLower(a.GetName()), strings.ToLower(b.GetName()))
	})
	return out, nil
}

// person is one account's section.
func (s *Server) person(ctx context.Context, r *Recommend, in why.Input, account int64, people []signals.Record) (*pb.WhyPerson, error) {
	for i := range people {
		if people[i].Account == account {
			in.Signals = &people[i]
			in.Name = people[i].Username
		}
	}
	if in.Name == "" {
		in.Name = "Someone"
	}
	mem, ok, err := (memory.Store{KV: r.Memory}).Read(ctx, account)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "%v", err)
	}
	if ok {
		in.Memory = &mem
	}
	if w, ok, err := (wants.Store{KV: r.Wants}).Read(ctx, account); err != nil {
		return nil, status.Errorf(codes.Internal, "%v", err)
	} else if ok {
		in.Wants = &w
	}
	return whyMessage(why.Build(in)), nil
}

// collectionsOf is every PlexCollection of the namespace.
func (s *Server) collectionsOf(ctx context.Context) ([]*catalogv1.PlexCollection, error) {
	var out []*catalogv1.PlexCollection
	_, err := s.layer.List(ctx, mapping.PlexCollections.GVK, data.Query{Namespace: s.namespace}, func(o data.Object) error {
		pc := &catalogv1.PlexCollection{}
		if err := decodeObject(o, pc); err != nil {
			return err
		}
		out = append(out, pc)
		return nil
	})
	if err != nil {
		return nil, refusal(err)
	}
	slices.SortFunc(out, func(a, b *catalogv1.PlexCollection) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// accountsOf are the accounts pc is for: the people spec.recommended.users
// names (by plex.tv username or the name a Plex Home gives a member, without
// regard to case), the server owner's for none. Only the owner and the
// managed are given a collection (app/recommend/controller.accountsOf).
func accountsOf(pc *catalogv1.PlexCollection, people []signals.Record) []int64 {
	want := map[string]bool{}
	for _, u := range pc.Spec.Recommended.Users {
		if u = strings.ToLower(strings.TrimSpace(u)); u != "" {
			want[u] = true
		}
	}
	var out []int64
	for _, p := range people {
		if !p.Owner && !p.Managed {
			continue
		}
		if (len(want) == 0 && p.Owner) || want[strings.ToLower(p.Username)] {
			out = append(out, p.Account)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// statusOf are the rows the collection's status lists.
func statusOf(pc *catalogv1.PlexCollection) []why.Status {
	if pc.Status.Recommended == nil {
		return nil
	}
	var out []why.Status
	for _, r := range pc.Status.Recommended.Rows {
		out = append(out, why.Status{Key: r.Key, Title: r.Title, Collection: r.Collection})
	}
	return out
}

// readPicks is the collection's answer in clustarr-recommend; nil for none.
func readPicks(ctx context.Context, kv events.KV, uid string) (*recommend.Picks, bool, error) {
	e, err := kv.Get(ctx, uid)
	if errors.Is(err, events.ErrKeyNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, status.Errorf(codes.Internal, "the picks of %s: %v", uid, err)
	}
	var p recommend.Picks
	if err := json.Unmarshal(e.Value, &p); err != nil {
		// A record that does not decode is no answer the page can show.
		return nil, false, nil //nolint:nilerr // an undecodable record reads as none
	}
	return &p, true, nil
}

// catalogTitles reads the catalog's titles by TitleID, each once.
type catalogTitles struct {
	kv   events.KV
	memo map[string]*recommend.Title
}

func (c *catalogTitles) get(id string) (recommend.Title, bool) {
	if t, ok := c.memo[id]; ok {
		if t == nil {
			return recommend.Title{}, false
		}
		return *t, true
	}
	c.memo[id] = nil
	kind, tmdb, ok := recommend.ParseTitleID(id)
	if !ok {
		return recommend.Title{}, false
	}
	e, err := c.kv.Get(context.Background(), recommend.CatalogKey(kind, tmdb))
	if err != nil {
		return recommend.Title{}, false
	}
	var t recommend.Title
	if json.Unmarshal(e.Value, &t) != nil {
		return recommend.Title{}, false
	}
	c.memo[id] = &t
	return t, true
}

func whyMessage(p why.Person) *pb.WhyPerson {
	out := &pb.WhyPerson{Name: p.Name, HasRecord: p.HasRecord, WantsTotal: int32(p.WantsTotal)} //nolint:gosec // capped by the records
	for _, r := range p.Rows {
		row := &pb.WhyRow{Key: r.Key, Title: r.Title, Collection: r.Collection}
		for _, pk := range r.Picks {
			m := &pb.WhyPick{Title: pk.Title, Year: pk.Year, Reason: pk.Reason, Shares: pk.Shares, Differs: pk.Differs, Source: pk.Source}
			if !pk.AddedAt.IsZero() {
				m.AddedAt = timestamppb.New(pk.AddedAt)
			}
			for _, b := range pk.Basis {
				m.Basis = append(m.Basis, &pb.WhyBasis{Kind: b.Kind, Text: b.Text, Detail: b.Detail})
			}
			row.Picks = append(row.Picks, m)
		}
		out.Rows = append(out.Rows, row)
	}
	for _, n := range p.Notes {
		out.Notes = append(out.Notes, &pb.WhyNote{Text: n.Text, Firm: n.Firm, Hits: int32(n.Hits), Pool: n.Pool}) //nolint:gosec // a note's hits
	}
	for _, t := range p.Turns {
		m := &pb.WhyTurn{Collection: t.Collection, Kind: t.Kind, Outcome: t.Outcome, Seconds: t.Seconds, Tokens: int32(t.Tokens)} //nolint:gosec // a turn's tokens
		if !t.At.IsZero() {
			m.At = timestamppb.New(t.At.Truncate(time.Second))
		}
		out.Turns = append(out.Turns, m)
	}
	for _, w := range p.Wants {
		out.Wants = append(out.Wants, &pb.WhyWant{Title: w.Title, Year: w.Year, Score: w.Score, Nearest: w.Nearest})
	}
	return out
}

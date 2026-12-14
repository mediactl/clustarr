/*
Copyright (C) 2026 the Clustarr authors.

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

package search

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/decision"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/quality"
	"github.com/mediactl/clustarr/pkg/quality/catalogue"
)

// byTextRPC answers a search by the text it asks for.
type byTextRPC struct {
	asked   []string
	answers map[string]schema.SearchResponse
	fail    map[string]error
}

func (r *byTextRPC) Search(_ context.Context, req schema.SearchRequest) (schema.SearchResponse, error) {
	r.asked = append(r.asked, req.Text)
	return r.answers[req.Text], r.fail[req.Text]
}

// An automatic search asked for an issue by three digits alone. Nine issues
// of "Transmetropolitan" were searched that way night after night on talos
// and found nothing ("Transmetropolitan 014": no release), where a
// person's search of the first one tried, which also asks for the number
// as stored, found five ("Transmetropolitan 14 (1998) (c2c)") and imported
// one within the minute (2026-12-14). The automatic search asks for the
// other forms in turn, and stops at the first that brings a release it
// approves.
func TestAnAutomaticIssueSearchAsksForTheNumbersOtherFormsInTurn(t *testing.T) {
	var tiers [][]quality.Definition
	for _, name := range []string{"CBZ", "CBR", "PDF"} {
		d, ok := quality.Lookup("comic", name)
		require.True(t, ok, name)
		tiers = append(tiers, []quality.Definition{d})
	}
	profile := quality.Profile{
		Tiers: tiers, CutoffIndex: 0, UpgradeAllowed: true, ProperPolicy: "preferAndUpgrade", LanguageName: "any", MediaKind: "comic",
	}
	issue := func(n string, year int) (TargetIDs, schema.SearchRequest, func(schema.SearchResponse) []decision.Decision) {
		ids := TargetIDs{Title: "Transmetropolitan", Issue: n}
		target := decision.Target{
			Kind: commonv1.MediaKindIssue, Key: "uid", Monitored: true, Available: true,
			Identity: decision.Identity{Titles: []string{"Transmetropolitan"}, Issue: n, Year: year},
		}
		opts := decision.Options{ProtocolsEnabled: map[string]bool{"torrent": true, "usenet": true}}
		decide := func(resp schema.SearchResponse) []decision.Decision {
			return decision.EvaluateRelease(context.Background(), target, profile, &catalogue.Catalogue{}, releaseInfos(resp.Releases), opts)
		}
		return ids, BuildSearchRequest("media", commonv1.MediaKindIssue, ids, 100, false, nil, nil), decide
	}
	usenet := func(guid, title string) schema.Release {
		r := rel("nzbgeek", guid, title)
		r.Info.Protocol, r.Info.DownloadURL = commonv1.ProtocolUsenet, "https://indexer.test/"+guid
		return r
	}
	one := func(rs ...schema.Release) schema.SearchResponse {
		return schema.SearchResponse{Releases: rs, Outcomes: []schema.SearchOutcome{outcome("nzbgeek", schema.SearchOutcomeOK, int32(len(rs)))}} //nolint:gosec // a test's count
	}
	run := func(t *testing.T, rpc *byTextRPC, task schema.SearchTask, n string, year int) (schema.SearchResponse, []decision.Decision) {
		t.Helper()
		ids, req, decide := issue(n, year)
		w := &Worker{RPC: rpc}
		resp, err := w.searchLive(context.Background(), gateMessage{}, task, req)
		require.NoError(t, err)
		return w.issueFallback(context.Background(), gateMessage{}, task, req, ids, resp, decide(resp), decide)
	}
	c2c := usenet("g14", "Transmetropolitan 14 (1998) (c2c) (theProletariat-DCP).cbr")

	t.Run("two digits find what three do not", func(t *testing.T) {
		rpc := &byTextRPC{answers: map[string]schema.SearchResponse{"Transmetropolitan 14": one(c2c)}}
		resp, ds := run(t, rpc, schema.SearchTask{}, "14", 1998)
		require.Equal(t, []string{"Transmetropolitan 014", "Transmetropolitan 14"}, rpc.asked)
		require.Len(t, resp.Releases, 1)
		require.Equal(t, 1, countApproved(ds), "%+v", ds)
	})
	t.Run("an approved release ends it", func(t *testing.T) {
		padded := usenet("g4", "Transmetropolitan 004 (1997) (Digital) (Zone-Empire).cbz")
		rpc := &byTextRPC{answers: map[string]schema.SearchResponse{"Transmetropolitan 004": one(padded)}}
		_, ds := run(t, rpc, schema.SearchTask{}, "4", 1997)
		require.Equal(t, []string{"Transmetropolitan 004"}, rpc.asked, "one query answered it")
		require.Equal(t, 1, countApproved(ds), "%+v", ds)
	})
	t.Run("a release it refuses does not", func(t *testing.T) {
		// Another volume's issue 4, by its year: the next form is asked.
		other := usenet("g4-2015", "Transmetropolitan 004 (2015) (Digital).cbz")
		mine := usenet("g4", "Transmetropolitan 04 (1997) (Digital) (ZoneKing-Empire).cbz")
		rpc := &byTextRPC{answers: map[string]schema.SearchResponse{
			"Transmetropolitan 004": one(other), "Transmetropolitan 04": one(mine), "Transmetropolitan 4": one(usenet("never", "asked")),
		}}
		resp, ds := run(t, rpc, schema.SearchTask{}, "4", 1997)
		require.Equal(t, []string{"Transmetropolitan 004", "Transmetropolitan 04"}, rpc.asked)
		require.Len(t, resp.Releases, 2, "the forms' answers are one answer")
		require.Equal(t, 1, countApproved(ds), "%+v", ds)
	})
	t.Run("nothing anywhere costs every form once", func(t *testing.T) {
		rpc := &byTextRPC{}
		resp, ds := run(t, rpc, schema.SearchTask{}, "4", 1997)
		require.Equal(t, []string{"Transmetropolitan 004", "Transmetropolitan 04", "Transmetropolitan 4"}, rpc.asked)
		require.Empty(t, resp.Releases)
		require.Empty(t, ds)
	})
	t.Run("a form that cannot be asked leaves the answer so far", func(t *testing.T) {
		rpc := &byTextRPC{fail: map[string]error{"Transmetropolitan 04": errors.New("index is down")}}
		_, _ = run(t, rpc, schema.SearchTask{}, "4", 1997)
		require.Equal(t, []string{"Transmetropolitan 004", "Transmetropolitan 04"}, rpc.asked)
	})
	t.Run("a person's search asked them all at once", func(t *testing.T) {
		rpc := &byTextRPC{}
		_, _ = run(t, rpc, schema.SearchTask{UserInvoked: true}, "4", 1997)
		require.Equal(t, []string{"Transmetropolitan 004"}, rpc.asked, "issueFallback asks nothing more of a person's search")
	})
}

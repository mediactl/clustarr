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

package media_test

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/mcp/media"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
	"github.com/mediactl/clustarr/pkg/recommend/prompt"
	"github.com/mediactl/clustarr/pkg/recommend/session"
	"github.com/mediactl/clustarr/test/recommendtest"
)

var declared = &recommend.PersonProfile{
	BirthYear: 1984, Sex: "zzsexzz", Region: "zzregionzz", Politics: "zzpoliticszz",
	Likes: []string{"slow burns", "heist films"}, Avoids: []string{"clowns"},
	Notes: "Prefers\nsubtitled films over dubs.",
}

// profileRig is a server for a person whose record carries p, over the
// profile the real producer builds from that record.
func profileRig(t *testing.T, p *recommend.PersonProfile) (*mcp.ClientSession, *media.Server) {
	t.Helper()
	mem := memory.Record{}
	tp := recommendtest.Profile(false, &mem, recommendtest.Loved()...)
	rec := tp.Record()
	rec.Profile = p
	srv := media.New(media.Options{
		Person: media.Person{
			Taste: tp, Signals: rec, Memory: mem, Titles: recommendtest.Catalog(),
			Ledger: tp.Ledger(), Declared: []recommend.Declared{recommendtest.Declared(1, 10)},
		},
		Now: func() time.Time { return recommendtest.Now },
	})
	st, ct := mcp.NewInMemoryTransports()
	ss, err := srv.MCP.Connect(t.Context(), st, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(), ct, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })
	return cs, srv
}

func shelf(t *testing.T, cs *mcp.ClientSession) *mcp.GetPromptResult {
	t.Helper()
	res, err := cs.GetPrompt(t.Context(), &mcp.GetPromptParams{
		Name: media.PromptShelf, Arguments: map[string]string{"collection": "recs"},
	})
	require.NoError(t, err)
	return res
}

func embedded(res *mcp.GetPromptResult, uri string) *mcp.EmbeddedResource {
	for _, m := range res.Messages {
		if er, ok := m.Content.(*mcp.EmbeddedResource); ok && er.Resource.URI == uri {
			return er
		}
	}
	return nil
}

func TestThePromptCarriesTheProfileParagraphAfterTheLedger(t *testing.T) {
	cs, _ := profileRig(t, declared)
	res := shelf(t, cs)
	er := embedded(res, media.URIProfile)
	require.NotNil(t, er, "the profile is a part of the session")
	assert.InDelta(t, 0.9, er.Annotations.Priority, 0)
	assert.Equal(t,
		"They were born in 1984. Sex: zzsexzz. Region: zzregionzz. Politics: zzpoliticszz. "+
			"They like: slow burns; heist films. They avoid: clowns (none of it is shown to you). "+
			"Notes about them: Prefers subtitled films over dubs.",
		er.Resource.Text, "one paragraph, in order, on one line")
	var uris []string
	for _, m := range res.Messages {
		if x, ok := m.Content.(*mcp.EmbeddedResource); ok {
			uris = append(uris, x.Resource.URI)
		}
	}
	require.GreaterOrEqual(t, len(uris), 2)
	assert.Equal(t, []string{media.URILedger, media.URIProfile}, uris[:2])

	read, err := cs.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: media.URIProfile})
	require.NoError(t, err)
	assert.Equal(t, er.Resource.Text, read.Contents[0].Text, "the resource and the part are the same text")
	list, err := cs.ListResources(t.Context(), nil)
	require.NoError(t, err)
	var listed bool
	for _, x := range list.Resources {
		listed = listed || x.URI == media.URIProfile
	}
	assert.True(t, listed, "the profile is among the server's resources")
}

func TestWithoutAProfileThePromptSaysSo(t *testing.T) {
	for name, p := range map[string]*recommend.PersonProfile{
		"nil": nil, "empty": {}, "blank words": {Sex: "  \n ", Likes: []string{" ", ""}},
	} {
		t.Run(name, func(t *testing.T) {
			cs, _ := profileRig(t, p)
			er := embedded(shelf(t, cs), media.URIProfile)
			require.NotNil(t, er)
			assert.Equal(t, "No profile was declared.", er.Resource.Text)
		})
	}
}

func TestOnlyWhatWasDeclaredIsTold(t *testing.T) {
	assert.Equal(t, "They like: westerns.", media.ProfileParagraph(&recommend.PersonProfile{Likes: []string{"westerns"}}))
	assert.Equal(t, "They were born in 1990.", media.ProfileParagraph(&recommend.PersonProfile{BirthYear: 1990}))
}

func TestTheParagraphIsBoundedWhateverTheRecord(t *testing.T) {
	long := strings.Repeat("x", 5000)
	many := make([]string, 200)
	for i := range many {
		many[i] = long
	}
	text := media.ProfileParagraph(&recommend.PersonProfile{
		BirthYear: 1984, Sex: long, Region: long, Politics: long, Likes: many, Avoids: many, Notes: long,
	})
	// 32 topics of 40 each, twice, three words of 80, notes of 1000, and the
	// words around them.
	assert.LessOrEqual(t, len(text), 2*32*42+3*100+1000+300)
	assert.Equal(t, 32, strings.Count(strings.SplitN(strings.SplitN(text, "They like: ", 2)[1], ".", 2)[0], "x")/media.MaxProfileTopic)
	assert.Less(t, session.Tokens(text), 3000, "a worst-case profile is a small part of a 32k context")
}

func TestTheProfileIsAKeptPartOfTheSessionAndCounted(t *testing.T) {
	cs, _ := profileRig(t, declared)
	res := shelf(t, cs)
	var parts []session.Part
	for _, m := range res.Messages[1:] {
		switch c := m.Content.(type) {
		case *mcp.EmbeddedResource:
			tier := session.Keep
			if strings.HasSuffix(c.Resource.URI, "/ledger") {
				tier = session.Ledger
			}
			parts = append(parts, session.Part{Name: c.Resource.URI, Text: c.Resource.Text, Tier: tier})
		case *mcp.TextContent:
			parts = append(parts, session.Part{Name: "Ask", Text: c.Text, Tier: session.Keep})
		}
	}
	with := session.New(session.DefaultContext, 0, prompt.Standing, parts)
	var without []session.Part
	for _, p := range parts {
		if p.Name != media.URIProfile {
			without = append(without, p)
		}
	}
	bare := session.New(session.DefaultContext, 0, prompt.Standing, without)
	assert.Greater(t, with.Estimate(), bare.Estimate(), "the session's estimate takes the profile in")
	with.Room(1000)
	assert.Contains(t, joined(with), "zzsexzz", "the session keeps the profile through its trimming")
}

func joined(s *session.Session) string {
	var b strings.Builder
	for _, m := range s.Messages() {
		b.WriteString(m.Content)
	}
	return b.String()
}

func TestNoProfileFieldIsLogged(t *testing.T) {
	var buf bytes.Buffer
	lg := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	prev := slog.Default()
	slog.SetDefault(lg)
	t.Cleanup(func() { slog.SetDefault(prev) })
	ctx := logging.NewContext(t.Context(), lg)

	cs, _ := profileRig(t, declared)
	_, err := cs.GetPrompt(ctx, &mcp.GetPromptParams{Name: media.PromptShelf, Arguments: map[string]string{"collection": "recs"}})
	require.NoError(t, err)
	_, err = cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: media.URIProfile})
	require.NoError(t, err)
	_, err = cs.GetPrompt(ctx, &mcp.GetPromptParams{Name: media.PromptShelf, Arguments: map[string]string{"collection": "nope"}})
	require.Error(t, err)

	for _, secret := range []string{"zzsexzz", "zzregionzz", "zzpoliticszz", "1984", "slow burns", "clowns", "subtitled"} {
		assert.NotContains(t, buf.String(), secret)
		assert.NotContains(t, err.Error(), secret, "nor an error")
	}
}

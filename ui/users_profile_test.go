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
package ui_test

import (
	"bytes"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/ui"
	"github.com/mediactl/clustarr/ui/actions"
)

// fullProfile is a profile with every field set, each a value no other
// text of the page or its logs holds.
func fullProfile() *catalogv1.PlexPersonProfile {
	return &catalogv1.PlexPersonProfile{
		BirthYear: 1987, Sex: "xsexvalue", Region: "xregionvalue", Politics: "xpoliticsvalue",
		Likes: []string{"xlikedwesterns", "xlikedheists"}, Avoids: []string{"xavoidhorror"}, Notes: "xnotesvalue prefers short films",
	}
}

var profileSecrets = []string{"1987", "xsexvalue", "xregionvalue", "xpoliticsvalue", "xlikedwesterns", "xavoidhorror", "xnotesvalue"}

// between is the text of s after the first from and before the next to.
func between(t *testing.T, s, from, to string) string {
	t.Helper()
	_, rest, ok := strings.Cut(s, from)
	require.True(t, ok, "no %q", from)
	text, _, ok := strings.Cut(rest, to)
	require.True(t, ok, "no %q after %q", to, from)
	return text
}

// postLogged posts form to path with every log line of the request kept.
func postLogged(t *testing.T, srv *ui.Server, path string, form url.Values) (*httptest.ResponseRecorder, string) {
	t.Helper()
	var buf bytes.Buffer
	ctx := logging.NewContext(t.Context(), slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	srv.Handler().ServeHTTP(rec, req)
	return rec, buf.String()
}

// The user editor holds the profile: it comes back as it was stored, an
// edit of it is saved with the share and the rest of the spec, and the
// whole section emptied clears it.
func TestTheUserEditorRoundTripsAndEditsTheProfile(t *testing.T) {
	spec := catalogv1.PlexUserSpec{Account: "alice@example.com", Share: fullShare(), Profile: fullProfile()}
	srv, c := usersServer(t, sharing(), plexUser("alice", spec))
	edit := get(t, srv, "/plex/users/"+usersNS+"/alice/edit")
	require.Equal(t, http.StatusOK, edit.Code)
	values := formValues(t, edit.Body.String(), "user-editor")

	rec := post(t, srv, "/plex/users/"+usersNS+"/alice", values)
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	var got catalogv1.PlexUser
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: usersNS, Name: "alice"}, &got))
	assert.Equal(t, fullProfile(), got.Spec.Profile, "an unedited form saves the profile as it was")
	assert.Equal(t, spec.Share, got.Spec.Share)

	values.Set("profile.birthYear", "1990")
	values.Set("profile.likes", "noir\n musicals ,noir")
	values.Set("profile.avoids", "")
	values.Set("profile.sex", "")
	require.Equal(t, http.StatusSeeOther, post(t, srv, "/plex/users/"+usersNS+"/alice", values).Code)
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: usersNS, Name: "alice"}, &got))
	assert.Equal(t, &catalogv1.PlexPersonProfile{
		BirthYear: 1990, Region: "xregionvalue", Politics: "xpoliticsvalue", Likes: []string{"noir", "musicals"}, Notes: "xnotesvalue prefers short films",
	}, got.Spec.Profile)

	for _, k := range []string{"birthYear", "sex", "region", "politics", "likes", "avoids", "notes"} {
		values.Set("profile."+k, "")
	}
	require.Equal(t, http.StatusSeeOther, post(t, srv, "/plex/users/"+usersNS+"/alice", values).Code)
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: usersNS, Name: "alice"}, &got))
	assert.Nil(t, got.Spec.Profile, "an empty section clears the profile")
}

// The help says what each field does and does not do.
func TestTheProfileSectionSaysWhatTheContextFieldsDoNotDo(t *testing.T) {
	srv, _ := usersServer(t, sharing(), plexUser("alice", catalogv1.PlexUserSpec{Account: "alice@example.com", Share: fullShare()}))
	body := get(t, srv, "/plex/users/"+usersNS+"/alice/edit").Body.String()
	section := between(t, body, `data-editor-section="profile"`, "</section>")

	text := between(t, section, "data-profile-context", "</p>")
	assert.Contains(t, text, "context the recommender's model reads")
	assert.Contains(t, text, "hide nothing")
	avoids := between(t, section, "data-profile-avoids", "</p>")
	for _, want := range []string{"hidden from them", "kept out of their recommendations", "owner is never filtered", "Plex restriction profile"} {
		assert.Contains(t, avoids, want)
	}
	for _, name := range []string{"profile.birthYear", "profile.sex", "profile.region", "profile.politics", "profile.likes", "profile.avoids", "profile.notes"} {
		assert.Contains(t, section, `name="`+name+`"`)
	}
}

// The owner's row opens the profile, which is saved to the PlexSharing
// alone; the owner is known only once the manager has read who that is.
func TestTheOwnersRowOpensTheOwnersProfile(t *testing.T) {
	ps := ownedSharing()
	ps.Spec.OwnerProfile = fullProfile()
	ps.Spec.Defaults = fullShare()
	srv, c := usersServer(t, ps)

	list := get(t, srv, "/plex/users").Body.String()
	requireTag(t, list, `data-action="edit-profile"`, `href="/plex/users/owner/profile"`)

	page := get(t, srv, "/plex/users/owner/profile")
	require.Equal(t, http.StatusOK, page.Code)
	assert.Contains(t, page.Body.String(), "Profile of The Boss")
	values := formValues(t, page.Body.String(), "owner-profile-editor")
	assert.Equal(t, "1987", values.Get("profile.birthYear"))
	values.Set("profile.politics", "")
	values.Set("profile.avoids", "xavoidhorror\nxavoidgore")

	rec := post(t, srv, "/plex/users/owner/profile", values)
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	var got catalogv1.PlexSharing
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: usersNS, Name: actions.PlexSharingName}, &got))
	want := fullProfile()
	want.Politics, want.Avoids = "", []string{"xavoidhorror", "xavoidgore"}
	assert.Equal(t, want, got.Spec.OwnerProfile)
	assert.Equal(t, fullShare(), got.Spec.Defaults, "the owner's profile is not the defaults")

	// Before the owner is read there is no owner to give a profile.
	srv, _ = usersServer(t, sharing())
	assert.Equal(t, http.StatusNotFound, get(t, srv, "/plex/users/owner/profile").Code)
	assert.NotContains(t, get(t, srv, "/plex/users").Body.String(), "edit-profile")
}

// A person's profile is in the post body and the page it is drawn on, and
// nowhere else: no log line of a save, no address it redirects to, no
// refusal's words, however the save ends.
func TestAProfileIsInNoLogLineNoAddressAndNoRefusal(t *testing.T) {
	srv, _ := usersServer(t, ownedSharing(),
		plexUser("alice", catalogv1.PlexUserSpec{Account: "alice@example.com", Share: fullShare()}))

	saves := map[string]string{"user": "/plex/users/" + usersNS + "/alice", "owner": "/plex/users/owner/profile"}
	for name, path := range saves {
		edit := path
		if name == "user" {
			edit += "/edit"
		}
		editor := "user-editor"
		if name == "owner" {
			editor = "owner-profile-editor"
		}
		values := formValues(t, get(t, srv, edit).Body.String(), editor)
		for k, v := range map[string]string{
			"birthYear": "1987", "sex": "xsexvalue", "region": "xregionvalue", "politics": "xpoliticsvalue",
			"likes": "xlikedwesterns", "avoids": "xavoidhorror", "notes": "xnotesvalue prefers short films",
		} {
			values.Set("profile."+k, v)
		}

		rec, logs := postLogged(t, srv, path, values)
		require.Equal(t, http.StatusSeeOther, rec.Code, name)
		assert.NotEmpty(t, logs, name+": the save logs its action")
		for _, secret := range profileSecrets {
			assert.NotContains(t, logs, secret, name+": a log line")
			assert.NotContains(t, rec.Header().Get("Location"), secret, name+": the redirect")
		}

		// Refused: the words say which field and its limit, not what was typed.
		bad := url.Values{}
		maps.Copy(bad, values)
		bad.Set("profile.birthYear", "xnotayear")
		bad.Set("profile.sex", strings.Repeat("xlongsex", 20))
		bad.Set("profile.likes", "xnoletters|=")
		rec, logs = postLogged(t, srv, path, bad)
		require.Equal(t, http.StatusBadRequest, rec.Code, name)
		body := rec.Body.String()
		alert := between(t, body, "data-editor-error", "</p>")
		for _, typed := range []string{"xnotayear", "xlongsex", "xnoletters"} {
			assert.NotContains(t, alert, typed, name+": the refusal")
			assert.NotContains(t, logs, typed, name+": the log")
		}
		for _, want := range []string{"birth year", "sex is at most 64 characters", "a topic in likes"} {
			assert.Contains(t, alert, want, name)
		}
		assert.NotContains(t, body, `action="`+path+`?`, name+": the form posts to a bare address")
	}
}

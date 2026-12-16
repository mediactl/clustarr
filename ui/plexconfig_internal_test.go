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
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/dataclient"
	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/ui/views"
)

type fakePlexServers struct {
	pb.PlexServerServiceClient
	servers []*pb.PlexServer
}

func (f fakePlexServers) ListPlexServers(context.Context, *pb.ListPlexServersRequest, ...grpc.CallOption) (*pb.ListPlexServersResponse, error) {
	return &pb.ListPlexServersResponse{PlexServers: f.servers}, nil
}

type fakePlexLibraries struct {
	pb.PlexLibraryServiceClient
	libraries []*pb.PlexLibrary
}

func (f fakePlexLibraries) ListPlexLibraries(context.Context, *pb.ListPlexLibrariesRequest, ...grpc.CallOption) (*pb.ListPlexLibrariesResponse, error) {
	return &pb.ListPlexLibrariesResponse{PlexLibraries: f.libraries}, nil
}

// condition is one as the PlexServer reconciler sets it, on generation 1.
func condition(kind string, status metav1.ConditionStatus, reason, message string) metav1.Condition {
	return metav1.Condition{Type: kind, Status: status, Reason: reason, Message: message, ObservedGeneration: 1, LastTransitionTime: metav1.Now()}
}

// declaredPlexServer is talos' PlexServer as the data service carries it, through
// the mapping the data service uses.
func declaredPlexServer(paused bool, applied metav1.Condition) *pb.PlexServer {
	srv := &catalogv1.PlexServer{
		ObjectMeta: metav1.ObjectMeta{Name: "plex", Namespace: "clustarr-system", Generation: 1},
		Spec: catalogv1.PlexServerSpec{
			Paused: paused, FriendlyName: "Cluster Plex", DebugLogging: new(false),
			MaintenanceWindow: &catalogv1.HourWindow{StartHour: 8, EndHour: 11}, LANNetworks: []string{"10.0.0.0/8"},
		},
		Status: catalogv1.PlexServerStatus{
			ObservedGeneration: 1, Source: "Declared", Leader: "cluster-plex-1",
			Providers: []catalogv1.PlexProviderStatus{
				{URI: "http://clustarr-ui:8080/plex/movies", Identifier: "tv.plex.agents.custom.clustarr.movies", State: "Registered"},
				{URI: "http://clustarr-ui:8080/plex/tv", State: "Refused", Message: "The provider supports unsupported metadata types"},
			},
			Undeclared: []string{"Home Videos"},
			Conditions: []metav1.Condition{applied},
		},
	}
	if paused {
		srv.Status.Plan = []string{`rename section 3 "Clustarr Movies" to "Movies"`}
	} else {
		srv.Status.LastAppliedAt = &metav1.Time{Time: time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)}
	}
	return mapping.PlexServers.Message(srv)
}

func plexLibrary(name, title string, typ catalogv1.PlexLibraryType, conds ...metav1.Condition) *pb.PlexLibrary {
	l := &catalogv1.PlexLibrary{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "clustarr-system", Generation: 1},
		Spec: catalogv1.PlexLibrarySpec{
			Title: title, Type: typ, Mode: catalogv1.PlexLibraryProjected, Agent: catalogv1.PlexAgentClustarr,
			Language: "en-US", RootFolderRefs: []string{name},
		},
		Status: catalogv1.PlexLibraryStatus{ObservedGeneration: 1, Conditions: conds},
	}
	if len(conds) > 0 && conds[0].Status == metav1.ConditionTrue {
		l.Status.SectionKey = "3"
		l.Status.Locations = []string{"/media/movies"}
	}
	return mapping.PlexLibraries.Message(l)
}

func plexConfigServer(t *testing.T, servers []*pb.PlexServer, libs []*pb.PlexLibrary) http.Handler {
	t.Helper()
	return NewServer(t.Context(), Options{AuthMode: AuthModeAnonymous, Data: &dataclient.Client{
		PlexServers: fakePlexServers{servers: servers}, PlexLibraries: fakePlexLibraries{libraries: libs},
	}}).Handler()
}

func TestThePlexPageSaysPlexIsTheChartsUntilAPlexServerIsDeclared(t *testing.T) {
	w := get(t, plexConfigServer(t, nil, nil), "/settings/plex")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "data-plex-undeclared")
	assert.NotContains(t, w.Body.String(), `data-plex-status=`)
}

func TestThePlexPageShowsTheDeclarationAndWhatClusterPlexAnswered(t *testing.T) {
	applied := condition(catalogv1.PlexConditionApplied, metav1.ConditionTrue, "Applied", "cluster-plex applied the declaration")
	libs := []*pb.PlexLibrary{
		plexLibrary("movies", "Movies", catalogv1.PlexLibraryMovie, applied,
			condition(catalogv1.PlexConditionDrifted, metav1.ConditionFalse, "OnAgent", "the section is on the declared agent")),
		plexLibrary("tv", "TV Shows", catalogv1.PlexLibraryShow,
			condition(catalogv1.PlexConditionApplied, metav1.ConditionFalse, "Rejected", "the provider was refused")),
	}
	w := get(t, plexConfigServer(t, []*pb.PlexServer{declaredPlexServer(false, applied)}, libs), "/settings/plex")
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	for _, want := range []string{
		`data-plex-status="applied"`, "cluster-plex-1", "16 Dec 12:00 UTC",
		"Cluster Plex", "08:00 to 11:00", "10.0.0.0/8",
		`data-plex-provider-state="Registered"`, `data-plex-provider-state="Refused"`, "Refused: The provider supports unsupported metadata types",
		`data-plex-library="movies"`, `data-plex-library-status="applied"`, "Section 3: /media/movies",
		`data-plex-library="tv"`, `data-plex-library-status="failed"`, "The provider was refused",
		`data-plex-undeclared-section="Home Videos"`,
	} {
		assert.Contains(t, body, want)
	}
	assert.NotContains(t, body, "data-plex-plan", "no plan unless paused")
}

func TestAPausedPlexServerShowsItsPlan(t *testing.T) {
	paused := condition(catalogv1.PlexConditionApplied, metav1.ConditionFalse, "Paused", "paused: cluster-plex answered a plan and changed nothing")
	w := get(t, plexConfigServer(t, []*pb.PlexServer{declaredPlexServer(true, paused)}, nil), "/settings/plex")
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, `data-plex-status="paused"`)
	assert.Contains(t, body, "data-plex-plan")
	assert.Contains(t, body, "rename section 3 &#34;Clustarr Movies&#34; to &#34;Movies&#34;")
}

func TestAStatusOfAnEarlierGenerationIsNotShownAsCurrent(t *testing.T) {
	applied := condition(catalogv1.PlexConditionApplied, metav1.ConditionTrue, "Applied", "")
	srv := declaredPlexServer(false, applied)
	srv.Generation = 2
	w := get(t, plexConfigServer(t, []*pb.PlexServer{srv}, nil), "/settings/plex")
	assert.Contains(t, w.Body.String(), `data-plex-status="pending"`)
}

func TestSettingsHasAPlexRow(t *testing.T) {
	applied := condition(catalogv1.PlexConditionApplied, metav1.ConditionTrue, "Applied", "")
	render := func(p *views.PlexConfig) string {
		var b strings.Builder
		require.NoError(t, views.Settings(views.SettingsLists{Plex: p}).Render(t.Context(), &b))
		return b.String()
	}
	body := render(&views.PlexConfig{
		Server:    declaredPlexServer(false, applied),
		Libraries: []*pb.PlexLibrary{plexLibrary("movies", "Movies", catalogv1.PlexLibraryMovie, applied)},
	})
	assert.Contains(t, body, `href="/settings/plex"`)
	assert.Contains(t, body, "Applied · 1 library")
	assert.Contains(t, render(&views.PlexConfig{}), "Configured by cluster-plex&#39;s chart")
	assert.NotContains(t, render(nil), `href="/settings/plex"`, "no data service, no row")
}

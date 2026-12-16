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

package actions

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mediactl/clustarr/pkg/data/dataclient"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
)

// Data is the manager's data service as the actions call it (ADR-0028):
// the typed clients of clustarr.v1. An action that is moved onto it holds
// no Kubernetes client and names no custom resource: it asks the service,
// which writes what the manager's controllers act on. The owner's ruling
// (2026-12-02): the ui "only uses the grpc client and never k8s
// clients/crds"; the actions move here one family at a time, and
// test/guards holds the list of the files still to move.
type Data struct {
	Downloads   pb.DownloadServiceClient
	Items       pb.ItemServiceClient
	Searches    pb.SearchServiceClient
	RootFolders pb.RootFolderServiceClient
	Series      pb.SeriesServiceClient
	Movies      pb.MovieServiceClient
	Artists     pb.ArtistServiceClient
	Albums      pb.AlbumServiceClient
	Authors     pb.AuthorServiceClient
	Books       pb.BookServiceClient
	Audiobooks  pb.AudiobookServiceClient
	Comics      pb.ComicServiceClient

	PlexCollections pb.PlexCollectionServiceClient
	PlexHubLayouts  pb.PlexHubLayoutServiceClient
	PlexUsers       pb.PlexUserServiceClient
	PlexInvites     pb.PlexInviteServiceClient
	PlexSharings    pb.PlexSharingServiceClient
	Recommendations pb.RecommendationServiceClient

	IptvProviders pb.IptvProviderServiceClient
	IptvChannels  pb.IptvChannelServiceClient

	ImportLists    pb.ImportListServiceClient
	IndexerProxies pb.IndexerProxyServiceClient
	Secrets        pb.SecretServiceClient

	QualityProfiles   pb.QualityProfileServiceClient
	Indexers          pb.IndexerServiceClient
	DownloadClients   pb.DownloadClientServiceClient
	MetadataProviders pb.MetadataProviderServiceClient
	SubtitleProviders pb.SubtitleProviderServiceClient
	SubtitleProfiles  pb.SubtitleProfileServiceClient
	TranscodeProfiles pb.TranscodeProfileServiceClient
}

// DataOf is the Data of a connection to the data service; the zero Data
// for none.
func DataOf(c *dataclient.Client) Data {
	if c == nil {
		return Data{}
	}
	return Data{
		Downloads: c.Downloads, Items: c.Items, Searches: c.Searches, RootFolders: c.RootFolders, Series: c.Series,
		Movies: c.Movies, Artists: c.Artists, Albums: c.Albums, Authors: c.Authors, Books: c.Books,
		Audiobooks: c.Audiobooks, Comics: c.Comics,
		PlexCollections: c.PlexCollections, PlexHubLayouts: c.PlexHubLayouts,
		PlexUsers: c.PlexUsers, PlexInvites: c.PlexInvites, PlexSharings: c.PlexSharings,
		Recommendations: c.Recommendations,
		IptvProviders: c.IptvProviders, IptvChannels: c.IptvChannels,
		QualityProfiles: c.QualityProfiles, Indexers: c.Indexers, DownloadClients: c.DownloadClients,
		MetadataProviders: c.MetadataProviders, SubtitleProviders: c.SubtitleProviders,
		SubtitleProfiles: c.SubtitleProfiles, TranscodeProfiles: c.TranscodeProfiles,
		ImportLists: c.ImportLists, IndexerProxies: c.IndexerProxies, Secrets: c.Secrets,
	}
}

// WithData gives the actions their data service. It returns a, or a new
// Actions when a is nil.
func (a *Actions) WithData(d Data) *Actions {
	if a == nil {
		a = &Actions{}
	}
	a.data = d
	return a
}

// What the data service refused, as a handler tells them apart.
var (
	// ErrNotFound: what the action names is not there.
	ErrNotFound = errors.New("actions: not found")
	// ErrConflict: it is there already, or it changed since it was read.
	ErrConflict = errors.New("actions: conflict")
	// ErrForbidden: the service does not let this caller do it.
	ErrForbidden = errors.New("actions: forbidden")
)

// dataErr is a call's error as the actions' own: the service's code as one
// of the sentinels a handler maps to its answer, with the service's
// message.
func dataErr(err error) error {
	if err == nil {
		return nil
	}
	st, ok := status.FromError(err)
	if !ok {
		return err
	}
	switch st.Code() {
	case codes.InvalidArgument, codes.OutOfRange:
		return fmt.Errorf("%w: %s", ErrInvalid, st.Message())
	case codes.NotFound:
		return fmt.Errorf("%w: %s", ErrNotFound, st.Message())
	case codes.AlreadyExists, codes.Aborted:
		return fmt.Errorf("%w: %s", ErrConflict, st.Message())
	case codes.PermissionDenied, codes.Unauthenticated:
		return fmt.Errorf("%w: %s", ErrForbidden, st.Message())
	case codes.Unavailable:
		return fmt.Errorf("%w: the data service is away: %s", ErrNoWriter, st.Message())
	}
	return fmt.Errorf("actions: %s", st.Message())
}

// MediaKind is the kind a route names ("movie", "series", "episode", ...)
// as the data service names it; the unspecified kind for a name that is
// none, which the service refuses.
func MediaKind(kind string) pb.MediaKind {
	return pb.MediaKind(pb.MediaKind_value["MEDIA_KIND_"+strings.ToUpper(kind)])
}

// ask is one call of the data service, under a span named for the action
// that makes it: ErrNoWriter when the service the action is of is not
// configured, else the call's answer, its error as the actions' own.
func ask[C comparable, R any](
	ctx context.Context, a *Actions, action string, service func(Data) C, call func(context.Context, C) (R, error),
) (R, error) {
	ctx, span := tracing.Start(ctx, "ui.actions."+action)
	defer span.End()
	var none C
	var c C
	if a != nil {
		c = service(a.data)
	}
	if c == none {
		tracing.RecordError(span, ErrNoWriter)
		var zero R
		return zero, ErrNoWriter
	}
	out, err := call(ctx, c)
	if err != nil {
		err = dataErr(err)
		tracing.RecordError(span, err)
		var zero R
		return zero, err
	}
	return out, nil
}

func itemService(d Data) pb.ItemServiceClient             { return d.Items }
func searchService(d Data) pb.SearchServiceClient         { return d.Searches }
func rootFolderService(d Data) pb.RootFolderServiceClient { return d.RootFolders }
func seriesService(d Data) pb.SeriesServiceClient         { return d.Series }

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

// Package dataclient connects to the manager's data service (ADR-0028,
// the design's §3A): the typed services of clustarr.v1 over gRPC, for a
// process that holds no cache of its own. Every read is a call: nothing is
// kept here.
//
// It links neither the library store, the bus nor a Kubernetes client: a
// process that reads through it needs the manager's address and nothing
// else.
package dataclient

import (
	"context"
	"fmt"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/metadata"

	"github.com/mediactl/clustarr/pkg/data/pb"
)

// maxMessageBytes is the largest message taken, as the server sends at most
// (dataserver.MaxMessageBytes).
const maxMessageBytes = 16 << 20

// Options configure a Client.
type Options struct {
	// Token is the bearer token the service asks for; empty sends none.
	Token string
	// Origin says which component the caller is ("ui"): the request
	// objects the service makes for it -- a search, a scan -- are labelled
	// with it. Empty, and any the service does not know, is the API's own.
	Origin string
	// DialOptions are added to the connection's (a test's in-memory dialer).
	DialOptions []grpc.DialOption
}

// OriginHeader is the call metadata a caller names itself in
// (Options.Origin).
const OriginHeader = "clustarr-origin"

// Client is a connection to the data service and its typed clients, one
// for each service of clustarr.v1.
type Client struct {
	conn *grpc.ClientConn

	// The library's items. Movies and Series (with their seasons and
	// episodes) carry their files; so do Albums (a track's), Books,
	// Audiobooks and Issues. Files is the files themselves and what is
	// asked of one.
	Movies     pb.MovieServiceClient
	Series     pb.SeriesServiceClient
	Artists    pb.ArtistServiceClient
	Albums     pb.AlbumServiceClient
	Authors    pb.AuthorServiceClient
	Books      pb.BookServiceClient
	Audiobooks pb.AudiobookServiceClient
	Comics     pb.ComicServiceClient
	Issues     pb.IssueServiceClient
	Files      pb.FileServiceClient

	// Getting them: the searches of the indexers, the downloads in hand,
	// and the indexers and download clients themselves.
	Searches  pb.SearchServiceClient
	Downloads pb.DownloadServiceClient
	Items     pb.ItemServiceClient
	// Library is the library page's query (the stateless ui design).
	Library pb.LibraryServiceClient
	// Activity is the dashboard's and the Activity pages' lists.
	Activity pb.ActivityServiceClient
	// Lookup is the Plex provider's reads.
	Lookup pb.LookupServiceClient
	// LiveTVGuide pages Live TV's playlists and guides.
	LiveTVGuide pb.LiveTVGuideServiceClient
	// The settings forms: each settings kind's form, and the credentials
	// a form collects, written and never read.
	SettingsForms      pb.SettingsFormServiceClient
	Secrets            pb.SecretServiceClient
	Indexers           pb.IndexerServiceClient
	IndexerDefinitions pb.IndexerDefinitionServiceClient
	IndexerProxies     pb.IndexerProxyServiceClient
	DownloadClients    pb.DownloadClientServiceClient

	// Where the library is kept and what is added to it.
	RootFolders      pb.RootFolderServiceClient
	LibraryScans     pb.LibraryScanServiceClient
	ImportLists      pb.ImportListServiceClient
	ImportExclusions pb.ImportExclusionServiceClient
	BacklogSearches  pb.BacklogSearchServiceClient

	// The profiles items are held to, and the providers they are described
	// and subtitled from.
	QualityProfiles   pb.QualityProfileServiceClient
	DelayProfiles     pb.DelayProfileServiceClient
	TranscodeProfiles pb.TranscodeProfileServiceClient
	SubtitleProfiles  pb.SubtitleProfileServiceClient
	OverlayProfiles   pb.OverlayProfileServiceClient
	MetadataProviders pb.MetadataProviderServiceClient
	SubtitleProviders pb.SubtitleProviderServiceClient

	// Recommend answers why a recommended collection holds what it holds.
	Recommend pb.RecommendServiceClient

	// Plex and Live TV.
	PlexCollections pb.PlexCollectionServiceClient
	PlexHubLayouts  pb.PlexHubLayoutServiceClient
	PlexUsers       pb.PlexUserServiceClient
	PlexInvites     pb.PlexInviteServiceClient
	PlexSharings    pb.PlexSharingServiceClient
	// PlexServers and PlexLibraries are read only (ADR-0032).
	PlexServers   pb.PlexServerServiceClient
	PlexLibraries pb.PlexLibraryServiceClient
	// Access answers what a plex.tv account may do (the ui's sign-in).
	Access        pb.AccessServiceClient
	IptvProviders pb.IptvProviderServiceClient
	IptvChannels  pb.IptvChannelServiceClient
	Models        pb.ModelServiceClient

	// Events is the changes of all of the above, as they are made.
	Events pb.EventServiceClient
}

// token is the bearer token as per-call credentials. The service is reached
// inside the cluster, in the clear, as the bus is.
type token string

func (t token) GetRequestMetadata(context.Context, ...string) (map[string]string, error) {
	return map[string]string{"authorization": "Bearer " + string(t)}, nil
}

func (token) RequireTransportSecurity() bool { return false }

// Dial is a client of the data service at target. It does not connect: the
// first call does, and a call made while the service is away fails and may
// be made again.
func Dial(target string, o Options) (*Client, error) {
	opts := []grpc.DialOption{
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(maxMessageBytes), grpc.MaxCallSendMsgSize(maxMessageBytes)),
		grpc.WithKeepaliveParams(keepalive.ClientParameters{Time: 30 * time.Second, Timeout: 10 * time.Second, PermitWithoutStream: true}),
	}
	if o.Token != "" {
		opts = append(opts, grpc.WithPerRPCCredentials(token(o.Token)))
	}
	if o.Origin != "" {
		opts = append(opts,
			grpc.WithChainUnaryInterceptor(func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, co ...grpc.CallOption) error {
				return invoker(metadata.AppendToOutgoingContext(ctx, OriginHeader, o.Origin), method, req, reply, cc, co...)
			}),
			grpc.WithChainStreamInterceptor(func(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, streamer grpc.Streamer, co ...grpc.CallOption) (grpc.ClientStream, error) {
				return streamer(metadata.AppendToOutgoingContext(ctx, OriginHeader, o.Origin), desc, cc, method, co...)
			}))
	}
	conn, err := grpc.NewClient(target, append(opts, o.DialOptions...)...)
	if err != nil {
		return nil, fmt.Errorf("dataclient: %w", err)
	}
	return &Client{
		conn:               conn,
		Movies:             pb.NewMovieServiceClient(conn),
		Series:             pb.NewSeriesServiceClient(conn),
		Artists:            pb.NewArtistServiceClient(conn),
		Albums:             pb.NewAlbumServiceClient(conn),
		Authors:            pb.NewAuthorServiceClient(conn),
		Books:              pb.NewBookServiceClient(conn),
		Audiobooks:         pb.NewAudiobookServiceClient(conn),
		Comics:             pb.NewComicServiceClient(conn),
		Issues:             pb.NewIssueServiceClient(conn),
		Files:              pb.NewFileServiceClient(conn),
		Searches:           pb.NewSearchServiceClient(conn),
		Downloads:          pb.NewDownloadServiceClient(conn),
		Items:              pb.NewItemServiceClient(conn),
		Library:            pb.NewLibraryServiceClient(conn),
		Activity:           pb.NewActivityServiceClient(conn),
		Lookup:             pb.NewLookupServiceClient(conn),
		LiveTVGuide:        pb.NewLiveTVGuideServiceClient(conn),
		SettingsForms:      pb.NewSettingsFormServiceClient(conn),
		Secrets:            pb.NewSecretServiceClient(conn),
		Indexers:           pb.NewIndexerServiceClient(conn),
		IndexerDefinitions: pb.NewIndexerDefinitionServiceClient(conn),
		IndexerProxies:     pb.NewIndexerProxyServiceClient(conn),
		DownloadClients:    pb.NewDownloadClientServiceClient(conn),
		RootFolders:        pb.NewRootFolderServiceClient(conn),
		LibraryScans:       pb.NewLibraryScanServiceClient(conn),
		ImportLists:        pb.NewImportListServiceClient(conn),
		ImportExclusions:   pb.NewImportExclusionServiceClient(conn),
		BacklogSearches:    pb.NewBacklogSearchServiceClient(conn),
		QualityProfiles:    pb.NewQualityProfileServiceClient(conn),
		DelayProfiles:      pb.NewDelayProfileServiceClient(conn),
		TranscodeProfiles:  pb.NewTranscodeProfileServiceClient(conn),
		SubtitleProfiles:   pb.NewSubtitleProfileServiceClient(conn),
		OverlayProfiles:    pb.NewOverlayProfileServiceClient(conn),
		MetadataProviders:  pb.NewMetadataProviderServiceClient(conn),
		SubtitleProviders:  pb.NewSubtitleProviderServiceClient(conn),
		PlexCollections:    pb.NewPlexCollectionServiceClient(conn),
		Recommend:          pb.NewRecommendServiceClient(conn),
		PlexHubLayouts:     pb.NewPlexHubLayoutServiceClient(conn),
		PlexUsers:          pb.NewPlexUserServiceClient(conn),
		PlexInvites:        pb.NewPlexInviteServiceClient(conn),
		PlexSharings:       pb.NewPlexSharingServiceClient(conn),
		PlexServers:        pb.NewPlexServerServiceClient(conn),
		PlexLibraries:      pb.NewPlexLibraryServiceClient(conn),
		Access:             pb.NewAccessServiceClient(conn),
		IptvProviders:      pb.NewIptvProviderServiceClient(conn),
		IptvChannels:       pb.NewIptvChannelServiceClient(conn),
		Models:             pb.NewModelServiceClient(conn),
		Events:             pb.NewEventServiceClient(conn),
	}, nil
}

// Close closes the connection.
func (c *Client) Close() error { return c.conn.Close() }

// Conn is the connection, for a service this package has no field for yet.
func (c *Client) Conn() *grpc.ClientConn { return c.conn }

// Ready says the connection to the service is up, asking for it when it is
// idle: what a readiness probe polls.
func (c *Client) Ready() bool {
	if c.conn.GetState() == connectivity.Idle {
		c.conn.Connect()
	}
	return c.conn.GetState() == connectivity.Ready
}

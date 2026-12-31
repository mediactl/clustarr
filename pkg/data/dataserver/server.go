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

// Package dataserver is the data service (ADR-0028, the design's §3A): the
// manager's data layer (pkg/data) served over gRPC as one typed service per
// family of things (clustarr.v1: MovieService, ...), for the ui and any
// other workload that reads or writes what the manager holds. A service
// maps its messages to the custom resources and library rows that hold
// them (pkg/data/mapping); the layer chooses the store.
package dataserver

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/iptv/tables"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
)

const (
	// DefaultPageSize and MaxPageSize bound a list's page.
	DefaultPageSize = 50
	MaxPageSize     = 500
	// MaxMessageBytes is the largest message either side takes: a page of
	// MaxPageSize items with their files.
	MaxMessageBytes = 16 << 20
	// FieldManager is the field manager of a write made through the
	// service.
	FieldManager = "clustarr-api"
	// OriginAPI labels a request object the service created for a caller
	// that is no component of clustarr's.
	OriginAPI = "api"
	// OriginHeader is the call metadata a caller names itself in
	// (dataclient.Options.Origin).
	OriginHeader = "clustarr-origin"
)

// origin is the label of a request object made for the caller of ctx: the
// ui's for the ui (clustarrv1.OriginUI, as its own writes were labelled),
// else the API's. What a caller says of itself is a label and nothing
// more, and the one origin a controller acts on -- the lineup's, which
// marks the channels the lineup controller may remove -- is not a caller's
// to claim.
func origin(ctx context.Context) string {
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		if v := md.Get(OriginHeader); len(v) == 1 && v[0] == clustarrv1.OriginUI {
			return clustarrv1.OriginUI
		}
	}
	return OriginAPI
}

// Options configure the service.
type Options struct {
	// Token, when set, is the bearer token every call but a health check
	// must carry. Empty answers anyone who can reach the port.
	Token string
	// Namespace is the namespace the install's objects live in: an id on
	// the wire is a name in it.
	Namespace string
	// Now is the clock a request's time is read from; time.Now when nil.
	Now func() time.Time
	// Secrets writes the Secrets the settings forms fill; with none the
	// secret service refuses every write.
	Secrets SecretWriter
	// Guides reads Live TV's playlists and guides as rows (the Live TV rows
	// design); with none the guide service is unavailable.
	Guides *tables.Reader
	// Recommend is the recommender's buckets, which RecommendService.Why
	// reads; with none it answers Unavailable.
	Recommend *Recommend
	// PlexAccounts is plex.tv on the owner's token, which
	// PlexSharingService.SetPlexAvatar asks; with none, or one that sets no
	// image, the call is refused.
	PlexAccounts *PlexAccounts
	// Artwork keeps the images a person uploads (ItemService.UploadArtwork);
	// with none the call answers Unavailable.
	Artwork *Artwork
}

// Server is the typed services over a Layer.
type Server struct {
	layer     *data.Layer
	namespace string
	now       func() time.Time
	secrets   SecretWriter
	// cards is the library's cards by their items' versions
	// (libraryService).
	cards *cardMemo
	// plexAccounts is plex.tv on the owner's token (SetPlexAvatar).
	plexAccounts *PlexAccounts
	// guides reads Live TV's rows (liveTVGuideService).
	guides *tables.Reader
	// recommend is Options.Recommend.
	recommend *Recommend
	// artwork is Options.Artwork.
	artwork *Artwork
}

// New is the services over layer.
func New(layer *data.Layer, o Options) *Server {
	now := o.Now
	if now == nil {
		now = time.Now
	}
	return &Server{layer: layer, namespace: o.Namespace, now: now, secrets: o.Secrets, cards: &cardMemo{}, guides: o.Guides, recommend: o.Recommend, plexAccounts: o.PlexAccounts, artwork: o.Artwork}
}

// NewGRPC is a gRPC server holding the typed services and the standard
// health service, with the token check, the counts and a span on every
// call.
func NewGRPC(layer *data.Layer, o Options) *grpc.Server {
	g := grpc.NewServer(
		grpc.ChainUnaryInterceptor(unary(o.Token)),
		grpc.ChainStreamInterceptor(stream(o.Token)),
		grpc.MaxRecvMsgSize(MaxMessageBytes),
		grpc.MaxSendMsgSize(MaxMessageBytes),
		// A reader that is gone is found by a ping, so its Watch ends and
		// its kind's feed stops being followed for it.
		grpc.KeepaliveParams(keepalive.ServerParameters{Time: 30 * time.Second, Timeout: 10 * time.Second}),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{MinTime: 10 * time.Second, PermitWithoutStream: true}),
	)
	s := New(layer, o)
	// The typed services of clustarr.v1, one for each kind, and the ones
	// that are requests of no kind: of downloads, of files, of changes.
	pb.RegisterMovieServiceServer(g, movieService{Server: s})
	pb.RegisterLibraryServiceServer(g, libraryService{Server: s})
	pb.RegisterActivityServiceServer(g, activityService{Server: s})
	pb.RegisterLookupServiceServer(g, lookupService{Server: s})
	pb.RegisterLiveTVGuideServiceServer(g, liveTVGuideService{Server: s})
	pb.RegisterSeriesServiceServer(g, seriesService{Server: s})
	pb.RegisterRootFolderServiceServer(g, rootFolderService{Server: s})
	pb.RegisterPlexCollectionServiceServer(g, plexCollectionService{Server: s})
	pb.RegisterRecommendServiceServer(g, recommendService{Server: s})
	pb.RegisterPlexHubLayoutServiceServer(g, plexHubLayoutService{Server: s})
	pb.RegisterPlexUserServiceServer(g, plexUserService{Server: s})
	pb.RegisterPlexInviteServiceServer(g, plexInviteService{Server: s})
	pb.RegisterPlexSharingServiceServer(g, plexSharingService{Server: s})
	pb.RegisterPlexServerServiceServer(g, plexServerService{Server: s})
	pb.RegisterPlexLibraryServiceServer(g, plexLibraryService{Server: s})
	pb.RegisterAccessServiceServer(g, accessService{Server: s})
	pb.RegisterQualityProfileServiceServer(g, qualityProfileService{Server: s})
	pb.RegisterDelayProfileServiceServer(g, delayProfileService{Server: s})
	pb.RegisterTranscodeProfileServiceServer(g, transcodeProfileService{Server: s})
	pb.RegisterSubtitleProfileServiceServer(g, subtitleProfileService{Server: s})
	pb.RegisterOverlayProfileServiceServer(g, overlayProfileService{Server: s})
	pb.RegisterMetadataProviderServiceServer(g, metadataProviderService{Server: s})
	pb.RegisterSubtitleProviderServiceServer(g, subtitleProviderService{Server: s})
	pb.RegisterImportListServiceServer(g, importListService{Server: s})
	pb.RegisterImportExclusionServiceServer(g, importExclusionService{Server: s})
	pb.RegisterBacklogSearchServiceServer(g, backlogSearchService{Server: s})
	pb.RegisterLibraryScanServiceServer(g, libraryScanService{Server: s})
	pb.RegisterIndexerServiceServer(g, indexerService{Server: s})
	pb.RegisterIndexerDefinitionServiceServer(g, indexerDefinitionService{Server: s})
	pb.RegisterIndexerProxyServiceServer(g, indexerProxyService{Server: s})
	pb.RegisterDownloadClientServiceServer(g, downloadClientService{Server: s})
	pb.RegisterSearchServiceServer(g, searchService{Server: s})
	pb.RegisterDownloadServiceServer(g, downloadService{Server: s})
	pb.RegisterItemServiceServer(g, itemService{Server: s})
	pb.RegisterArtistServiceServer(g, artistService{Server: s})
	pb.RegisterAlbumServiceServer(g, albumService{Server: s})
	pb.RegisterAuthorServiceServer(g, authorService{Server: s})
	pb.RegisterBookServiceServer(g, bookService{Server: s})
	pb.RegisterAudiobookServiceServer(g, audiobookService{Server: s})
	pb.RegisterComicServiceServer(g, comicService{Server: s})
	pb.RegisterIssueServiceServer(g, issueService{Server: s})
	pb.RegisterIptvProviderServiceServer(g, iptvProviderService{Server: s})
	pb.RegisterIptvChannelServiceServer(g, iptvChannelService{Server: s})
	pb.RegisterModelServiceServer(g, modelService{Server: s})
	pb.RegisterFileServiceServer(g, fileService{Server: s})
	pb.RegisterEventServiceServer(g, eventService{Server: s})
	pb.RegisterSettingsFormServiceServer(g, settingsFormService{Server: s})
	pb.RegisterSecretServiceServer(g, secretService{Server: s})
	// Every service is one layer's: they serve together or not at all.
	h := health.NewServer()
	for name := range g.GetServiceInfo() {
		h.SetServingStatus(name, healthpb.HealthCheckResponse_SERVING)
	}
	healthpb.RegisterHealthServer(g, h)
	return g
}

// Serve serves the data service on lis until ctx ends, then stops: calls
// in flight get a few seconds, and every Watch is cut.
func Serve(ctx context.Context, lis net.Listener, layer *data.Layer, o Options) error {
	ctx = logging.Subsystem(ctx, "data.server")
	g := NewGRPC(layer, o)
	done := make(chan error, 1)
	go func() { done <- g.Serve(lis) }()
	logging.FromContext(ctx).Info("the data service is serving", "addr", lis.Addr().String(), "token", o.Token != "")
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	stopped := make(chan struct{})
	go func() {
		g.GracefulStop()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		g.Stop()
	}
	return nil
}

// method is a full method name's last part ("Get").
func method(full string) string { return full[strings.LastIndex(full, "/")+1:] }

func authorize(ctx context.Context, full, token string) error {
	if token == "" || strings.HasPrefix(full, "/grpc.health.v1.Health/") {
		return nil
	}
	md, _ := metadata.FromIncomingContext(ctx)
	for _, v := range md.Get("authorization") {
		if got, ok := strings.CutPrefix(v, "Bearer "); ok && subtle.ConstantTimeCompare([]byte(got), []byte(token)) == 1 {
			return nil
		}
	}
	return status.Error(codes.Unauthenticated, "data: the call carries no valid token")
}

func unary(token string) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (resp any, err error) {
		m := method(info.FullMethod)
		start := time.Now()
		ctx, span := tracing.Start(logging.Subsystem(ctx, "data.server"), "data."+m)
		defer func() {
			tracing.RecordError(span, err)
			span.End()
			metrics.DataRequests.WithLabelValues(m, status.Code(err).String()).Inc()
			metrics.DataRequestSeconds.WithLabelValues(m).Observe(time.Since(start).Seconds())
		}()
		if err := authorize(ctx, info.FullMethod, token); err != nil {
			return nil, err
		}
		return handler(ctx, req)
	}
}

// streamCtx is a server stream under another context.
type streamCtx struct {
	grpc.ServerStream
	ctx context.Context
}

func (s streamCtx) Context() context.Context { return s.ctx }

func stream(token string) grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) (err error) {
		m := method(info.FullMethod)
		start := time.Now()
		ctx, span := tracing.Start(logging.Subsystem(ss.Context(), "data.server"), "data."+m)
		defer func() {
			tracing.RecordError(span, err)
			span.End()
			metrics.DataRequests.WithLabelValues(m, status.Code(err).String()).Inc()
			if m != "Watch" {
				metrics.DataRequestSeconds.WithLabelValues(m).Observe(time.Since(start).Seconds())
			}
		}()
		if err := authorize(ctx, info.FullMethod, token); err != nil {
			return err
		}
		return handler(srv, streamCtx{ServerStream: ss, ctx: ctx})
	}
}

// refusal turns the layer's error into the call's status: the apiserver's
// reason as the gRPC code a client branches on, and its message.
func refusal(err error) error {
	if err == nil {
		return nil
	}
	if _, ok := status.FromError(err); ok {
		return err
	}
	switch {
	case errors.Is(err, context.Canceled):
		return status.Error(codes.Canceled, err.Error())
	case errors.Is(err, context.DeadlineExceeded):
		return status.Error(codes.DeadlineExceeded, err.Error())
	case errors.Is(err, data.ErrSlow):
		return status.Error(codes.ResourceExhausted, err.Error())
	case errors.Is(err, data.ErrExpired):
		return status.Error(codes.OutOfRange, err.Error())
	case errors.Is(err, data.ErrStopped):
		return status.Error(codes.Unavailable, err.Error())
	}
	var api apierrors.APIStatus
	if !errors.As(err, &api) {
		return status.Error(codes.Internal, err.Error())
	}
	st := api.Status()
	code := codes.Unknown
	switch st.Reason {
	case metav1.StatusReasonNotFound:
		code = codes.NotFound
	case metav1.StatusReasonAlreadyExists:
		code = codes.AlreadyExists
	case metav1.StatusReasonConflict:
		code = codes.Aborted
	case metav1.StatusReasonInvalid, metav1.StatusReasonBadRequest:
		code = codes.InvalidArgument
	case metav1.StatusReasonForbidden:
		code = codes.PermissionDenied
	case metav1.StatusReasonUnauthorized:
		code = codes.Unauthenticated
	case metav1.StatusReasonTimeout, metav1.StatusReasonServerTimeout:
		code = codes.DeadlineExceeded
	case metav1.StatusReasonTooManyRequests:
		code = codes.ResourceExhausted
	case metav1.StatusReasonMethodNotAllowed, metav1.StatusReasonNotAcceptable, metav1.StatusReasonUnsupportedMediaType:
		code = codes.Unimplemented
	case metav1.StatusReasonGone, metav1.StatusReasonExpired:
		code = codes.OutOfRange
	case metav1.StatusReasonServiceUnavailable:
		code = codes.Unavailable
	case metav1.StatusReasonInternalError:
		code = codes.Internal
	}
	return status.Error(code, st.Message)
}

// read reads one object of gvk by its id and decodes it into obj.
func (s *Server) read(ctx context.Context, gvk schema.GroupVersionKind, id string, obj client.Object) error {
	if id == "" {
		return status.Error(codes.InvalidArgument, "the request names no id")
	}
	got, err := s.layer.Get(ctx, gvk, client.ObjectKey{Namespace: s.namespace, Name: id}, nil)
	if err != nil {
		return err
	}
	return decodeObject(got, obj)
}

// itemRead narrows the rows eachItem reads: where picks them, mask cuts
// each to the paths it names. A custom resource is read whole from the
// cache: neither narrows it.
type itemRead struct {
	where []data.Match
	mask  []string
}

// eachItem is the one read of a whole item kind: it hands visit each object
// of gvk in the server's namespace, with its name and resource version, and
// decode, which answers the object itself. While the kind is a custom
// resource the object is the manager's cache's own, never copied or
// encoded; once it is a row of the library store (ADR-0024, ADR-0030) it
// is decoded from the row, and only when visit asks -- a caller that keeps
// its own derivation by resource version decodes only what changed. visit
// neither keeps nor changes the object.
func (s *Server) eachItem(ctx context.Context, gvk schema.GroupVersionKind, object func() client.Object, r itemRead,
	visit func(name, version string, decode func() (client.Object, error)) error,
) error {
	if s.layer.InStore(gvk) {
		_, err := s.layer.List(ctx, gvk, data.Query{Namespace: s.namespace, Where: r.where, Mask: r.mask}, func(o data.Object) error {
			return visit(o.Name, o.ResourceVersion, func() (client.Object, error) {
				obj := object()
				return obj, decodeObject(o, obj)
			})
		})
		return err
	}
	return s.layer.Cached(ctx, gvk, s.namespace, func(o client.Object) error {
		return visit(o.GetName(), o.GetResourceVersion(), func() (client.Object, error) { return o, nil })
	})
}

// decodeObject decodes an object of the layer into its Go type.
func decodeObject(o data.Object, obj client.Object) error {
	if err := json.Unmarshal(o.JSON, obj); err != nil {
		return status.Errorf(codes.Internal, "decode %s %s: %v", o.GVK.Kind, o.Name, err)
	}
	if o.ResourceVersion != "" {
		obj.SetResourceVersion(o.ResourceVersion)
	}
	return nil
}

// patch applies a merge patch to the object of gvk an id names and decodes
// it into obj as it then stands.
func (s *Server) patch(ctx context.Context, gvk schema.GroupVersionKind, id string, patch []byte, obj client.Object) error {
	if id == "" {
		return status.Error(codes.InvalidArgument, "the request names no id")
	}
	got, err := s.layer.Patch(ctx, gvk, client.ObjectKey{Namespace: s.namespace, Name: id}, data.MergePatch, patch,
		data.WriteOptions{FieldManager: FieldManager})
	if err != nil {
		return err
	}
	return decodeObject(got, obj)
}

// create stores obj, a new object of gvk, and decodes it into obj as stored.
func (s *Server) create(ctx context.Context, gvk schema.GroupVersionKind, obj client.Object) error {
	return s.createChecked(ctx, gvk, obj, false)
}

// createChecked is create, or with dryRun the apiserver's check of it,
// storing nothing; obj is then what the create would have stored. Every
// object the service makes is labelled with whom it was made for (origin),
// unless it says so itself.
func (s *Server) createChecked(ctx context.Context, gvk schema.GroupVersionKind, obj client.Object, dryRun bool) error {
	if name := obj.GetName(); name != "" {
		if errs := validation.IsDNS1123Subdomain(name); len(errs) > 0 {
			return status.Errorf(codes.InvalidArgument, "the name %q: %s", name, strings.Join(errs, "; "))
		}
	}
	if labels := obj.GetLabels(); labels[clustarrv1.LabelOrigin] == "" {
		if labels == nil {
			labels = map[string]string{}
		}
		labels[clustarrv1.LabelOrigin] = origin(ctx)
		obj.SetLabels(labels)
	}
	doc, err := json.Marshal(obj)
	if err != nil {
		return status.Errorf(codes.Internal, "encode the %s: %v", gvk.Kind, err)
	}
	made, err := s.layer.Create(ctx, gvk, doc, data.WriteOptions{FieldManager: FieldManager, DryRun: dryRun})
	if err != nil {
		return err
	}
	return decodeObject(made, obj)
}

// search asks for a search of the indexers for the item ref names (one
// season of it, when named), grabbing the best release: a Search request
// object, which the search controller acts on. It answers the search's id.
func (s *Server) search(ctx context.Context, ref commonv1.MediaRef, season *int32) (string, error) {
	search := &catalogv1.Search{Spec: catalogv1.SearchSpec{MediaRef: &ref, Season: season, GrabBest: true}}
	search.APIVersion, search.Kind = catalogv1.GroupVersion.String(), "Search"
	search.Namespace, search.GenerateName = s.namespace, ref.Name+"-"
	search.Labels = map[string]string{clustarrv1.LabelOrigin: origin(ctx)}
	if err := s.create(ctx, searchKind, search); err != nil {
		return "", err
	}
	return search.Name, nil
}

// boolMatch picks the objects whose boolean at path is v. A false one is
// left out of a stored object, so false also picks the objects with none.
func boolMatch(path string, v bool) data.Match {
	if v {
		return data.Match{Path: path, Values: []string{"true"}}
	}
	return data.Match{Path: path, Values: []string{"false"}, OrAbsent: true}
}

// pageSize is a request's page size within the service's bounds.
func pageSize(n int32) int64 {
	switch {
	case n <= 0:
		return DefaultPageSize
	case n > MaxPageSize:
		return MaxPageSize
	}
	return int64(n)
}

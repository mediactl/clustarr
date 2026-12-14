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

package iptvprovider

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/app/livetv/index"
	"github.com/mediactl/clustarr/app/livetv/tunerconfig"
	"github.com/mediactl/clustarr/pkg/iptv"
	"github.com/mediactl/clustarr/pkg/iptv/livetvstore"
	"github.com/mediactl/clustarr/pkg/iptv/plexguide"
	"github.com/mediactl/clustarr/pkg/iptv/xmltv"
)

// resolved is a provider's server and credentials, its Secrets read.
type resolved struct {
	server, username, password string
	// plexToken is spec.plexGuide.credentialsRef's token; plexTokenError
	// why there is none. The Secret is another system's (cluster-plex's),
	// so its absence is the Plex guide's failure, never Valid=False.
	plexToken, plexTokenError string
	// guideToken is spec.guideSources.plex.credentialsRef's token, read the
	// same way; guideTokenError says why there is none, and guideTokenReason
	// is GuideSourcesReady's reason for it (SecretNotFound,
	// SecretKeyNotFound).
	guideToken, guideTokenError, guideTokenReason string
	// refs names the Secrets those came from, each with the resourceVersion
	// read: the plan carries them to the Live TV executor, which reads the
	// values itself, and a Secret rewritten in place is a new plan.
	refs tunerconfig.SecretRefs
}

// NormalizeServer is spec.server as the panel's root: a scheme (https when
// it names none), a host[:port] and any path, with no trailing slash, query,
// fragment or userinfo.
func NormalizeServer(server string) (string, error) {
	s := strings.TrimSpace(server)
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	switch {
	case err != nil:
		return "", err
	case u.Scheme != "http" && u.Scheme != "https":
		return "", fmt.Errorf("scheme %q is neither http nor https", u.Scheme)
	case u.Host == "":
		return "", errors.New("no host")
	case u.User != nil, u.RawQuery != "", u.Fragment != "":
		return "", errors.New("credentials, a query or a fragment do not belong in server; the credentials go in credentialsRef")
	}
	return u.Scheme + "://" + u.Host + strings.TrimRight(u.EscapedPath(), "/"), nil
}

// ValidateSourceURL checks spec.guideURL and spec.playlistURL: an http or
// https URL with a host, its credential placeholders left in (they parse as
// path or query text).
func ValidateSourceURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	switch {
	case err != nil:
		return errors.New("does not parse as a URL")
	case u.Scheme != "http" && u.Scheme != "https":
		return fmt.Errorf("scheme %q is neither http nor https", u.Scheme)
	case u.Host == "":
		return errors.New("no host")
	case u.User != nil:
		return errors.New("credentials do not belong in the URL's userinfo; name {username} and {password} instead")
	}
	return nil
}

// resolve reads the provider's server and credentials. A bad server, or a
// missing Secret or key, is a Valid=False condition naming it, never a
// credential.
func (r *Reconciler) resolve(ctx context.Context, p *clustarrv1.IPTVProvider) (resolved, metav1.Condition) {
	out, valid := r.resolveAccount(ctx, p)
	if valid.Status != metav1.ConditionTrue {
		return out, valid
	}
	if g := p.Spec.PlexGuide; g != nil {
		var version string
		out.plexToken, _, out.plexTokenError, version = r.plexToken(ctx, p.Namespace, g.CredentialsRef)
		out.refs.PlexGuide = &tunerconfig.KeyRef{Name: g.CredentialsRef.Name, Key: g.CredentialsRef.Key, Version: version}
	}
	if gs := p.Spec.GuideSources; gs != nil && gs.Plex != nil {
		var version string
		out.guideToken, out.guideTokenReason, out.guideTokenError, version = r.plexToken(ctx, p.Namespace, gs.Plex.CredentialsRef)
		out.refs.GuideSources = &tunerconfig.KeyRef{Name: gs.Plex.CredentialsRef.Name, Key: gs.Plex.CredentialsRef.Key, Version: version}
	}
	return out, valid
}

// plexToken reads a Plex account token from a Secret key, trimmed. Without
// one, reason (SecretNotFound, SecretKeyNotFound) and message say why,
// naming the Secret and key, never a value. version is the Secret's
// resourceVersion as read, "" for one that could not be.
func (r *Reconciler) plexToken(ctx context.Context, namespace string, ref corev1.SecretKeySelector) (token, reason, message, version string) {
	var s corev1.Secret
	err := r.SecretReader.Get(ctx, types.NamespacedName{Namespace: namespace, Name: ref.Name}, &s)
	switch {
	case apierrors.IsNotFound(err):
		return "", clustarrv1.ReasonSecretNotFound, fmt.Sprintf("the Plex token Secret %s/%s does not exist", namespace, ref.Name), ""
	case err != nil:
		return "", clustarrv1.ReasonSecretNotFound, fmt.Sprintf("the Plex token Secret %s/%s cannot be read: %v", namespace, ref.Name, err), ""
	}
	if v := bytes.TrimSpace(s.Data[ref.Key]); len(v) > 0 {
		return string(v), "", "", s.ResourceVersion
	}
	return "", clustarrv1.ReasonSecretKeyNotFound, fmt.Sprintf("the Plex token Secret %s/%s has no key %q", namespace, ref.Name, ref.Key), s.ResourceVersion
}

// resolveAccount reads the panel's or playlist's settings and credentials.
func (r *Reconciler) resolveAccount(ctx context.Context, p *clustarrv1.IPTVProvider) (resolved, metav1.Condition) {
	invalid := func(reason, format string, args ...any) (resolved, metav1.Condition) {
		return resolved{}, metav1.Condition{Type: clustarrv1.ConditionValid, Status: metav1.ConditionFalse, Reason: reason, Message: fmt.Sprintf(format, args...)}
	}
	m3u := p.Spec.TypeOrDefault() == clustarrv1.ProviderTypeM3U
	out := resolved{refs: tunerconfig.SecretRefs{Namespace: p.Namespace}}
	if m3u {
		if err := ValidateSourceURL(p.Spec.PlaylistURL); err != nil {
			return invalid(clustarrv1.ReasonInvalidPlaylistURL, "playlistURL %s: %v", iptv.Redact(p.Spec.PlaylistURL), err)
		}
	} else {
		server, err := NormalizeServer(p.Spec.Server)
		if err != nil {
			return invalid(clustarrv1.ReasonInvalidServer, "server %q: %v", p.Spec.Server, err)
		}
		out.server = server
	}
	if g := p.Spec.GuideURL; g != "" {
		if err := ValidateSourceURL(g); err != nil {
			return invalid(clustarrv1.ReasonInvalidGuideURL, "guideURL %s: %v", iptv.Redact(g), err)
		}
	}
	for i, g := range p.Spec.ExtraGuideURLs {
		if err := ValidateSourceURL(g); err != nil {
			return invalid(clustarrv1.ReasonInvalidGuideURL, "extraGuideURLs[%d] %s: %v", i, iptv.Redact(g), err)
		}
	}
	name := p.Spec.CredentialsRef.Name
	if m3u && name == "" {
		// An M3U provider whose URLs name no credential needs no Secret.
		return out, metav1.Condition{Type: clustarrv1.ConditionValid, Status: metav1.ConditionTrue, Reason: "Valid", Message: "the playlist URL parses"}
	}
	var s corev1.Secret
	err := r.SecretReader.Get(ctx, types.NamespacedName{Namespace: p.Namespace, Name: name}, &s)
	switch {
	case apierrors.IsNotFound(err):
		return invalid(clustarrv1.ReasonSecretNotFound, "Secret %s/%s does not exist", p.Namespace, name)
	case err != nil:
		return invalid(clustarrv1.ReasonSecretNotFound, "Secret %s/%s cannot be read: %v", p.Namespace, name, err)
	}
	out.refs.Account = &tunerconfig.KeyRef{Name: name, Version: s.ResourceVersion}
	for key, dst := range map[string]*string{clustarrv1.CredentialsKeyUsername: &out.username, clustarrv1.CredentialsKeyPassword: &out.password} {
		// kubectl --from-file and a YAML "|" block both end the value in a
		// newline, which no credential carries.
		v := bytes.TrimSpace(s.Data[key])
		if len(v) == 0 {
			return invalid(clustarrv1.ReasonSecretKeyNotFound, "Secret %s/%s has no key %q", p.Namespace, name, key)
		}
		*dst = string(v)
	}
	msg := "the server parses and the credentials Secret holds both keys"
	if m3u {
		msg = "the playlist URL parses and the credentials Secret holds both keys"
	}
	return out, metav1.Condition{Type: clustarrv1.ConditionValid, Status: metav1.ConditionTrue, Reason: "Valid", Message: msg}
}

// buildConfig is the provider as the tuner sees it: every spec field read
// through its accessor, its credentials resolved, its channels mapped, its
// blocks as planned.
func buildConfig(p *clustarrv1.IPTVProvider, blocks []tunerconfig.BlockConfig, res resolved, channels []clustarrv1.IPTVChannel) tunerconfig.Config {
	c := tunerconfig.Config{
		Key:                 types.NamespacedName{Namespace: p.Namespace, Name: p.Name},
		Blocks:              blocks,
		Type:                string(p.Spec.TypeOrDefault()),
		Server:              res.server,
		PlaylistURLTemplate: p.Spec.PlaylistURL,
		Username:            res.username,
		Password:            res.password,
		GuideURL:            p.Spec.GuideURL,
		ExtraGuideURLs:      slices.Clone(p.Spec.ExtraGuideURLs),
		Tuners:              p.Spec.TunersOverride(),
		UserAgent:           p.Spec.UserAgentOrDefault(),
		Every:               p.Spec.RefreshOrDefault(),
		Buffer:              int(p.Spec.Stream.BufferOrDefault()),
		Linger:              p.Spec.Stream.LingerOrDefault(),
		Language:            p.Spec.Stream.LanguageOrDefault(),
		Refresh:             p.Annotations[clustarrv1.AnnotationLiveTVRefresh],
		UserAgents:          slices.Clone(p.Spec.Stream.UserAgents),
	}
	if g := p.Spec.PlexGuide; g != nil {
		c.Plex = &tunerconfig.PlexConfig{LineupID: g.LineupID(), Token: res.plexToken, TokenError: res.plexTokenError, Enabled: g.Enabled}
	}
	if l := p.Spec.Lineup; l != nil {
		c.Trim = slices.Clone(l.Trim)
	}
	if gs := p.Spec.GuideSources; gs != nil && gs.Plex != nil {
		c.GuideSources = &tunerconfig.GuideSourcesConfig{
			Lineups: slices.Clone(gs.Plex.Lineups), Token: res.guideToken, TokenError: res.guideTokenError,
			Refresh: gs.Plex.RefreshOrDefault(), Rate: int(gs.Plex.RateOrDefault()),
		}
	}
	// Under an enabled lineup a channel shows the planner's trimmed name and
	// is classed by its category unless a person set its own; a dry run is
	// shown in the channels' status alone, never in what Plex shows.
	applied := lineupEnabled(p)
	c.Filters = index.FilterRules(p)
	for i := range channels {
		ch := &channels[i]
		cc := tunerconfig.ChannelConfig{
			Object: ch.Name, Key: ch.Spec.Key, Number: ch.Spec.Number, Name: ch.Spec.Name,
			Group: ch.Spec.Group, Logo: ch.Spec.Logo, Active: ch.Spec.Active, TimeshiftMinutes: int(ch.Spec.TimeshiftMinutes),
			Language: ch.Spec.Language,
		}
		if e := ch.Spec.EPG; e != nil {
			if e.Dummy {
				cc.DummyMinutes = int(e.DummyMinutesOrDefault())
			} else if e.ChannelID != "" {
				cc.Map = &xmltv.Mapping{Guide: livetvstore.GuideName, ChannelID: e.ChannelID}
			}
			if e.Plex != nil {
				cc.PlexStation, cc.PlexOff = e.Plex.Station, e.Plex.Off
			}
		}
		cc.PlexPrev = plexPrev(ch.Status.Plex)
		if lu := ch.Status.Lineup; applied && lu != nil {
			cc.Category = lu.Category
			if cc.Name == "" {
				cc.Name = lu.Name
			}
			if cc.Group == "" {
				cc.Group = lu.Category
			}
		}
		c.Channels = append(c.Channels, cc)
	}
	return c
}

// plexPrev is the pairing a channel's status records, for the next pairing
// to keep: only a pairing on Plex is one (a Taken channel's station is
// another channel's).
func plexPrev(st *clustarrv1.ChannelPlexStatus) plexguide.Prev {
	if st == nil {
		return plexguide.Prev{}
	}
	m := plexguide.Match(st.Match)
	if !m.OnPlex() || st.Station == "" {
		return plexguide.Prev{}
	}
	prev := plexguide.Prev{Match: m, Lineup: st.Lineup, Station: plexguide.Station{
		ID: st.ID, GridKey: st.Station, CallSign: st.CallSign, Title: st.Title, VCN: st.VCN,
	}}
	if st.MissingSince != nil {
		prev.MissingSince = st.MissingSince.UTC()
	}
	return prev
}

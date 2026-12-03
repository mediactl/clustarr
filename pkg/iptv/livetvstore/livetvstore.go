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

// Package livetvstore is the clustarr-livetv object store's names and JSON
// shapes: the tuner writes every object, and the ui reads them (the
// direct-tuners and ui design 2026-10-27 §5.1). Each JSON object is gzip;
// a logo is a PNG.
package livetvstore

import (
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"time"

	"k8s.io/apimachinery/pkg/types"

	"github.com/mediactl/clustarr/pkg/iptv/lineup"
)

// GuideName is the name of a provider's one guide: its spec.guideURL's, or
// its panel's xmltv.php.
const GuideName = "xmltv"

// PlaylistObject is the object caching a provider's playlist: every live
// entry, its stream URL with the account's username and password replaced
// by placeholders, so no credential is stored.
func PlaylistObject(key types.NamespacedName) string {
	return PlaylistObjectOf(key.Namespace, key.Name)
}

// PlaylistObjectOf is [PlaylistObject] of a provider named by its namespace and
// name.
func PlaylistObjectOf(namespace, name string) string {
	return "playlist/" + namespace + "/" + name
}

// GuideCacheObject is the object caching a provider's parsed guide: every
// channel, and programmes for the channels the lineup maps.
func GuideCacheObject(key types.NamespacedName) string {
	return "guide-cache/" + key.Namespace + "/" + key.Name
}

// GuideChannelsObject is the object listing the guide's channels, for the
// ui's mapping picker.
func GuideChannelsObject(key types.NamespacedName) string {
	return GuideChannelsObjectOf(key.Namespace, key.Name)
}

// GuideChannelsObjectOf is [GuideChannelsObject] of a provider named by its namespace and
// name.
func GuideChannelsObjectOf(namespace, name string) string {
	return "guide-channels/" + namespace + "/" + name + "/" + GuideName
}

// GuideObject is the object holding a provider's whole rendered XEPG guide,
// for the UI and curl.
func GuideObject(key types.NamespacedName) string {
	return "guide/" + key.Namespace + "/" + key.Name
}

// GuideBlockObject is the object holding one block's rendered XEPG guide,
// which its device serves (a block holding the whole lineup serves
// GuideObject instead). The tuner keeps no rendered guide in memory
// (2026-11-03: the whole-provider guide was 32 MB of the manager's heap).
func GuideBlockObject(key types.NamespacedName, deviceID string) string {
	return "guide-block/" + key.Namespace + "/" + key.Name + "/" + deviceID
}

// GuideIndexObject is the object holding a provider's guide index, the
// compact form of its XEPG guide the ui's TV Guide reads.
func GuideIndexObject(key types.NamespacedName) string {
	return GuideIndexObjectOf(key.Namespace, key.Name)
}

// GuideIndexObjectOf is [GuideIndexObject] of a provider named by its namespace and
// name.
func GuideIndexObjectOf(namespace, name string) string {
	return "guide-index/" + namespace + "/" + name
}

// GridObject is the object holding one Plex lineup grid, a lineup's
// stations' airings for one gridKey, as the tuner's fetch loop stores it.
func GridObject(key types.NamespacedName, gridKey string) string {
	return "grid/" + key.Namespace + "/" + key.Name + "/" + gridKey
}

// LineupPlanObject is the object holding a provider's last lineup plan, which
// the provider controller reads to apply the lineup's channels.
func LineupPlanObject(key types.NamespacedName) string {
	return LineupPlanObjectOf(key.Namespace, key.Name)
}

// LineupPlanObjectOf is [LineupPlanObject] of a provider named by its namespace and
// name.
func LineupPlanObjectOf(namespace, name string) string {
	return "lineup-plan/" + namespace + "/" + name
}

// LineupPlan is the stored lineup plan: when it was made, whether it was a
// dry run, why planning failed or was refused (Error, the last good Plan
// kept), and the plan itself. CollapseAllowed records that the provider's
// lineup-allow-collapse annotation has let a plan through while it has been
// set, so it lets no second one through; it is false once the annotation
// is gone.
type LineupPlan struct {
	PlannedAt       time.Time
	DryRun          bool
	Error           string
	CollapseAllowed bool `json:",omitempty"`
	lineup.Plan
}

// PlexLineupObject is a provider's Plex lineup (plexguide.Lineup, JSON), so
// a restart pairs from the cache and fetches only a stale one.
func PlexLineupObject(key types.NamespacedName) string {
	return PlexLineupObjectOf(key.Namespace, key.Name)
}

// PlexLineupObjectOf is [PlexLineupObject] of a provider named by its namespace and
// name.
func PlexLineupObjectOf(namespace, name string) string {
	return "plex-lineup/" + namespace + "/" + name
}

// PlexLineupObjectFor is one of a provider's Plex lineups (plexguide.Lineup,
// JSON) by its id: every lineup its stations are paired over (the
// custom-guides design §5.3), the cloud lineup of PlexLineupObject among
// them.
func PlexLineupObjectFor(key types.NamespacedName, lineupID string) string {
	return PlexLineupObject(key) + "/" + lineupID
}

// LogoObject is the object caching one provider's processed logo, by its
// source URL.
func LogoObject(key types.NamespacedName, source string) string {
	return LogoObjectOf(key.Namespace, key.Name, source)
}

// LogoObjectOf is [LogoObject] of a provider named by its namespace and
// name.
func LogoObjectOf(namespace, name, source string) string {
	sum := sha256.Sum256([]byte(source))
	return "logo/" + namespace + "/" + name + "/" + hex.EncodeToString(sum[:])[:32]
}

// Playlist is the playlist object.
type Playlist struct {
	// Account fingerprints the server and username the playlist was fetched
	// with; a cache of another account is not served.
	Account   string          `json:"account"`
	Hash      string          `json:"hash"`
	FetchedAt time.Time       `json:"fetchedAt"`
	Entries   []PlaylistEntry `json:"entries"`
}

// PlaylistEntry is one live entry of the playlist object. URL is templated
// with {username} and {password}.
type PlaylistEntry struct {
	Key       string `json:"key"`
	Name      string `json:"name"`
	Group     string `json:"group,omitempty"`
	TvgID     string `json:"tvgID,omitempty"`
	GuideID   string `json:"guideID,omitempty"`
	TvgName   string `json:"tvgName,omitempty"`
	Logo      string `json:"logo,omitempty"`
	URL       string `json:"url"`
	UserAgent string `json:"userAgent,omitempty"`
}

// GuideChannel is one channel of the guide-channels object.
type GuideChannel struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName,omitempty"`
	Icon        string `json:"icon,omitempty"`
}

// MaxObjectBytes caps an object read back, compressed and decompressed: the
// playlist object of a 53,000-entry m3u_plus is about 16 MB of JSON.
const MaxObjectBytes = 256 << 20

// ErrTooLarge is an object over MaxObjectBytes.
var ErrTooLarge = errors.New("livetvstore: object over its size cap")

// Encode writes v as gzip JSON.
func Encode(w io.Writer, v any) error {
	zw := gzip.NewWriter(w)
	if err := json.NewEncoder(zw).Encode(v); err != nil {
		_ = zw.Close()
		return err
	}
	return zw.Close()
}

// Decode reads the gzip JSON object r into v, at most MaxObjectBytes on
// either side.
func Decode(r io.Reader, v any) error { return decodeLimit(r, v, MaxObjectBytes) }

func decodeLimit(r io.Reader, v any, max int64) error {
	zr, err := gzip.NewReader(&capped{r: r, left: max})
	if err != nil {
		return err
	}
	return json.NewDecoder(&capped{r: zr, left: max}).Decode(v)
}

// capped reads r and fails with ErrTooLarge past left bytes.
type capped struct {
	r    io.Reader
	left int64
}

func (c *capped) Read(p []byte) (int, error) {
	if c.left <= 0 {
		return 0, ErrTooLarge
	}
	if int64(len(p)) > c.left {
		p = p[:c.left]
	}
	n, err := c.r.Read(p)
	c.left -= int64(n)
	return n, err
}

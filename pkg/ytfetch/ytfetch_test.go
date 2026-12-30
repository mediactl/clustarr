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

package ytfetch

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	youtube "github.com/kkdai/youtube/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recordedPlayer is the visionOS app's answer for a real trailer,
// recorded from the site on 2026-12-02 and trimmed to the formats pick
// weighs; each signed address is replaced by a fixture one that names the
// format's itag, length and drc tag, and nothing else.
func recordedPlayer(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "test", "data", "ytfetch", "player-visionos.json"))
	require.NoError(t, err)
	return b
}

// recordedFormats are the recorded answer's formats, decoded as
// kkdai/youtube decodes them.
func recordedFormats(t *testing.T) []youtube.Format {
	t.Helper()
	var answer struct {
		StreamingData struct {
			AdaptiveFormats []youtube.Format `json:"adaptiveFormats"`
		} `json:"streamingData"`
	}
	require.NoError(t, json.Unmarshal(recordedPlayer(t), &answer))
	require.NotEmpty(t, answer.StreamingData.AdaptiveFormats)
	return answer.StreamingData.AdaptiveFormats
}

// site stands for YouTube in front of the real kkdai/youtube client: the
// pages the library reads around a player answer, cut to what it reads of
// them, the player answer itself, and every stream as deterministic bytes
// served in the ranges asked for.
type site struct {
	t *testing.T
	// player is the player answer; playerStatus, when set, is the status
	// it is answered with instead. streamStatus, when set, is every
	// stream's answer.
	player       []byte
	playerStatus int
	streamStatus int

	mu       sync.Mutex
	clients  []string // the app each player request asked as
	visitors []string // the visitor id each carried (the home page's)
	hits     map[string]int
}

func newSite(t *testing.T, player []byte) *site {
	return &site{t: t, player: player, hits: map[string]int{}}
}

// streamBytes is the stream of an itag, its drc twin's distinct from it.
func streamBytes(itag int, drc bool, from, to int64) []byte {
	seed := int64(itag)
	if drc {
		seed += 101
	}
	b := make([]byte, to-from+1)
	for i := range b {
		b[i] = byte(((from+int64(i))*7 + seed) % 251)
	}
	return b
}

func (s *site) answer(req *http.Request, status int, body []byte, header http.Header) *http.Response {
	if header == nil {
		header = http.Header{}
	}
	return &http.Response{
		StatusCode: status, Status: http.StatusText(status), Header: header,
		Body: io.NopCloser(bytes.NewReader(body)), ContentLength: int64(len(body)), Request: req,
	}
}

func (s *site) RoundTrip(req *http.Request) (*http.Response, error) {
	s.mu.Lock()
	s.hits[req.URL.Host+req.URL.Path]++
	s.mu.Unlock()
	host, path := req.URL.Host, req.URL.Path
	switch {
	case host == "www.youtube.com" && (path == "" || path == "/"):
		return s.answer(req, http.StatusOK, []byte("<html><script>\nytcfg.set({\"INNERTUBE_CONTEXT\":{\"client\":{\"visitorData\":\"fixture-visitor\"}}});</script></html>"), nil), nil
	case host == "www.youtube.com" && path == "/youtubei/v1/player" && req.Method == http.MethodPost:
		var body struct {
			Context struct {
				Client struct{ ClientName string } `json:"client"`
			} `json:"context"`
		}
		b, _ := io.ReadAll(req.Body)
		_ = json.Unmarshal(b, &body)
		s.mu.Lock()
		s.clients = append(s.clients, body.Context.Client.ClientName)
		s.visitors = append(s.visitors, req.Header.Get("X-Goog-Visitor-Id"))
		s.mu.Unlock()
		if s.playerStatus != 0 {
			return s.answer(req, s.playerStatus, nil, nil), nil
		}
		return s.answer(req, http.StatusOK, s.player, nil), nil
	case host == "www.youtube.com" && path == "/watch":
		var compact bytes.Buffer
		require.NoError(s.t, json.Compact(&compact, s.player))
		return s.answer(req, http.StatusOK, []byte("<script>var ytInitialPlayerResponse = "+compact.String()+";</script>"), nil), nil
	case host == "youtube.com" && strings.HasPrefix(path, "/embed/"):
		return s.answer(req, http.StatusOK, []byte(`<script src="/s/player/0123abcd/player_embed_es6.vflset/en_US/base.js"></script>`), nil), nil
	case host == "youtube.com" && strings.HasPrefix(path, "/s/player/"):
		return s.answer(req, http.StatusOK, []byte("var fixture = 1;"), nil), nil
	case strings.HasSuffix(host, ".googlevideo.com") && path == "/videoplayback":
		if s.streamStatus != 0 {
			return s.answer(req, s.streamStatus, nil, nil), nil
		}
		q := req.URL.Query()
		itag, _ := strconv.Atoi(q.Get("itag"))
		clen, _ := strconv.ParseInt(q.Get("clen"), 10, 64)
		drc := q.Get("xtags") == "drc=1"
		from, to := int64(0), clen-1
		if r := req.Header.Get("Range"); r != "" {
			_, err := fmt.Sscanf(r, "bytes=%d-%d", &from, &to)
			require.NoError(s.t, err)
			to = min(to, clen-1)
			h := http.Header{"Content-Range": {fmt.Sprintf("bytes %d-%d/%d", from, to, clen)}}
			return s.answer(req, http.StatusPartialContent, streamBytes(itag, drc, from, to), h), nil
		}
		return s.answer(req, http.StatusOK, streamBytes(itag, drc, from, to), nil), nil
	}
	s.t.Errorf("the fetch asked the site for %s %s, which it never asks", req.Method, req.URL)
	return s.answer(req, http.StatusNotFound, nil, nil), nil
}

// sum is the SHA-256 of a file, or of the bytes the site serves for a
// stream.
func sum(t *testing.T, path string) [32]byte {
	t.Helper()
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	return sha256.Sum256(b)
}

const page = "https://www.youtube.com/watch?v=YoHD9XEInc0"

// A fetch over the recorded answer asks as the visionOS app with the
// site's visitor data, and leaves the sharpest H.264 picture and the
// full-range AAC sound -- not its drc twin of the same itag -- whole in
// its directory. A second fetch reads the home page and the player script
// again from the Fetcher's one client, not from the site.
func TestAFetchTakesTheSharpestH264AndTheFullRangeAAC(t *testing.T) {
	s := newSite(t, recordedPlayer(t))
	f := &Fetcher{HTTP: &http.Client{Transport: s}}

	for i := range 2 {
		dir := t.TempDir()
		got, err := f.Fetch(context.Background(), page, dir)
		require.NoError(t, err, "fetch %d", i+1)
		assert.Equal(t, filepath.Join(dir, "136.mp4"), got.Video)
		assert.Equal(t, filepath.Join(dir, "140.m4a"), got.Audio)
		assert.Equal(t, sha256.Sum256(streamBytes(136, false, 0, 7489790-1)), sum(t, got.Video))
		assert.Equal(t, sha256.Sum256(streamBytes(140, false, 0, 2322077-1)), sum(t, got.Audio))
	}
	assert.Equal(t, []string{"VISIONOS", "VISIONOS"}, s.clients)
	assert.Equal(t, []string{"fixture-visitor", "fixture-visitor"}, s.visitors)
	assert.Equal(t, 1, s.hits["www.youtube.com"], "the visitor id is read once")
	assert.Equal(t, 1, s.hits["youtube.com/s/player/0123abcd/player_embed_es6.vflset/en_US/base.js"], "the player script is read once")
}

// label names a picked format: its itag, "drc" for a compressed sound, and
// the language of a track that is not the video's own.
func label(f *youtube.Format) string {
	if f == nil {
		return ""
	}
	l := strconv.Itoa(f.ItagNo)
	if compressed(f) {
		l += " drc"
	}
	if f.AudioTrack != nil {
		l += " " + f.AudioTrack.ID
	}
	return l
}

// Of what the site offers, pick takes the sharpest H.264 picture up to
// 1080 lines and the best AAC sound alone -- the video's own track, the
// full range -- passes over an address that must be deciphered, and falls
// back to an MP4 that holds both; with no H.264 at all the video is
// unavailable. Every case is an edit of the recorded answer.
func TestPickTakesWhatAnMP4HoldsWithoutAReencode(t *testing.T) {
	without := func(fs []youtube.Format, drop func(*youtube.Format) bool) []youtube.Format {
		var out []youtube.Format
		for i := range fs {
			if !drop(&fs[i]) {
				out = append(out, fs[i])
			}
		}
		return out
	}
	picture := func(itag, height, bitrate int) youtube.Format {
		return youtube.Format{
			ItagNo: itag, MimeType: `video/mp4; codecs="avc1.640028"`, Height: height, Bitrate: bitrate,
			URL: fmt.Sprintf("https://rr1---sn-fixture.googlevideo.com/videoplayback?itag=%d", itag),
		}
	}
	track := func(f youtube.Format, id string, isDefault bool) youtube.Format {
		f.AudioTrack = &struct {
			DisplayName    string `json:"displayName"`
			ID             string `json:"id"`
			AudioIsDefault bool   `json:"audioIsDefault"`
		}{DisplayName: id, ID: id, AudioIsDefault: isDefault}
		return f
	}
	for _, tc := range []struct {
		name         string
		edit         func([]youtube.Format) []youtube.Format
		video, audio string
		unavailable  bool
	}{
		{name: "the recorded answer", video: "136", audio: "140"},
		{
			name: "a picture over 1080 lines is passed over",
			edit: func(fs []youtube.Format) []youtube.Format {
				return append(fs, picture(264, 1440, 9_000_000), picture(137, 1080, 4_000_000))
			},
			video: "137", audio: "140",
		},
		{
			name:  "at the same lines the higher rate",
			edit:  func(fs []youtube.Format) []youtube.Format { return append(fs, picture(698, 720, 2_000_000)) },
			video: "698", audio: "140",
		},
		{
			name: "the full range before a compressed twin at a higher rate",
			edit: func(fs []youtube.Format) []youtube.Format {
				for i := range fs {
					if compressed(&fs[i]) {
						fs[i].Bitrate *= 2
					}
				}
				return fs
			},
			video: "136", audio: "140",
		},
		{
			name: "only compressed sounds",
			edit: func(fs []youtube.Format) []youtube.Format {
				return without(fs, func(f *youtube.Format) bool { return f.Height == 0 && !compressed(f) })
			},
			video: "136", audio: "140 drc",
		},
		{
			name: "the video's own track before a dub at a higher rate",
			edit: func(fs []youtube.Format) []youtube.Format {
				var out []youtube.Format
				for _, f := range fs {
					if f.ItagNo == 140 && !compressed(&f) {
						dub := track(f, "de.3", false)
						dub.Bitrate *= 2
						out = append(out, dub, track(f, "en.4", true))
						continue
					}
					out = append(out, f)
				}
				return out
			},
			video: "136", audio: "140 en.4",
		},
		{
			name: "an address to decipher is passed over",
			edit: func(fs []youtube.Format) []youtube.Format {
				for i := range fs {
					if fs[i].ItagNo == 136 {
						fs[i].Cipher, fs[i].URL = "s=abc&sp=sig&url="+fs[i].URL, ""
					}
				}
				return fs
			},
			video: "135", audio: "140",
		},
		{
			name: "no picture alone: the MP4 that holds both",
			edit: func(fs []youtube.Format) []youtube.Format {
				fs = without(fs, func(f *youtube.Format) bool { return strings.Contains(f.MimeType, "avc1") })
				both := picture(18, 360, 300_000)
				both.MimeType, both.AudioChannels = `video/mp4; codecs="avc1.42001E, mp4a.40.2"`, 2
				return append(fs, both)
			},
			video: "18",
		},
		{
			name: "no H.264 at all",
			edit: func(fs []youtube.Format) []youtube.Format {
				return without(fs, func(f *youtube.Format) bool { return strings.Contains(f.MimeType, "avc1") })
			},
			unavailable: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fs := recordedFormats(t)
			if tc.edit != nil {
				fs = tc.edit(fs)
			}
			video, audio, err := pick(fs)
			if tc.unavailable {
				require.ErrorIs(t, err, ErrUnavailable)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.video, label(video))
			assert.Equal(t, tc.audio, label(audio))
		})
	}
}

// A fetch says why it failed in the two words the sweeper acts on: the
// site refusing this client (a check for a person, a rate limit, a stream
// refused) is ErrThrottled, a video it will not serve ErrUnavailable; an
// address that is not a YouTube video page is refused before any request.
func TestAFetchSaysWhyItFailed(t *testing.T) {
	status := func(status, reason string) []byte {
		b, err := json.Marshal(map[string]any{"playabilityStatus": map[string]any{"status": status, "reason": reason}})
		require.NoError(t, err)
		return b
	}
	for _, tc := range []struct {
		name         string
		page         string
		player       []byte
		playerStatus int
		streamStatus int
		want         error
	}{
		{name: "a check for a person", player: status("LOGIN_REQUIRED", "Sign in to confirm you’re not a bot"), want: ErrThrottled},
		{name: "a rate limit", playerStatus: http.StatusTooManyRequests, want: ErrThrottled},
		{name: "a stream refused", streamStatus: http.StatusForbidden, want: ErrThrottled},
		{name: "a private video", player: status("LOGIN_REQUIRED", "This video is private"), want: ErrUnavailable},
		{name: "a video held for an age", player: status("LOGIN_REQUIRED", "Sign in to confirm your age"), want: ErrUnavailable},
		{name: "a removed video", player: status("ERROR", "Video unavailable"), want: ErrUnavailable},
		{name: "a page elsewhere", page: "https://vimeo.com/123456789"},
		{name: "a page with no id", page: "https://www.youtube.com/watch?v=-rf"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			player := tc.player
			if player == nil {
				player = recordedPlayer(t)
			}
			s := newSite(t, player)
			s.playerStatus, s.streamStatus = tc.playerStatus, tc.streamStatus
			p := tc.page
			if p == "" {
				p = page
			}
			_, err := (&Fetcher{HTTP: &http.Client{Transport: s}}).Fetch(context.Background(), p, t.TempDir())
			require.Error(t, err)
			if tc.want == nil {
				assert.NotErrorIs(t, err, ErrThrottled)
				assert.NotErrorIs(t, err, ErrUnavailable)
				assert.Empty(t, s.hits, "nothing is asked of the site for a page that is not a YouTube video's")
				return
			}
			assert.ErrorIs(t, err, tc.want)
			other := ErrUnavailable
			if tc.want == ErrUnavailable {
				other = ErrThrottled
			}
			assert.NotErrorIs(t, err, other)
		})
	}
}

// The real site, when CLUSTARR_YTFETCH_LIVE=1: a trailer with a 1080p
// H.264 picture is fetched whole as a picture and a sound. It is how a
// change of the app asked as is proven before it is shipped.
func TestALiveFetch(t *testing.T) {
	if os.Getenv("CLUSTARR_YTFETCH_LIVE") != "1" {
		t.Skip("CLUSTARR_YTFETCH_LIVE=1 fetches a real trailer from YouTube")
	}
	dir := t.TempDir()
	got, err := (&Fetcher{}).Fetch(context.Background(), "https://www.youtube.com/watch?v=uYPbbksJxIg", dir)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "137.mp4"), got.Video, "the 1080p H.264 picture")
	assert.Equal(t, filepath.Join(dir, "140.m4a"), got.Audio)
	for _, p := range []string{got.Video, got.Audio} {
		fi, err := os.Stat(p)
		require.NoError(t, err)
		assert.Greater(t, fi.Size(), int64(1<<20), p)
	}
}

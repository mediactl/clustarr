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

// Package ytfetch fetches a video from its YouTube page in process: a
// trailer's picture and sound, as the files the site serves them in. It
// replaced the yt-dlp program (ADR-0026): github.com/kkdai/youtube asks
// the site for the video as one of the site's own apps, and each stream is
// read into the fetch's directory in the ranges the site serves.
//
// The app asked as is yt-dlp's "visionos" client, one of the two yt-dlp
// asks as by default (2026-12-02), and the one whose stream addresses come
// signed and carry no challenge: nothing of the site's JavaScript is run.
// The site changes what an app must send several times a year; when it
// stops answering this one, every fetch fails (ErrThrottled, or a plain
// error) until [visionOS] is moved to what yt-dlp's client table
// (yt_dlp/extractor/youtube/_base.py) holds then. An app whose addresses
// carry a challenge needs yt-dlp's solver (github.com/yt-dlp/ejs), which
// runs in goja but which kkdai/youtube has no hook for (ADR-0026).
//
// The site serves a picture over 360 lines apart from its sound; the
// caller joins the two (pkg/transcode/engine.MuxPair).
package ytfetch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	youtube "github.com/kkdai/youtube/v2"

	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
)

// ErrUnavailable: the page has no video to fetch -- removed, private, held
// for an age or a country, or with no H.264 picture and AAC sound.
// Fetching it again will not help.
var ErrUnavailable = errors.New("ytfetch: the video is unavailable")

// ErrThrottled: the site refused this client for now -- a rate limit, a
// check for a person, or a stream refused outright. Every fetch will fail
// until it relents.
var ErrThrottled = errors.New("ytfetch: the site is refusing requests")

// DefaultTimeout bounds one fetch: a trailer is minutes long and tens of
// megabytes.
const DefaultTimeout = 10 * time.Minute

// maxFileSize stops a page that is not a trailer at all from filling the
// scratch directory; maxHeight is the sharpest picture fetched.
const (
	maxFileSize = 1 << 30
	maxHeight   = 1080
)

// visionOS is the app the site is asked as: yt-dlp's "visionos" client
// (yt_dlp/extractor/youtube/_base.py, 2026-12-02), less deviceMake, osName
// and osVersion, which kkdai/youtube does not send and the site did not
// ask for when this was tested (2026-12-02: 1080p H.264 and AAC, every
// range answered).
var visionOS = youtube.ClientInfo{
	Name:        "VISIONOS",
	Version:     "1.02",
	DeviceModel: "RealityDevice17,1",
	UserAgent:   "Mozilla/5.0 (Macintosh; Intel Mac OS X 15_7_3) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.0 Safari/605.1.15",
}

// configure points kkdai/youtube's two package globals at this package's
// choices, once, before its first client is made: the app it asks as (a
// client takes &DefaultClient at its first call; there is no other way to
// name one) and its logger, a text log on stderr that would bypass the
// agent's own, which becomes the discard logger a context with none
// carries (pkg/obs/logging.FromContext). Only this package links
// kkdai/youtube (test/guards.TestOnlyTheFetcherLinksTheYouTubeClient), so
// nothing else sees either change.
var configure = sync.OnceFunc(func() {
	youtube.DefaultClient = visionOS
	youtube.Logger = logging.FromContext(context.Background())
})

// Fetcher fetches videos one at a time; its zero value is ready. It keeps
// one kkdai/youtube client, so the site's visitor id and the player script
// are read once, not once per fetch.
type Fetcher struct {
	// HTTP is the client every request goes through; one of the
	// Fetcher's own when nil.
	HTTP *http.Client
	// Timeout bounds one fetch; DefaultTimeout when zero.
	Timeout time.Duration

	mu sync.Mutex
	yt *youtube.Client
}

// Fetched is what one fetch left in its directory.
type Fetched struct {
	// Video holds the picture. Audio holds the sound when the site served
	// it apart, "" when Video holds both.
	Video, Audio string
}

// pagePattern is a video page as pkg/trailers.Video.URL builds one.
var pagePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{4,64}$`)

// Fetch fetches the video at page into dir, which the caller made and
// removes. page is a YouTube video page built from an id
// ([trailers.Video.URL]), never text from outside.
func (f *Fetcher) Fetch(ctx context.Context, page, dir string) (_ Fetched, err error) {
	ctx, span := tracing.Start(ctx, "ytfetch.fetch")
	defer func() {
		tracing.RecordError(span, err)
		span.End()
	}()
	id, err := videoID(page)
	if err != nil {
		return Fetched{}, err
	}
	timeout := f.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	f.mu.Lock()
	defer f.mu.Unlock()
	yt := f.client()
	v, err := yt.GetVideoContext(ctx, id)
	if err != nil {
		return Fetched{}, classify(err)
	}
	video, audio, err := pick(v.Formats)
	if err != nil {
		return Fetched{}, err
	}
	var out Fetched
	if out.Video, err = save(ctx, yt, v, video, dir); err != nil {
		return Fetched{}, err
	}
	if audio != nil {
		if out.Audio, err = save(ctx, yt, v, audio, dir); err != nil {
			return Fetched{}, err
		}
	}
	return out, nil
}

// client is the Fetcher's kkdai/youtube client, made at the first fetch.
// f.mu is held.
func (f *Fetcher) client() *youtube.Client {
	configure()
	if f.yt == nil {
		hc := f.HTTP
		if hc == nil {
			t := http.DefaultTransport.(*http.Transport).Clone()
			t.ResponseHeaderTimeout = 30 * time.Second
			hc = &http.Client{Transport: t}
		}
		f.yt = &youtube.Client{HTTPClient: hc}
	}
	return f.yt
}

// videoID is the id of a YouTube video page; any other address is refused
// before a request is made.
func videoID(page string) (string, error) {
	u, err := url.Parse(page)
	if err != nil || u.Scheme != "https" || u.Host != "www.youtube.com" || u.Path != "/watch" {
		return "", fmt.Errorf("ytfetch: %q is not a YouTube video page", page)
	}
	id := u.Query().Get("v")
	if !pagePattern.MatchString(id) || strings.HasPrefix(id, "-") {
		return "", fmt.Errorf("ytfetch: %q names no video id", page)
	}
	return id, nil
}

// pick chooses what to fetch: the sharpest H.264 picture up to 1080 lines
// and the best AAC sound, each alone, which an MP4 holds without a
// re-encode; where the site has no such pair, its sharpest MP4 holding
// both. A format whose address must first be deciphered is passed over:
// the app asked as serves signed ones, and kkdai/youtube cannot read
// today's player script.
func pick(formats []youtube.Format) (video, audio *youtube.Format, err error) {
	var both *youtube.Format
	for i := range formats {
		f := &formats[i]
		if f.URL == "" || f.ContentLength > maxFileSize {
			continue
		}
		h264 := strings.HasPrefix(f.MimeType, "video/mp4") && strings.Contains(f.MimeType, "avc1")
		aac := strings.Contains(f.MimeType, "mp4a")
		switch {
		case h264 && !aac && f.AudioChannels == 0 && f.Height > 0 && f.Height <= maxHeight:
			if video == nil || sharper(f, video) {
				video = f
			}
		case strings.HasPrefix(f.MimeType, "audio/mp4") && aac:
			if audio == nil || betterSound(f, audio) {
				audio = f
			}
		case h264 && aac && f.Height <= maxHeight:
			if both == nil || sharper(f, both) {
				both = f
			}
		}
	}
	switch {
	case video != nil && audio != nil:
		return video, audio, nil
	case both != nil:
		return both, nil, nil
	}
	return nil, nil, fmt.Errorf("%w: no H.264 picture and AAC sound to fetch", ErrUnavailable)
}

// sharper is whether a is a sharper picture than b: more lines, then more
// bits.
func sharper(a, b *youtube.Format) bool {
	if a.Height != b.Height {
		return a.Height > b.Height
	}
	return a.Bitrate > b.Bitrate
}

// betterSound is whether a is a better sound than b: the video's own
// track before a dubbed one, the full range before one the site
// compressed (drc), then more bits.
func betterSound(a, b *youtube.Format) bool {
	if ad, bd := defaultTrack(a), defaultTrack(b); ad != bd {
		return ad
	}
	if ac, bc := compressed(a), compressed(b); ac != bc {
		return !ac
	}
	return a.Bitrate > b.Bitrate
}

// defaultTrack is whether f is the video's own sound: the one track there
// is, or the one the site marks default among several languages.
func defaultTrack(f *youtube.Format) bool {
	return f.AudioTrack == nil || f.AudioTrack.AudioIsDefault
}

// compressed is whether the site compressed f's dynamic range: its address
// carries xtags drc=1 (kkdai/youtube does not read the answer's isDrc).
func compressed(f *youtube.Format) bool {
	u, err := url.Parse(f.URL)
	return err == nil && strings.Contains(u.Query().Get("xtags"), "drc=1")
}

// save reads format's stream into dir -- <itag>.mp4 for a picture,
// <itag>.m4a for a sound alone -- and returns its path. The scratch
// directory is not the media volume, so a plain copy is right here; the
// caller places the finished file with pkg/fsops.
func save(ctx context.Context, yt *youtube.Client, v *youtube.Video, f *youtube.Format, dir string) (string, error) {
	ext := ".mp4"
	if f.Height == 0 {
		ext = ".m4a"
	}
	path := filepath.Join(dir, strconv.Itoa(f.ItagNo)+ext)
	rc, size, err := yt.GetStreamContext(ctx, v, f)
	if err != nil {
		return "", classify(err)
	}
	defer func() { _ = rc.Close() }()
	out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return "", fmt.Errorf("ytfetch: %w", err)
	}
	n, err := io.Copy(out, io.LimitReader(rc, maxFileSize+1))
	if cerr := out.Close(); err == nil && cerr != nil {
		return "", fmt.Errorf("ytfetch: %w", cerr)
	}
	switch {
	case err != nil:
		return "", classify(err)
	case n > maxFileSize:
		return "", fmt.Errorf("ytfetch: itag %d is over %d bytes", f.ItagNo, maxFileSize)
	case size > 0 && n != size:
		return "", fmt.Errorf("ytfetch: itag %d ended at %d of %d bytes", f.ItagNo, n, size)
	}
	return path, nil
}

// classify names why a request failed: a refusal of this client is
// ErrThrottled, a video the site will not serve ErrUnavailable, and
// anything else -- a timeout, a page the library cannot read -- the plain
// error, retried later.
func classify(err error) error {
	var status *youtube.ErrPlayabiltyStatus
	var code youtube.ErrUnexpectedStatusCode
	switch {
	case errors.Is(err, youtube.ErrBotCheck), errors.Is(err, youtube.ErrRateLimited),
		errors.As(err, &code) && int(code) == http.StatusForbidden:
		return fmt.Errorf("%w: %w", ErrThrottled, err)
	case errors.Is(err, youtube.ErrVideoPrivate), errors.Is(err, youtube.ErrLoginRequired),
		errors.Is(err, youtube.ErrNotPlayableInEmbed), errors.As(err, &status):
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return fmt.Errorf("ytfetch: %w", err)
}

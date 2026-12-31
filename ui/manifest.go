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
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"sync"

	"github.com/mediactl/clustarr/ui/views"
)

// The web app manifest (owner, 2026-12-01: "make the UI a PWA so it can be
// installed on iOS and iPadOS"). Safari's Add to Home Screen reads it, with
// the Apple web-app tags ui/views/layout.templ puts in every page's head,
// and opens the installed app standalone: no browser chrome, the page
// drawn under the status bar (viewport-fit=cover), the shell's own back
// buttons and tab bar its navigation. It had no service worker until
// 2026-12-02 ("the ui is live data ... that a cache would only serve
// stale"); the one it has keeps to that (ui/sw.go): code and artwork from
// its cache, a page only when the ui cannot be reached, and marked so.
//
// Shortcuts are the pages an installed app's icon offers on a long press
// or a right click (Chromium, and Safari on macOS; iOS shows none), and
// launch_handler opens one in the window the app already has (Chromium).
type webManifest struct {
	ID              string             `json:"id"`
	Name            string             `json:"name"`
	ShortName       string             `json:"short_name"`
	Description     string             `json:"description"`
	StartURL        string             `json:"start_url"`
	Scope           string             `json:"scope"`
	Display         string             `json:"display"`
	BackgroundColor string             `json:"background_color"`
	ThemeColor      string             `json:"theme_color"`
	Icons           []manifestIcon     `json:"icons"`
	Shortcuts       []manifestShortcut `json:"shortcuts"`
	LaunchHandler   manifestLaunch     `json:"launch_handler"`
}

type manifestShortcut struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

type manifestLaunch struct {
	ClientMode []string `json:"client_mode"`
}

type manifestIcon struct {
	Src     string `json:"src"`
	Sizes   string `json:"sizes"`
	Type    string `json:"type"`
	Purpose string `json:"purpose"`
}

// appManifest is the manifest every install reads. Its colours are the
// launch screen's and the window's: the shell's canvas, so the app opens
// onto the colour it then draws.
var appManifest = webManifest{
	ID:              "/",
	Name:            "Clustarr",
	ShortName:       "Clustarr",
	Description:     "Your media library: movies, TV, music, books and Live TV.",
	StartURL:        "/",
	Scope:           "/",
	Display:         "standalone",
	BackgroundColor: canvasColor,
	ThemeColor:      canvasColor,
	Icons: []manifestIcon{
		{Src: "/static/images/icons/icon-192.png", Sizes: "192x192", Type: "image/png", Purpose: "any"},
		{Src: "/static/images/icons/icon-512.png", Sizes: "512x512", Type: "image/png", Purpose: "any"},
		{Src: "/static/images/icons/icon-maskable-512.png", Sizes: "512x512", Type: "image/png", Purpose: "maskable"},
	},
	Shortcuts: []manifestShortcut{
		{Name: "Movies", URL: "/library/movies"},
		{Name: "TV", URL: "/library/tv"},
		{Name: "Downloads", URL: "/activity/downloads"},
		{Name: "TV Guide", URL: "/livetv/guide"},
	},
	LaunchHandler: manifestLaunch{ClientMode: []string{"navigate-existing", "auto"}},
}

// canvasColor is the shell's canvas (layout.templ's theme-color).
const canvasColor = "#050507"

var manifestJSON = func() []byte {
	b, err := json.Marshal(appManifest)
	if err != nil {
		panic("ui: marshal the web app manifest: " + err.Error())
	}
	return b
}()

// handleManifest serves the manifest at the site's root, the scope it
// names, as application/manifest+json.
func handleManifest(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/manifest+json")
	w.Header().Set("Cache-Control", staticCacheControl)
	_, _ = w.Write(manifestJSON)
}

// launchImages caches each launch image's PNG by its pixel size: drawn once,
// on the first install that asks for it.
var launchImages sync.Map

// handleLaunchImage serves /launch/{w}x{h}.png -- an installed app's launch
// image (views.LaunchScreen) -- for exactly the sizes views.LaunchScreens
// lists, either orientation: the canvas, solid. Any other size is not found.
func handleLaunchImage(w http.ResponseWriter, r *http.Request) {
	var pw, ph int
	if n, err := fmt.Sscanf(r.PathValue("file"), "%dx%d.png", &pw, &ph); n != 2 || err != nil || !isLaunchSize(pw, ph) {
		http.NotFound(w, r)
		return
	}
	key := [2]int{pw, ph}
	b, ok := launchImages.Load(key)
	if !ok {
		var err error
		if b, err = solidPNG(pw, ph, canvasRGBA); err != nil {
			http.Error(w, "draw the launch image", http.StatusInternalServerError)
			return
		}
		launchImages.Store(key, b)
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", staticCacheControl)
	_, _ = w.Write(b.([]byte))
}

func isLaunchSize(w, h int) bool {
	for _, l := range views.LaunchScreens {
		for _, landscape := range []bool{false, true} {
			if lw, lh := l.Pixels(landscape); lw == w && lh == h {
				return true
			}
		}
	}
	return false
}

// canvasRGBA is canvasColor, the shell's canvas.
var canvasRGBA = color.RGBA{R: 0x05, G: 0x05, B: 0x07, A: 0xff}

// solidPNG draws a w by h image of one colour: a one-entry palette, so the
// image costs a byte a pixel while drawn and compresses to a few KB.
func solidPNG(w, h int, c color.Color) ([]byte, error) {
	img := image.NewPaletted(image.Rect(0, 0, w, h), color.Palette{c})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

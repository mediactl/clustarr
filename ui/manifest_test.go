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
	"encoding/json"
	"fmt"
	"image/png"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/ui"
	"github.com/mediactl/clustarr/ui/views"
)

// The ui installs as an app on iOS and iPadOS (owner, 2026-12-01: "make
// the UI a PWA"): the manifest is served at the root it scopes, as
// application/manifest+json, standalone, starting inside its scope; every
// icon it names is served and is the size it says, the maskable one among
// them; and every page's head links it with Safari's web-app tags and a
// touch icon, so Add to Home Screen opens it without browser chrome.
func TestTheUIInstallsAsAnApp(t *testing.T) {
	srv := ui.NewServer(t.Context(), ui.Options{})
	serve := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec
	}

	rec := serve("/manifest.webmanifest")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "application/manifest+json", rec.Header().Get("Content-Type"))
	var m struct {
		Name            string `json:"name"`
		ShortName       string `json:"short_name"`
		StartURL        string `json:"start_url"`
		Scope           string `json:"scope"`
		Display         string `json:"display"`
		BackgroundColor string `json:"background_color"`
		ThemeColor      string `json:"theme_color"`
		Icons           []struct {
			Src     string `json:"src"`
			Sizes   string `json:"sizes"`
			Purpose string `json:"purpose"`
		} `json:"icons"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &m), "the manifest is JSON")
	assert.Equal(t, "standalone", m.Display)
	assert.NotEmpty(t, m.Name)
	assert.NotEmpty(t, m.ShortName)
	assert.True(t, strings.HasPrefix(m.StartURL, m.Scope), "the app starts inside its scope")
	assert.Regexp(t, `^#[0-9a-f]{6}$`, m.BackgroundColor)
	assert.Regexp(t, `^#[0-9a-f]{6}$`, m.ThemeColor)

	purposes := map[string]bool{}
	for _, ic := range m.Icons {
		res := serve(ic.Src)
		require.Equal(t, http.StatusOK, res.Code, ic.Src)
		img, err := png.Decode(res.Body)
		require.NoError(t, err, ic.Src)
		assert.Equal(t, ic.Sizes, fmt.Sprintf("%dx%d", img.Bounds().Dx(), img.Bounds().Dy()), ic.Src)
		purposes[ic.Purpose] = true
	}
	assert.True(t, purposes["any"] && purposes["maskable"], "an icon for any use and a maskable one")

	touch := serve("/static/images/icons/apple-touch-icon.png")
	require.Equal(t, http.StatusOK, touch.Code)
	img, err := png.Decode(touch.Body)
	require.NoError(t, err)
	assert.Equal(t, 180, img.Bounds().Dx(), "the iOS home-screen icon")

	page := serve("/settings").Body.String()
	for _, tag := range []string{
		`<link rel="manifest" href="/manifest.webmanifest"`,
		`<meta name="apple-mobile-web-app-capable" content="yes"`,
		`<meta name="apple-mobile-web-app-title" content="Clustarr"`,
		// Transparent: the page draws under the status bar (the owner chose
		// it over the default status bar's opaque strip, 2026-12-13).
		`<meta name="apple-mobile-web-app-status-bar-style" content="black-translucent"`,
		`<link rel="apple-touch-icon" sizes="180x180" href="/static/images/icons/apple-touch-icon.png"`,
		`viewport-fit=cover`,
		`localStorage.getItem("clustarr:resume")`, // an installed app reopens where it was
	} {
		assert.Contains(t, page, tag)
	}

	// Under it, iOS 26.0 to 27.2 lays its own blur over the window's top,
	// past the status bar and above the page: in the installed iPhone app
	// the chrome stands below that band, and the status bar's tint stays its
	// own height. iOS 27.3 ends the blur at the status bar's foot, so the
	// clearance is for a system before it alone: corner-shape, new in Safari
	// 27.3, stands for the version an installed app cannot read.
	sheetURL := regexp.MustCompile(`<link rel="stylesheet" href="([^"]+)"`).FindStringSubmatch(page)
	require.Len(t, sheetURL, 2, "the page links its stylesheet")
	sheet := serve(sheetURL[1])
	require.Equal(t, http.StatusOK, sheet.Code)
	css := sheet.Body.String()
	assert.Contains(t, css, `@supports (-webkit-touch-callout:none) and (not (corner-shape:round)){@media (display-mode:standalone) and (not (min-width:48rem)){:root{--pocket-clear:40px;--sat:calc(env(safe-area-inset-top,0px) + var(--pocket-clear))}}}`,
		"the installed iPhone app's chrome clears iOS's top blur, before iOS 27.3 only")
	assert.Equal(t, 1, strings.Count(css, "--pocket-clear:40px"), "nothing else lowers the chrome")
	assert.Regexp(t, `body:before\{[^}]*height:var\(--sat-bar\)`, css, "the status bar's tint is the status bar's height, not the band's")

	// A launch image for every listed screen, both orientations, each the
	// size its link names and the canvas alone (the designer, 2026-12-01:
	// Safari ignores the manifest's background_color, so without them an
	// installed app flashes white); a size no screen has is not served.
	links := regexp.MustCompile(`<link rel="apple-touch-startup-image" media="([^"]+)" href="/launch/(\d+)x(\d+)\.png"`).FindAllStringSubmatch(page, -1)
	assert.Len(t, links, 2*len(views.LaunchScreens))
	for _, l := range links {
		res := serve(fmt.Sprintf("/launch/%sx%s.png", l[2], l[3]))
		require.Equal(t, http.StatusOK, res.Code, l[1])
		cfg, err := png.DecodeConfig(res.Body)
		require.NoError(t, err, l[1])
		assert.Equal(t, l[2]+"x"+l[3], fmt.Sprintf("%dx%d", cfg.Width, cfg.Height), l[1])
	}
	assert.Equal(t, http.StatusNotFound, serve("/launch/100x100.png").Code)
}

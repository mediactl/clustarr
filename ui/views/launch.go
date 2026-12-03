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

package views

import "fmt"

// LaunchScreen is an iPhone's or an iPad's screen, in points, portrait,
// and its scale: the installed app's launch image for it (the designer,
// 2026-12-01). Safari still ignores the manifest's background_color for the
// launch screen, so without one an installed app flashes white before the
// dark shell; with one it opens onto the canvas it then draws. The image is
// the canvas alone, no mark and no text (the HIG's launch-screen rule),
// served by ui/manifest.go for exactly these sizes.
type LaunchScreen struct{ W, H, Scale int }

// LaunchScreens are the screens an installed app opens on: the iPhones and
// iPads Safari's Add to Home Screen runs on (sizes that two models share
// are listed once).
var LaunchScreens = []LaunchScreen{
	{440, 956, 3},
	{420, 912, 3},
	{402, 874, 3},
	{430, 932, 3},
	{393, 852, 3},
	{428, 926, 3},
	{390, 844, 3},
	{375, 812, 3},
	{414, 896, 3},
	{414, 896, 2},
	{414, 736, 3},
	{375, 667, 2},
	{320, 568, 2},
	{1032, 1376, 2},
	{1024, 1366, 2},
	{834, 1210, 2},
	{834, 1194, 2},
	{820, 1180, 2},
	{834, 1112, 2},
	{810, 1080, 2},
	{744, 1133, 2},
	{768, 1024, 2},
}

// Pixels is the launch image's size in pixels, landscape swapping the sides.
func (l LaunchScreen) Pixels(landscape bool) (w, h int) {
	w, h = l.W*l.Scale, l.H*l.Scale
	if landscape {
		w, h = h, w
	}
	return w, h
}

// Href is the launch image's URL.
func (l LaunchScreen) Href(landscape bool) string {
	w, h := l.Pixels(landscape)
	return fmt.Sprintf("/launch/%dx%d.png", w, h)
}

// Media is the media query Safari matches the screen by.
func (l LaunchScreen) Media(landscape bool) string {
	o := "portrait"
	if landscape {
		o = "landscape"
	}
	return fmt.Sprintf("(device-width: %dpx) and (device-height: %dpx) and (-webkit-device-pixel-ratio: %d) and (orientation: %s)", l.W, l.H, l.Scale, o)
}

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

// The stylesheet and the script the Shell's head links, built and minified
// ahead of time and committed; `make assets` runs these. assets/css/input.css
// and assets/js/input.js are their sources, with every script input.js
// imports: build inputs, neither embedded nor served (static.go).
//
//go:generate go tool tailwindcss --input assets/css/input.css --output assets/css/app.css --minify
//go:generate go tool esbuild --minify --bundle --sourcemap assets/js/input.js --outfile=assets/js/app.js

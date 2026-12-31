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

// LibraryFirstCards is how many cards a library tab's page renders whole;
// every other card the view keeps is on the page as an empty root
// (libraryBlank), and ui/assets/js/library.js fills the ones near the screen
// from POST /library/{tab}/cards, emptying the far ones (owner,
// 2026-12-31: "Remove far cards and fill on approach"). Every card is still
// on the one page (owner, 2026-11-10: "We should probably not paginate the
// libraries so we can mass select and scroll more smoothly"). Rendered
// whole, Movies was 1,295 cards, 3.6 MB and 20,143 nodes (talos,
// 2026-12-02). Sixty cards are more than two screens of a desktop grid.
const LibraryFirstCards = 60

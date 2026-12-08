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

package naming

// issueFileTemplate includes the issue segment under the comic-series
// folder, matching the Kavita/Komga convention of one folder per series.
// A collected edition's label -- "{ Special Version}", Kapowarr's
// special_version -- follows the number and is dropped for a normal run
// (2026-11-10 design D7, D10). The number is padded to three digits, as
// Mylar's and Kapowarr's default names pad it, so a volume's files sort in
// reading order ("c001" ... "c010"; "c1", "c10", "c2" before).
const issueFileTemplate = "{Comic Series Title}/{Comic Series Title} c{issue:000}{ Special Version}"

// IssueFile renders the comic issue file path.
func (e Engine) IssueFile(c Context) (string, error) {
	return e.Render(e.overrideOr(TokenIssueFile, issueFileTemplate), c)
}

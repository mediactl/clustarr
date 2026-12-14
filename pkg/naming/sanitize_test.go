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

package naming_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/naming"
)

func TestSanitizePathReplacesIllegalCharacters(t *testing.T) {
	got := naming.SanitizePath(`Colon: Test / Slash \ Back <x> "quote" | pipe ? * end`, naming.SanitizeOptions{ReplaceIllegal: true, IsPath: false})
	require.Equal(t, "Colon- Test - Slash - Back x 'quote' - pipe   end", got)
}

func TestSanitizePathDeletesIllegalCharactersWhenNotReplacing(t *testing.T) {
	got := naming.SanitizePath(`A?B*C`, naming.SanitizeOptions{ReplaceIllegal: false, IsPath: false})
	require.Equal(t, "ABC", got)
}

func TestSanitizePathTrimsTrailingDotsAndSpaces(t *testing.T) {
	got := naming.SanitizePath("Se7en... ", naming.DefaultSanitizeOptions())
	require.Equal(t, "Se7en", got)
}

func TestSanitizePathPreservesUnicodeTitles(t *testing.T) {
	got := naming.SanitizePath("東京物語 (1953)", naming.DefaultSanitizeOptions())
	require.Equal(t, "東京物語 (1953)", got)
}

func TestSanitizePathKeepsSeparatorsWhenIsPath(t *testing.T) {
	got := naming.SanitizePath("movies/The Matrix (1999)/file.mkv", naming.SanitizeOptions{ReplaceIllegal: true, IsPath: true, MaxComponentBytes: 255, MaxTotalBytes: 4096})
	require.Equal(t, "movies/The Matrix (1999)/file.mkv", got)
}

func TestSanitizePathCapsComponentLength(t *testing.T) {
	long := strings.Repeat("A", 300)
	got := naming.SanitizePath(long, naming.SanitizeOptions{MaxComponentBytes: 255, MaxTotalBytes: 4096})
	require.Len(t, got, 255)
}

func TestSanitizePathCapsTotalLengthByShrinkingLastSegment(t *testing.T) {
	longLeaf := strings.Repeat("B", 4090)
	got := naming.SanitizePath("movies/"+longLeaf, naming.SanitizeOptions{IsPath: true, MaxComponentBytes: 4096, MaxTotalBytes: 4096})
	require.LessOrEqual(t, len(got), 4096)
	require.True(t, strings.HasPrefix(got, "movies/"))
}

// TestSanitizePathIsIdempotent: a sanitized path sanitizes to itself, cut
// on a space or a dot included (the component cap and the total cap both
// trim after they cut), since every path the catalogue renders -- a
// controller's status.path, the import's file path -- is sanitized once
// from the same title and the two must agree byte for byte (2026-11-10,
// catalogctx.ItemFolder; the F1 review's finding).
func TestSanitizePathIsIdempotent(t *testing.T) {
	opts := naming.DefaultSanitizeOptions()
	for name, s := range map[string]string{
		"a cut on a space":            strings.Repeat("Long ", 78),
		"a cut on a dot":              strings.Repeat("Long.", 78),
		"a path cut on a space":       "/data/movies/" + strings.Repeat("Long ", 78) + "/file.mkv",
		"a total cap cut on a dot":    "movies/" + strings.Repeat("B.", 2100),
		"illegal characters and dots": "/data/movies/What If...?/What If...?.mkv",
	} {
		once := naming.SanitizePath(s, opts)
		require.Equal(t, once, naming.SanitizePath(once, opts), name)
		require.Equal(t, strings.TrimRight(once, ". "), once, "%s: no trailing dot or space survives", name)
	}
	total := naming.SanitizeOptions{IsPath: true, MaxComponentBytes: 4096, MaxTotalBytes: 4096}
	s := "movies/" + strings.Repeat("B ", 2100)
	once := naming.SanitizePath(s, total)
	require.Equal(t, once, naming.SanitizePath(once, total), "the total cap's cut")
}

// TestSanitizePathKeepsTheExtensionThroughEveryCut: a file's name over a
// limit is shortened by its stem and keeps opts.Ext, under the component
// cap and under the total cap, and what comes out is the sanitizer's fixed
// point with Ext set and without it (a stored path is sanitized again by
// callers that know no extension). Until 2026-12-13 the name was cut as one
// string and the extension went first: the owner's first audiobook, named
// by its 15 narrators, was 255 bytes on disk with no ".m4b", and Plex's
// scanner, which takes audio by extension, never listed it.
func TestSanitizePathKeepsTheExtensionThroughEveryCut(t *testing.T) {
	file := naming.DefaultSanitizeOptions()
	file.Ext = ".m4b"
	plain := naming.DefaultSanitizeOptions()
	for name, stem := range map[string]string{
		"ascii":             strings.Repeat("A", 300),
		"a cut on a space":  strings.Repeat("Long ", 78),
		"a cut on a dot":    strings.Repeat("Long.", 78),
		"multi-byte runes":  strings.Repeat("語", 120),
		"illegal and long":  strings.Repeat(`What If...? `, 30),
		"one byte too long": strings.Repeat("A", 252),
	} {
		got := naming.SanitizePath("Author/Series/"+stem+".m4b", file)
		leaf := got[strings.LastIndexByte(got, '/')+1:]
		require.True(t, strings.HasSuffix(leaf, ".m4b"), "%s: %q", name, leaf)
		require.LessOrEqual(t, len(leaf), naming.DefaultMaxComponentBytes, name)
		require.Greater(t, len(leaf), naming.DefaultMaxComponentBytes-8, "%s: the stem keeps what fits", name)
		require.Equal(t, got, naming.SanitizePath(got, file), "%s: a fixed point with Ext", name)
		require.Equal(t, got, naming.SanitizePath(got, plain), "%s: a fixed point without Ext", name)
		require.False(t, strings.HasSuffix(strings.TrimSuffix(leaf, ".m4b"), " "), "%s: no space before the extension", name)
		require.False(t, strings.HasSuffix(strings.TrimSuffix(leaf, ".m4b"), "."), "%s: no dot before the extension", name)
	}

	// Only the final segment is a file: a folder that happens to end in
	// the extension is cut as a folder is.
	got := naming.SanitizePath(strings.Repeat("F", 300)+".m4b/track.m4b", file)
	require.Equal(t, strings.Repeat("F", 255)+"/track.m4b", got)

	// The total cap shrinks the leaf by its stem too.
	total := naming.SanitizeOptions{IsPath: true, MaxComponentBytes: 4096, MaxTotalBytes: 4096, Ext: ".mkv"}
	got = naming.SanitizePath("movies/"+strings.Repeat("B", 4090)+".mkv", total)
	require.Len(t, got, 4096)
	require.True(t, strings.HasPrefix(got, "movies/"))
	require.True(t, strings.HasSuffix(got, ".mkv"))
	require.Equal(t, got, naming.SanitizePath(got, total))

	// An extension the sanitizer rewrites is kept as rewritten.
	odd := naming.DefaultSanitizeOptions()
	odd.Ext = ".m4b?"
	require.True(t, strings.HasSuffix(naming.SanitizePath(strings.Repeat("A", 300)+".m4b?", odd), "A.m4b"))

	// What is no extension keeps nothing: the name is cut as one string.
	for _, ext := range []string{"m4b", ".", ". ", "", strings.Repeat(".x", 200)} {
		none := naming.DefaultSanitizeOptions()
		none.Ext = ext
		long := strings.Repeat("A", 300) + ext
		require.Equal(t, naming.SanitizePath(long, plain), naming.SanitizePath(long, none), "ext %q", ext)
	}
	// Nor does an extension the name does not end in.
	require.Equal(t, strings.Repeat("A", 255), naming.SanitizePath(strings.Repeat("A", 300)+".mp3", file))
}

// TestSanitizePathWithAnExtensionLeavesANameThatFitsAlone: naming the
// extension changes only a name that has to be cut. Every file in a
// library was placed by the rule before it, and a rule that renamed one
// that fits -- a title's own trailing dots before the extension, say --
// would have the rename loop move it.
func TestSanitizePathWithAnExtensionLeavesANameThatFitsAlone(t *testing.T) {
	plain := naming.DefaultSanitizeOptions()
	for _, s := range []string{
		"/data/media/series/What If...? (2010)/Season 01/What If...? - S01E01 - Wait for It....mkv",
		"/data/movies/A Movie (1997)/A Movie (1997) [Remux-2160p].mkv",
		"/data/movies/" + strings.Repeat("A", 251) + ".mkv",
		"/data/movies/Trailing space .mkv",
		"/data/movies/.mkv",
		`A:B\C/D>E<F?G*H|I"J.mkv`,
	} {
		file := plain
		file.Ext = ".mkv"
		require.Equal(t, naming.SanitizePath(s, plain), naming.SanitizePath(s, file), s)
	}
}

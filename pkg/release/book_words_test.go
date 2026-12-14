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

package release

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
)

func TestBookWords(t *testing.T) {
	render := func(title string) string {
		var out []string
		for _, w := range BookWords(title) {
			s := w.Text
			if w.Bracketed {
				s = "[" + s + "]"
			}
			if w.Tag {
				s += "#"
			}
			if w.Group {
				s += "@"
			}
			out = append(out, s)
		}
		return strings.Join(out, " ")
	}
	for _, tc := range []struct{ name, title, want string }{
		{
			name:  "dots, a hyphen and brackets all break words",
			title: "Book.4-Harry.Potter.and.the.Goblet.of.Fire.[Full-Cast.Edition].[2026]",
			want:  "Book 4 Harry Potter and the Goblet of Fire [Full] [Cast] [Edition] [2026]#",
		},
		{
			name:  "a scene name's group, its reposter left off",
			title: "J.K.Rowling.Harry.Potter.and.the.Prisoner.of.Azkaban.Full.Cast.Edition.2026.WEB.AAC.AUDiOBOOK-SOCiAL-AsRequested",
			want:  "J K Rowling Harry Potter and the Prisoner of Azkaban Full Cast Edition 2026# WEB# AAC# AUDiOBOOK# SOCiAL@",
		},
		{
			name:  "an apostrophe joins, an extension is a tag",
			title: "Harry.Potter.and.the.Philosopher's.Stone.(Full-Cast.Edition).m4b-WtF-xpost",
			want:  "Harry Potter and the Philosophers Stone [Full] [Cast] [Edition] m4b# WtF@",
		},
		{
			name:  "codec words, an ASIN and a disc count are tags after a title",
			title: "Title [B0F14RFHS6] [EC-3] EAC3-Atmos 6ch 17CD V0 Unabridged",
			want:  "Title [B0F14RFHS6]# [EC]# [3] EAC3# Atmos# 6ch# 17CD# V0# Unabridged#",
		},
		{
			name:  "a name with spaces has no group, and a bracket left open brackets the rest",
			title: "JK Rowling - Harry Potter, Bk 3 - The Prisoner of Azkaban (NMR-Group",
			want:  "JK Rowling Harry Potter Bk 3 The Prisoner of Azkaban [NMR] [Group]",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, render(tc.title))
		})
	}
}

// TestIsBookNameTagLeavesTitleWordsToParseBook: the words that are tags
// only after a known title are no tags to the shape parser, which would cut
// a title at them.
func TestIsBookNameTagLeavesTitleWordsToParseBook(t *testing.T) {
	require.True(t, IsBookNameTag("WEB"))
	require.False(t, isBookTag("Web"))
	p, err := Parse("E.B. White - Charlotte's Web", Options{Kind: commonv1.MediaKindAudiobook})
	require.NoError(t, err)
	require.Equal(t, "Charlotte's Web", p.Book.Title)
}

func TestNamedBook(t *testing.T) {
	p := NamedBook("Title.2026.Unabridged.m4b", commonv1.MediaKindAudiobook, "An Author", "Title", []string{"2026", "Unabridged", "m4b"})
	require.Equal(t, "Title", p.Title)
	require.Equal(t, []string{"Title"}, p.Titles)
	require.Equal(t, BookInfo{Author: "An Author", Title: "Title", Year: 2026, Format: "M4B", Unabridged: true}, *p.Book)
	require.Equal(t, "M4B", p.Quality.Name)
	require.True(t, p.LanguageUnknown)

	p = NamedBook("Title", commonv1.MediaKindAudiobook, "", "Title", nil)
	require.True(t, p.Book.NoAuthor)
	require.Equal(t, "Unknown Audio", p.Quality.Name)
	require.Equal(t, "Unknown Text", NamedBook("Title", commonv1.MediaKindBook, "", "Title", nil).Quality.Name)
}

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

package metadataset_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/metadataset"
	"github.com/mediactl/clustarr/pkg/k8s"
)

// fill sets every string reachable from v (fields, slice elements, map
// values and keys) to a value holding a C1 rune, and gives every slice and
// map one element so each is walked.
func fill(v reflect.Value, bad string, depth int) {
	if depth > 6 {
		return
	}
	switch v.Kind() {
	case reflect.String:
		v.SetString(bad)
	case reflect.Ptr:
		if v.IsNil() {
			v.Set(reflect.New(v.Type().Elem()))
		}
		fill(v.Elem(), bad, depth+1)
	case reflect.Struct:
		if v.Type().PkgPath() == "k8s.io/apimachinery/pkg/apis/meta/v1" {
			return
		}
		for i := 0; i < v.NumField(); i++ {
			if v.Type().Field(i).IsExported() {
				fill(v.Field(i), bad, depth+1)
			}
		}
	case reflect.Slice:
		s := reflect.MakeSlice(v.Type(), 1, 1)
		fill(s.Index(0), bad, depth+1)
		v.Set(s)
	case reflect.Map:
		m := reflect.MakeMap(v.Type())
		val := reflect.New(v.Type().Elem()).Elem()
		fill(val, bad, depth+1)
		m.SetMapIndex(reflect.ValueOf(bad).Convert(v.Type().Key()), val)
		v.Set(m)
	}
}

func hasUnapplyable(v any) bool {
	switch t := v.(type) {
	case string:
		return k8s.HasUnapplyable(t)
	case []any:
		for _, e := range t {
			if hasUnapplyable(e) {
				return true
			}
		}
	case map[string]any:
		for k, e := range t {
			if k8s.HasUnapplyable(k) || hasUnapplyable(e) {
				return true
			}
		}
	}
	return false
}

// TestScrubCoversEveryStringOfEveryKind fills every string of every kind's
// status.metadata through reflection, so a field added later is covered or
// this fails: the scrubbed document holds no rune an apply refuses, and
// every text field survives with U+FFFD where the rune was.
func TestScrubCoversEveryStringOfEveryKind(t *testing.T) {
	const bad = "a\u0086b"
	for _, md := range []any{
		&catalogv1alpha1.MovieMetadata{}, &catalogv1alpha1.SeriesMetadata{}, &catalogv1alpha1.ArtistMetadata{},
		&catalogv1alpha1.AlbumMetadata{}, &catalogv1alpha1.AuthorMetadata{}, &catalogv1alpha1.BookMetadata{},
		&catalogv1alpha1.AudiobookMetadata{}, &catalogv1alpha1.ComicMetadata{},
	} {
		t.Run(reflect.TypeOf(md).Elem().Name(), func(t *testing.T) {
			fill(reflect.ValueOf(md), bad, 0)
			raw, err := json.Marshal(md)
			require.NoError(t, err)
			require.Contains(t, string(raw), "\u0086", "the fixture is poisoned")

			out := metadataset.Scrub(raw)
			var doc any
			require.NoError(t, json.Unmarshal(out, &doc))
			assert.False(t, hasUnapplyable(doc), "a string field escaped the scrub: %s", out)
			assert.Contains(t, string(out), "a�b", "text is scrubbed, not dropped")
		})
	}
}

// Identifiers are dropped, never rewritten: an externalIDs entry goes alone,
// an Image whose url carries a bad rune goes whole, and the text beside them
// is scrubbed.
func TestScrubDropsIdentifiersInsteadOfRewritingThem(t *testing.T) {
	in := `{"title":"T\u0086","externalIDs":{"olWork":"OL1W","bad\u0086":"x","isbn":"9\u00860"},` +
		`"images":[{"type":"poster","url":"http://x/a\u0086.jpg"},{"type":"poster","url":"http://x/b.jpg"}],"year":1937}`
	out := metadataset.Scrub(json.RawMessage(in))
	var doc map[string]any
	require.NoError(t, json.Unmarshal(out, &doc))
	assert.Equal(t, "T�", doc["title"])
	assert.Equal(t, map[string]any{"olWork": "OL1W"}, doc["externalIDs"])
	assert.Equal(t, []any{map[string]any{"type": "poster", "url": "http://x/b.jpg"}}, doc["images"])
	assert.Equal(t, float64(1937), doc["year"])
}

// A clean document comes back byte for byte, and a non-JSON one untouched.
func TestScrubLeavesACleanDocumentAlone(t *testing.T) {
	clean := json.RawMessage(`{"title":"<Tolkien> & Co","year":1937,"big":12345678901234567890}`)
	assert.Equal(t, clean, metadataset.Scrub(clean))
	assert.Equal(t, json.RawMessage(nil), metadataset.Scrub(nil))
	junk := json.RawMessage(`not json` + strings.Repeat("x", 3))
	assert.Equal(t, junk, metadataset.Scrub(junk))
}

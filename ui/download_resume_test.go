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
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
)

// A paused download's one action is Resume (the designer's component
// round, 2026-11-28: only the action the row's state calls for), and it
// resumes whatever paused it: the person's pause is cleared, the other
// paused entries kept, and a health hold released (the one-shot resume
// naming the entry).
func TestResumeClearsThePauseAndReleasesAHold(t *testing.T) {
	srv, c := movieFixture(t, true)
	var m catalogv1.Movie
	key := types.NamespacedName{Namespace: "default", Name: "nerve"}
	require.NoError(t, c.Get(t.Context(), key, &m))
	if m.Annotations == nil {
		m.Annotations = map[string]string{}
	}
	m.Annotations[catalogv1.AnnotationDownloadPaused] = "e1,e2"
	require.NoError(t, c.Update(t.Context(), &m))

	rec := postTo(t, srv, "/downloads/default/movie/nerve/e1/resume", "action-status", url.Values{})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	require.NoError(t, c.Get(t.Context(), key, &m))
	assert.Equal(t, "e2", m.Annotations[catalogv1.AnnotationDownloadPaused], "e1's pause cleared, e2's kept")
	assert.True(t, strings.HasSuffix(m.Annotations[catalogv1.AnnotationDownloadResume], " e1"), "the hold released: %q", m.Annotations[catalogv1.AnnotationDownloadResume])
}

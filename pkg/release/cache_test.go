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
	"errors"
	"reflect"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// countReads swaps parseAttempt for one that counts its calls, around an
// empty cache.
func countReads(t *testing.T, answer func(title string, o Options) (*ParsedRelease, error)) *int {
	t.Helper()
	parseCache.Purge()
	saved := parseAttempt
	t.Cleanup(func() { parseAttempt = saved; parseCache.Purge() })
	n := 0
	parseAttempt = func(title string, o Options) (*ParsedRelease, error) {
		n++
		if answer != nil {
			return answer(title, o)
		}
		return saved(title, o)
	}
	return &n
}

// TestATitleIsReadOnceAndItsAnswerIsTheCallersOwn: a second Parse of a
// title with the same options reads nothing, and an answer a caller changes
// is not what the next caller gets. Falsify by caching the answer itself
// (no copy), or by not caching.
func TestATitleIsReadOnceAndItsAnswerIsTheCallersOwn(t *testing.T) {
	reads := countReads(t, nil)
	const title = "The.Expanse.S02E03.1080p.BluRay.x264-DEMAND"
	o := Options{Kind: commonv1.MediaKindEpisode}
	first, err := Parse(title, o)
	require.NoError(t, err)
	require.Equal(t, []int{2}, first.Seasons)
	first.Seasons[0] = 99
	first.Episodes = append(first.Episodes, 7)
	first.Hints.Codec = append(first.Hints.Codec, "mutated")
	if first.IDs == nil {
		first.IDs = map[string]string{}
	}
	first.IDs["mutated"] = "yes"

	second, err := Parse(title, o)
	require.NoError(t, err)
	assert.Equal(t, 1, *reads, "the title was read again")
	assert.Equal(t, []int{2}, second.Seasons, "a caller's change reached the next caller")
	assert.Equal(t, []int{3}, second.Episodes)
	assert.NotContains(t, second.Hints.Codec, "mutated")
	assert.NotContains(t, second.IDs, "mutated")

	// An answer from the cache is the caller's own too.
	second.Seasons[0] = 98
	third, err := Parse(title, o)
	require.NoError(t, err)
	assert.Equal(t, []int{2}, third.Seasons, "a change to a cached answer reached the next caller")

	_, err = Parse(title, Options{Kind: commonv1.MediaKindEpisode, SeriesType: "anime"})
	require.NoError(t, err)
	assert.Equal(t, 2, *reads, "other options are another read")
}

// TestATimeoutIsNotKept: a read that timed out says nothing of the title,
// so the next Parse reads it again. Falsify by caching every answer.
func TestATimeoutIsNotKept(t *testing.T) {
	timeout := errors.New("match timeout after 50ms on input `x`")
	require.True(t, IsTimeout(timeout))
	fail := true
	var saved func(string, Options) (*ParsedRelease, error)
	reads := countReads(t, func(title string, o Options) (*ParsedRelease, error) {
		if fail {
			return nil, timeout
		}
		return saved(title, o)
	})
	saved = parseOnce
	const title = "Heat.1995.1080p.BluRay.x264-AMIABLE"
	_, err := Parse(title, Options{Kind: commonv1.MediaKindMovie})
	require.Error(t, err)
	fail = false
	p, err := Parse(title, Options{Kind: commonv1.MediaKindMovie})
	require.NoError(t, err)
	assert.Equal(t, 1995, p.Year)
	assert.Equal(t, timeoutTries+1, *reads, "a timed-out title was not read again")
}

// TestCloneSharesNothing: every slice, map and pointer of a clone is its
// own, whatever fields ParsedRelease grows -- the test fills every field by
// reflection. Falsify by leaving one field shallow in clone.
func TestCloneSharesNothing(t *testing.T) {
	var p ParsedRelease
	fill(reflect.ValueOf(&p).Elem())
	c := p.clone()
	require.Equal(t, p, *c, "the clone is not equal to its source")
	shared(t, "ParsedRelease", reflect.ValueOf(p), reflect.ValueOf(*c))
}

// fill sets every field of v to a non-zero value, recursively.
func fill(v reflect.Value) {
	switch v.Kind() {
	case reflect.String:
		v.SetString("x")
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(1)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		v.SetUint(1)
	case reflect.Float32, reflect.Float64:
		v.SetFloat(1)
	case reflect.Struct:
		if v.Type() == reflect.TypeOf(time.Time{}) {
			v.Set(reflect.ValueOf(time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)))
			return
		}
		for i := range v.NumField() {
			if v.Type().Field(i).IsExported() {
				fill(v.Field(i))
			}
		}
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		fill(v.Elem())
	case reflect.Slice:
		s := reflect.MakeSlice(v.Type(), 1, 1)
		fill(s.Index(0))
		v.Set(s)
	case reflect.Map:
		m := reflect.MakeMap(v.Type())
		k, e := reflect.New(v.Type().Key()).Elem(), reflect.New(v.Type().Elem()).Elem()
		fill(k)
		fill(e)
		m.SetMapIndex(k, e)
		v.Set(m)
	}
}

// shared fails t for every slice, map or pointer a and b hold in common.
func shared(t *testing.T, path string, a, b reflect.Value) {
	t.Helper()
	switch a.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice:
		if !a.IsNil() && a.UnsafePointer() == b.UnsafePointer() {
			t.Errorf("%s is shared between a parse's answer and its clone", path)
		}
		if a.Kind() == reflect.Pointer && !a.IsNil() {
			shared(t, path, a.Elem(), b.Elem())
		}
	case reflect.Struct:
		for i := range a.NumField() {
			if a.Type().Field(i).IsExported() {
				shared(t, path+"."+a.Type().Field(i).Name, a.Field(i), b.Field(i))
			}
		}
	}
}

// TestEveryParseIsCountedByHowItWasAnswered (the architect, 2026-12-02:
// the cache's hit ratio and the timeouts at each start, under the
// manager's 500m limit): each Parse counts once, as cached, parsed,
// parsed after a timed-out read, or timeout. Falsify by not counting a
// cached answer, or counting a retried read as parsed.
func TestEveryParseIsCountedByHowItWasAnswered(t *testing.T) {
	timeouts := 0
	reads := countReads(t, func(title string, o Options) (*ParsedRelease, error) {
		if timeouts > 0 {
			timeouts--
			return nil, errors.New("match timeout after 50ms on input `x`")
		}
		return parseOnce(title, o)
	})
	count := func(result string) float64 {
		var m dto.Metric
		require.NoError(t, metrics.ReleaseParsesTotal.WithLabelValues(result).Write(&m))
		return m.GetCounter().GetValue()
	}
	before := map[string]float64{}
	for _, r := range []string{parseCached, parseParsed, parseRetried, parseTimeout} {
		before[r] = count(r)
	}
	o := Options{Kind: commonv1.MediaKindMovie}
	_, err := Parse("Heat.1995.1080p.BluRay.x264-AMIABLE", o)
	require.NoError(t, err)
	_, err = Parse("Heat.1995.1080p.BluRay.x264-AMIABLE", o)
	require.NoError(t, err)
	timeouts = 1
	_, err = Parse("Ronin.1998.1080p.BluRay.x264-AMIABLE", o)
	require.NoError(t, err)
	timeouts = timeoutTries
	_, err = Parse("Thief.1981.1080p.BluRay.x264-AMIABLE", o)
	require.Error(t, err)
	assert.Equal(t, 1+2+timeoutTries, *reads)
	for r, want := range map[string]float64{parseCached: 1, parseParsed: 1, parseRetried: 1, parseTimeout: 1} {
		assert.Equal(t, want, count(r)-before[r], r)
	}
}

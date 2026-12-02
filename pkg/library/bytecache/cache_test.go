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

package bytecache_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/mediactl/clustarr/pkg/library/bytecache"
)

func put(c *bytecache.Cache, name string, body []byte, version int64) {
	c.End(c.Begin("Episode", "media", name), body, version)
}

// TestTheCacheStaysUnderItsLimitAndEvictsTheLeastRecent (the ADR-0025
// batch, E4): the bytes held never pass the limit, and what goes first is
// what was read least recently.
func TestTheCacheStaysUnderItsLimitAndEvictsTheLeastRecent(t *testing.T) {
	body := make([]byte, 1000)
	c := bytecache.New(3500)
	c.Arm("Episode")
	for i := range 3 {
		put(c, fmt.Sprintf("e%d", i), body, 1)
	}
	assert.LessOrEqual(t, c.Bytes(), c.Limit())
	_, _, ok := c.Get("Episode", "media", "e0") // e0 is now the most recent
	assert.True(t, ok)
	put(c, "e3", body, 1)
	assert.LessOrEqual(t, c.Bytes(), c.Limit())
	held := map[string]bool{}
	for i := range 4 {
		_, _, held[fmt.Sprintf("e%d", i)] = c.Get("Episode", "media", fmt.Sprintf("e%d", i))
	}
	assert.Equal(t, map[string]bool{"e0": true, "e1": false, "e2": true, "e3": true}, held, "e1 was the least recently read")

	put(c, "huge", make([]byte, 4000), 1)
	_, _, ok = c.Get("Episode", "media", "huge")
	assert.False(t, ok, "an object larger than the cache is not held")
	assert.LessOrEqual(t, c.Bytes(), c.Limit())
}

// TestAFillAnInvalidationOvertookPutsNothing (E4): a miss that read the
// store before a write it is told of puts nothing, so the cache never
// keeps a body older than a write the feed delivered; a kind whose feed is
// not followed takes no fill.
func TestAFillAnInvalidationOvertookPutsNothing(t *testing.T) {
	c := bytecache.New(1 << 20)
	put(c, "e1", []byte("v1"), 1)
	_, _, ok := c.Get("Episode", "media", "e1")
	assert.False(t, ok, "a kind not armed takes no fill")

	c.Arm("Episode")
	tk := c.Begin("Episode", "media", "e1")   // the miss reads v1 ...
	c.Invalidate("Episode", "media", "e1", 2) // ... while v2 is written
	c.End(tk, []byte("v1"), 1)
	_, _, ok = c.Get("Episode", "media", "e1")
	assert.False(t, ok, "the overtaken fill put nothing")

	put(c, "e1", []byte("v2"), 2)
	c.Invalidate("Episode", "media", "e1", 2)
	body, v, ok := c.Get("Episode", "media", "e1")
	assert.True(t, ok, "an invalidation of a version already held keeps it")
	assert.Equal(t, int64(2), v)
	assert.Equal(t, "v2", string(body))

	c.Invalidate("Episode", "media", "e1", bytecache.Deleted)
	_, _, ok = c.Get("Episode", "media", "e1")
	assert.False(t, ok, "a delete drops it")

	put(c, "e1", []byte("v3"), 3)
	tk = c.Begin("Episode", "media", "e2")
	c.Purge("Episode")
	c.End(tk, []byte("x"), 1)
	_, _, ok1 := c.Get("Episode", "media", "e1")
	_, _, ok2 := c.Get("Episode", "media", "e2")
	assert.False(t, ok1 || ok2, "a purge drops the kind and refuses its fills in flight")
	assert.Zero(t, c.Bytes())
}

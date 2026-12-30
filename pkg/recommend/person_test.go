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

package recommend

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestProfileDigest(t *testing.T) {
	base := func() *PersonProfile {
		return &PersonProfile{
			BirthYear: 1980, Sex: "f", Region: "UK", Politics: "x",
			Likes: []string{"westerns", "horror"}, Avoids: []string{"gore", "war"}, Notes: "n",
		}
	}
	d := ProfileDigest(base())
	assert.Len(t, d, 16)

	t.Run("order and spaces of likes and avoids do not move it", func(t *testing.T) {
		p := base()
		p.Likes = []string{" horror", "westerns "}
		p.Avoids = []string{"war", "gore"}
		assert.Equal(t, d, ProfileDigest(p))
	})
	for name, edit := range map[string]func(*PersonProfile){
		"birth year": func(p *PersonProfile) { p.BirthYear = 1981 },
		"sex":        func(p *PersonProfile) { p.Sex = "m" },
		"region":     func(p *PersonProfile) { p.Region = "US" },
		"politics":   func(p *PersonProfile) { p.Politics = "y" },
		"likes":      func(p *PersonProfile) { p.Likes = append(p.Likes, "noir") },
		"avoids":     func(p *PersonProfile) { p.Avoids = p.Avoids[:1] },
		"notes":      func(p *PersonProfile) { p.Notes = "m" },
	} {
		t.Run("a change of "+name+" moves it", func(t *testing.T) {
			p := base()
			edit(p)
			assert.NotEqual(t, d, ProfileDigest(p))
		})
	}
	t.Run("nil and empty are empty", func(t *testing.T) {
		assert.Empty(t, ProfileDigest(nil))
		assert.Empty(t, ProfileDigest(&PersonProfile{}))
		assert.Empty(t, ProfileDigest(&PersonProfile{Likes: []string{}}))
		assert.True(t, (*PersonProfile)(nil).Empty())
		assert.False(t, base().Empty())
		for _, only := range []*PersonProfile{{BirthYear: 1}, {Sex: "x"}, {Region: "x"}, {Politics: "x"}, {Likes: []string{"x"}}, {Avoids: []string{"x"}}, {Notes: "x"}} {
			assert.False(t, only.Empty())
			assert.Len(t, ProfileDigest(only), 16)
		}
	})
}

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

package metadata_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	cataloghistory "github.com/mediactl/clustarr/app/catalog/history"
	"github.com/mediactl/clustarr/app/catalog/metadatainputs"
	"github.com/mediactl/clustarr/app/dispatch"
	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/app/remediation/metadata"
	"github.com/mediactl/clustarr/pkg/events"
)

// A metadata task the stream gave up on frees its item's slot at once,
// ahead of its day-long lapse; a dead letter of another durable frees
// nothing here.
func TestADeadLetteredMetadataAskFreesItsSlot(t *testing.T) {
	l := dispatch.New(dispatch.Options{Topology: events.Default()})
	key := remediation.ItemLedgerKey(remediation.Key{Kind: remediation.KindMovie, Namespace: "films", Name: "heat"})
	l.Published(metadatainputs.Durable, key, 1795900000)
	release := metadata.ReleaseDeadLetters(l)
	target := cataloghistory.Target{Kind: "Movie", Namespace: "films", Name: "heat"}

	release("catalog-search-normal", target)
	assert.True(t, l.Holds(metadatainputs.Durable, key, 1795900000), "another durable's dead letter freed a metadata slot")
	release(metadatainputs.Durable, target)
	assert.False(t, l.Holds(metadatainputs.Durable, key, 1795900000), "a dead-lettered metadata ask still holds its slot")
	assert.NotPanics(t, func() { metadata.ReleaseDeadLetters(nil)(metadatainputs.Durable, target) })
}

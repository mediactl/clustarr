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

package packet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/recommend/list"
)

// Floor is the least between two asks for one person and library (section 8).
const Floor = 30 * time.Minute

// Answer is the standing answer for a person's list of a library, kept beside
// the list in clustarr-recommend-lists and by title id, so that it still
// applies when the list has changed under it.
type Answer struct {
	Account int64  `json:"account"`
	Library string `json:"library"`
	// Digest is the digest of the packet the titles answer, "" before the
	// first answer. Asked is when the model was last asked, answered or not.
	Digest string    `json:"digest,omitempty"`
	Asked  time.Time `json:"asked"`
	Model  string    `json:"model,omitempty"`
	// Titles are what the answer says, by title id.
	Titles map[string]Change `json:"titles,omitempty"`
	// Unformed says the list's picks have not been formed again since this
	// answer was stored. A record without it was formed.
	Unformed bool `json:"unformed,omitempty"`
}

// Key is an answer's key in list.Bucket: the list's key and ".answer". A
// library's token holds no dot, so no list has it.
func Key(account int64, library string) string { return list.Key(account, library) + ".answer" }

// Read is the standing answer in kv (list.Bucket); false for none.
func Read(ctx context.Context, kv events.KV, account int64, library string) (Answer, bool, error) {
	e, err := kv.Get(ctx, Key(account, library))
	if errors.Is(err, events.ErrKeyNotFound) {
		return Answer{}, false, nil
	}
	if err != nil {
		return Answer{}, false, fmt.Errorf("packet: the answer for %d: %w", account, err)
	}
	var a Answer
	if err := json.Unmarshal(e.Value, &a); err != nil {
		// A record that does not decode is none: the next ask writes over it.
		return Answer{}, false, nil //nolint:nilerr // see above
	}
	return a, true, nil
}

// Put writes the answer whole: the turn's consumer is its one writer.
func Put(ctx context.Context, kv events.KV, a Answer) error {
	b, err := json.Marshal(a)
	if err != nil {
		return err
	}
	if _, err := kv.Put(ctx, Key(a.Account, a.Library), b); err != nil {
		return fmt.Errorf("packet: write the answer for %d: %w", a.Account, err)
	}
	return nil
}

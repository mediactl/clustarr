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
package manager

import (
	"time"

	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/pkg/library/readwrite"
)

// storeProgress is the loop's ProgressWriter over the library store's
// writer: the loop names its keys by their kind's type, the store by name.
type storeProgress struct{ p *readwrite.Progress }

// StoreProgress is p as the loop's ProgressWriter; nil for a nil p.
func StoreProgress(p *readwrite.Progress) remediation.ProgressWriter {
	if p == nil {
		return nil
	}
	return storeProgress{p: p}
}

func storeKey(k remediation.Key) readwrite.Key {
	return readwrite.Key{Kind: string(k.Kind), Namespace: k.Namespace, Name: k.Name}
}

func (s storeProgress) Begin(k remediation.Key) uint64 { return s.p.Begin(storeKey(k)) }

func (s storeProgress) Passed(k remediation.Key, began uint64, uid string, nextDue time.Time) {
	s.p.Passed(storeKey(k), began, readwrite.PassRecord{UID: uid, NextDue: nextDue})
}

func (s storeProgress) Owe(trigger string, keys ...remediation.Key) {
	out := make([]readwrite.Key, 0, len(keys))
	for _, k := range keys {
		out = append(out, storeKey(k))
	}
	s.p.Owe(trigger, out...)
}

func (s storeProgress) Handled(kind, namespace, name, rv string) {
	s.p.Handled(readwrite.Key{Kind: kind, Namespace: namespace, Name: name}, rv)
}

func (s storeProgress) Named(kind, namespace, name string, keys []remediation.Key) {
	out := make([]readwrite.Key, 0, len(keys))
	for _, k := range keys {
		out = append(out, storeKey(k))
	}
	s.p.Named(readwrite.Key{Kind: kind, Namespace: namespace, Name: name}, out)
}

func (s storeProgress) Floor(source, created string, floor int64) {
	s.p.Floor(source, readwrite.Cursor{Floor: floor, Created: created})
}

func (s storeProgress) Forget(kind, namespace, name string) {
	s.p.Forget(readwrite.Key{Kind: kind, Namespace: namespace, Name: name})
}

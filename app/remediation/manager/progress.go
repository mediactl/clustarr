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
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/types"

	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/app/remediation/childsync"
	"github.com/mediactl/clustarr/app/remediation/mfindex"
	"github.com/mediactl/clustarr/pkg/library"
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

func (s storeProgress) Passed(k remediation.Key, began uint64, pass remediation.Pass) {
	parents := make([]string, 0, len(pass.Parents))
	for _, p := range pass.Parents {
		parents = append(parents, string(p.Kind)+"/"+p.Namespace+"/"+p.Name)
	}
	s.p.Passed(storeKey(k), began, readwrite.PassRecord{
		UID: pass.UID, NextDue: pass.NextDue, PlannersVersion: pass.PlannersVersion,
		Audited: pass.Audited, Parents: parents,
	})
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

// storeStart is the loop's StartReader over the library store: what the
// last manager recorded, and the store's own answers about its rows.
type storeStart struct {
	p     *readwrite.Progress
	store *library.Store
}

// StoreStart is what a start reads, from p and store; nil for a nil p.
func StoreStart(p *readwrite.Progress, store *library.Store) remediation.StartReader {
	if p == nil || store == nil {
		return nil
	}
	return storeStart{p: p, store: store}
}

func loopKeys(in []readwrite.Key) []remediation.Key {
	out := make([]remediation.Key, 0, len(in))
	for _, k := range in {
		out = append(out, remediation.Key{Kind: remediation.KeyKind(k.Kind), Namespace: k.Namespace, Name: k.Name})
	}
	return out
}

func (s storeStart) Cursors(ctx context.Context) (map[string]remediation.StoredCursor, error) {
	in, err := s.p.Cursors(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]remediation.StoredCursor, len(in))
	for source, c := range in {
		out[source] = remediation.StoredCursor{Floor: c.Floor, Created: c.Created}
	}
	return out, nil
}

func (s storeStart) Owed(ctx context.Context) ([]remediation.Key, error) {
	in, err := s.p.Owed(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]remediation.Key, 0, len(in))
	for _, o := range in {
		out = append(out, remediation.Key{Kind: remediation.KeyKind(o.Kind), Namespace: o.Namespace, Name: o.Name})
	}
	return out, nil
}

// startDuePage bounds one read of the due keys at a start: every key of a
// library many times this one's size.
const startDuePage = 1 << 20

func (s storeStart) Due(ctx context.Context, until time.Time) ([]remediation.Key, error) {
	keys, _, err := s.p.Due(ctx, until, startDuePage)
	if err != nil {
		return nil, err
	}
	return loopKeys(keys), nil
}

// DueAt is the due loader's read (remediation.DueReader): the keys due by
// until, earliest first, with their due times.
func (s storeStart) DueAt(ctx context.Context, until time.Time, limit int) ([]remediation.Key, []time.Time, error) {
	keys, dues, err := s.p.Due(ctx, until, limit)
	if err != nil {
		return nil, nil, err
	}
	return loopKeys(keys), dues, nil
}

// VersionBehind is the pacer's version lane read (remediation.PacerReader).
func (s storeStart) VersionBehind(ctx context.Context, versions map[remediation.KeyKind]string, after remediation.Key, limit int) ([]remediation.Key, error) {
	byKind := make(map[string]string, len(versions))
	for kind, v := range versions {
		byKind[string(kind)] = v
	}
	keys, err := s.p.VersionBehind(ctx, byKind, storeKey(after), limit)
	if err != nil {
		return nil, err
	}
	return loopKeys(keys), nil
}

// AuditNext is the pacer's audit lane read.
func (s storeStart) AuditNext(ctx context.Context, limit int) ([]remediation.Key, error) {
	keys, err := s.p.AuditNext(ctx, limit)
	if err != nil {
		return nil, err
	}
	return loopKeys(keys), nil
}

// AuditStats is the pacer's counts.
func (s storeStart) AuditRequested(ctx context.Context) (time.Time, bool, error) {
	return s.p.AuditRequested(ctx)
}

func (s storeStart) AuditFinished(ctx context.Context, at time.Time) error {
	return s.p.AuditFinished(ctx, at)
}

func (s storeStart) AuditResumeAt(ctx context.Context, at time.Time) (remediation.Key, error) {
	k, err := s.p.AuditResumeAt(ctx, at)
	return remediation.Key{Kind: remediation.KeyKind(k.Kind), Namespace: k.Namespace, Name: k.Name}, err
}

func (s storeStart) AuditMark(ctx context.Context, at time.Time, after remediation.Key) error {
	return s.p.AuditMark(ctx, at, storeKey(after))
}

func (s storeStart) KeysAfter(ctx context.Context, after remediation.Key, limit int) ([]remediation.Key, error) {
	keys, err := s.p.KeysAfter(ctx, storeKey(after), limit)
	return loopKeys(keys), err
}

func (s storeStart) AuditStats(ctx context.Context) (time.Time, int, error) {
	return s.p.AuditStats(ctx)
}

// Invariant is a structural invariant's keys (remediation.InvariantReader).
func (s storeStart) Invariant(ctx context.Context, reason string, limit int) ([]remediation.Key, error) {
	keys, err := s.p.Invariant(ctx, s.store.Schemas(), reason, readwrite.InvariantIndexes{Item: mfindex.Item, Path: mfindex.Path, FloorSource: remediation.KindSource}, limit)
	if err != nil {
		return nil, err
	}
	return loopKeys(keys), nil
}

// RepairIndexOrphans drops the index rows of objects gone, every kind.
func (s storeStart) RepairIndexOrphans(ctx context.Context) error {
	for _, sch := range s.store.Schemas() {
		if err := s.store.IndexOrphans(ctx, sch); err != nil {
			return err
		}
	}
	return nil
}

// KeysWhere is kind's keys whose selectable field equals value
// (remediation.InflightReader): a key read, no body decoded.
func (s storeStart) KeysWhere(ctx context.Context, kind, field, value string) ([]types.NamespacedName, error) {
	sch, err := s.schemaOf(kind)
	if err != nil {
		return nil, err
	}
	return s.store.Keys(ctx, sch, "", fields.OneTermEqualSelector(field, value), nil)
}

// IndexedKeys is kind's keys indexed under ix with a value that starts
// with prefix (remediation.InflightReader), from the index rows; an index
// the leader's indexer is still building is remediation.ErrIndexNotReady.
func (s storeStart) IndexedKeys(ctx context.Context, kind, ix, prefix string) ([]types.NamespacedName, error) {
	sch, err := s.schemaOf(kind)
	if err != nil {
		return nil, err
	}
	usable, err := s.store.IndexUsable(ctx, sch, ix)
	if err != nil {
		return nil, err
	}
	if !usable {
		return nil, fmt.Errorf("%s %s: %w", kind, ix, remediation.ErrIndexNotReady)
	}
	return s.store.IndexFirst(ctx, sch, "", ix, prefix, math.MaxInt32)
}

// schemaOf is kind's schema in the store.
func (s storeStart) schemaOf(kind string) (*library.Schema, error) {
	for gk, sch := range s.store.Schemas() {
		if gk.Kind == kind {
			return sch, nil
		}
	}
	return nil, fmt.Errorf("remediation: %s is not a library kind", kind)
}

func (s storeStart) RowsSince(ctx context.Context, kind string, floor int64) ([]types.NamespacedName, []int64, error) {
	sch, err := s.schemaOf(kind)
	if err != nil {
		return nil, nil, err
	}
	keys, versions, err := s.p.RowsSince(ctx, sch.Table, floor)
	if err != nil {
		return nil, nil, err
	}
	out := make([]types.NamespacedName, 0, len(keys))
	for _, k := range keys {
		out = append(out, types.NamespacedName{Namespace: k.Namespace, Name: k.Name})
	}
	return out, versions, nil
}

func (s storeStart) RowsGone(ctx context.Context, kind string) ([]types.NamespacedName, error) {
	sch, err := s.schemaOf(kind)
	if err != nil {
		return nil, err
	}
	keys, err := s.p.RowsGone(ctx, kind, sch.Table)
	if err != nil {
		return nil, err
	}
	out := make([]types.NamespacedName, 0, len(keys))
	for _, k := range keys {
		out = append(out, types.NamespacedName{Namespace: k.Namespace, Name: k.Name})
	}
	return out, nil
}

// RowsReplaced is kind's keys made again under their names while no
// manager ran (D2b).
func (s storeStart) RowsReplaced(ctx context.Context, kind string) ([]types.NamespacedName, error) {
	sch, err := s.schemaOf(kind)
	if err != nil {
		return nil, err
	}
	keys, err := s.p.RowsReplaced(ctx, kind, sch.Table)
	if err != nil {
		return nil, err
	}
	out := make([]types.NamespacedName, 0, len(keys))
	for _, k := range keys {
		out = append(out, types.NamespacedName{Namespace: k.Namespace, Name: k.Name})
	}
	return out, nil
}

// Trim is the oldest sequence kind's change feed holds (D2b).
func (s storeStart) Trim(ctx context.Context, kind string) (int64, error) {
	return s.p.FeedTrim(ctx, kind)
}

// AllKeys is every key of kind: a fallen-back kind's whole pass (D2b), keys
// only.
func (s storeStart) AllKeys(ctx context.Context, kind string) ([]types.NamespacedName, error) {
	sch, err := s.schemaOf(kind)
	if err != nil {
		return nil, err
	}
	return s.store.Keys(ctx, sch, "", nil, nil)
}

func (s storeStart) Head(ctx context.Context, kind string) (int64, error) {
	sch, err := s.schemaOf(kind)
	if err != nil {
		return 0, err
	}
	return s.store.Head(ctx, sch)
}

func (s storeStart) Refs(ctx context.Context, kind, namespace, name string) ([]remediation.Key, error) {
	in, err := s.p.Refs(ctx, readwrite.Key{Kind: kind, Namespace: namespace, Name: name})
	if err != nil {
		return nil, err
	}
	return loopKeys(in), nil
}

func (s storeStart) Handled(ctx context.Context, kind string) (map[types.NamespacedName]string, error) {
	in, err := s.p.HandledOf(ctx, kind)
	if err != nil {
		return nil, err
	}
	out := make(map[types.NamespacedName]string, len(in))
	for k, rv := range in {
		out[types.NamespacedName{Namespace: k.Namespace, Name: k.Name}] = rv
	}
	return out, nil
}

func (s storeStart) Passed(ctx context.Context, kind string) (map[types.NamespacedName]struct{}, error) {
	in, err := s.p.PassedOf(ctx, kind)
	if err != nil {
		return nil, err
	}
	out := make(map[types.NamespacedName]struct{}, len(in))
	for k := range in {
		out[types.NamespacedName{Namespace: k.Namespace, Name: k.Name}] = struct{}{}
	}
	return out, nil
}

func (s storeStart) Known(ctx context.Context, k remediation.Key) (bool, error) {
	return s.p.Known(ctx, storeKey(k))
}

func (s storeStart) HasDue(ctx context.Context, k remediation.Key) (bool, error) {
	return s.p.HasDue(ctx, storeKey(k))
}

func (s storeStart) DueOf(ctx context.Context, k remediation.Key) (time.Time, error) {
	return s.p.DueOf(ctx, storeKey(k))
}

func (s storeStart) PassedAt(ctx context.Context, k remediation.Key) (time.Time, error) {
	return s.p.PassedAt(ctx, storeKey(k))
}

func (s storeStart) Unrecorded(ctx context.Context, kind string) ([]types.NamespacedName, error) {
	sch, err := s.schemaOf(kind)
	if err != nil {
		return nil, err
	}
	keys, err := s.p.RowsUnrecorded(ctx, kind, sch.Table)
	if err != nil {
		return nil, err
	}
	out := make([]types.NamespacedName, 0, len(keys))
	for _, k := range keys {
		out = append(out, types.NamespacedName{Namespace: k.Namespace, Name: k.Name})
	}
	return out, nil
}

// ChildSyncManager is the name the containers' fan-out memo is kept under
// in the library store's memory of what the manager last did
// (library.applied): no field manager's, so no apply's.
const ChildSyncManager = "sync/children"

// childSyncStore is the containers' fan-out memo (childsync.Store) in the
// library store's memory of what the manager last did (readwrite.Applied,
// under a manager name of its own): an entry's version is the fan-out's
// Key, and where an apply's entry holds a digest this one holds when it
// was recorded.
type childSyncStore struct{ a *readwrite.Applied }

// ChildSyncStore is a as the containers' childsync.Store; nil for a nil a.
func ChildSyncStore(a *readwrite.Applied) childsync.Store {
	if a == nil {
		return nil
	}
	return childSyncStore{a: a}
}

func (s childSyncStore) Last(uid types.UID) (childsync.Key, time.Time, bool) {
	version, stamp, ok := s.a.Last(uid)
	if !ok {
		return childsync.Key{}, time.Time{}, false
	}
	gen, refreshed, cut := strings.Cut(version, "/")
	g, err1 := strconv.ParseInt(gen, 10, 64)
	r, err2 := strconv.ParseInt(refreshed, 10, 64)
	if !cut || err1 != nil || err2 != nil {
		return childsync.Key{}, time.Time{}, false
	}
	at := time.Unix(int64(binary.BigEndian.Uint64(stamp[:8])), 0) //nolint:gosec // a time this code wrote
	return childsync.KeyAt(g, time.Unix(r, 0)), at, true
}

func (s childSyncStore) Record(uid types.UID, k childsync.Key, at time.Time) {
	var stamp [sha256.Size]byte
	binary.BigEndian.PutUint64(stamp[:8], uint64(at.Unix())) //nolint:gosec // after 1970
	s.a.Applied(uid, strconv.FormatInt(k.Generation, 10)+"/"+strconv.FormatInt(k.RefreshedAt.Unix(), 10), stamp)
}

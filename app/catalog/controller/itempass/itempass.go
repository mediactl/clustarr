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

package itempass

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"reflect"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogac "github.com/mediactl/clustarr/api/applyconfiguration/catalog/v1alpha1"
	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/k8s"
)

// Contribution is what the item stages decided for the catalog apply,
// which each kind's own renderer folds into its one catalog status
// (ADR-0019 §7.0). nil fields are "this pass decided nothing: re-send the
// stored value".
type Contribution struct {
	Downloads      *[]catalogv1alpha1.DownloadEntry
	DownloadPhase  *commonv1.DownloadPhase
	DownloadNonces *catalogv1alpha1.DownloadNonces

	// Views on an Episode or Issue, from its container's entries (§6.1).
	// Viewed reports that the stage computed them this pass; then a nil
	// ActiveDownloadRef is "no covering entry" rather than "decided nothing".
	Viewed            bool
	Covering          []catalogv1alpha1.DownloadEntry
	ActiveDownloadRef *string
	DonorOpen         bool

	// Donors are the audio donors imported for a Movie or Episode, one per
	// imported audioDonor entry covering it whose execute record names the
	// reduced audio (loop spec §2.6; ADR-0019 F7.1): the kind keeps the
	// newest in status.audio.donor (rollup.Donor), carrying its stored donor
	// forward when none is newer.
	Donors []catalogv1alpha1.AudioDonor
}

// Set is one other field manager's complete set on the item (R5): status
// JSON field names to values; a name mapped to nil is sent as absent.
type Set struct {
	Manager k8s.FieldManager
	Fields  map[string]any
}

// Pass rides the context of one item pass.
type Pass struct {
	Contribution Contribution
	// Admitter admits a task the kind publishes itself (ADR-0019 R23; nil
	// admits everything: tests, F4's harness). See Admit.
	Admitter Admitter
	// Applies remembers what the catalog apply last left on each item, so
	// itemstatus.Apply sends none that would change nothing (nil: every
	// apply is sent).
	Applies Applies
	// View is the item the stages planned on, which the kind's own pass
	// starts from (Read): nil outside a staged pass.
	View client.Object
	// Now is the pass's moment, read once from the loop's clock when the
	// pass begins: every stage and the kind's own pass plan at the same
	// one (Now). Zero outside a staged pass.
	Now time.Time

	mu        sync.Mutex
	retry     time.Duration
	landedRV  string
	landed    bool
	unchanged bool
	wrote     bool
	moved     []string
}

// MarkWrote records that the catalog apply moved the item's version: it
// was sent and it changed something. itemstatus.Apply calls it; a nil Pass
// ignores it.
func (p *Pass) MarkWrote() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.wrote = true
}

// MarkMoved records the names of the top-level status fields the catalog
// apply changed (names, never values): what the loop says of a pass that
// wrote when it holds it against a start's reckoning.
func (p *Pass) MarkMoved(fields []string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.moved = fields
}

// MovedFields is the fields MarkMoved recorded.
func (p *Pass) MovedFields() []string {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.moved
}

// Wrote reports that this pass's catalog apply changed the item.
func (p *Pass) Wrote() bool {
	if p == nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.wrote
}

// Applies is the item path's memory of its own catalog applies: for each
// item, the declaration last applied and the resourceVersion that apply
// left. An item still at that resourceVersion is exactly what that
// declaration made it, so applying the same declaration again changes
// nothing, whoever owns which field -- the one case an item apply can be
// known a no-op without the managedFields the cache strips. Before it, a
// pass that only waited (an Album refused a metadata slot asked again every
// ten seconds) cost the apiserver a full server-side apply each time: about
// 40 a second on talos, 2026-11-26.
type Applies interface {
	// Unchanged reports that the item uid, read at rv, is what the
	// declaration with this digest last left.
	Unchanged(uid types.UID, rv string, digest [sha256.Size]byte) bool
	// Applied records that applying the declaration left uid at rv.
	Applied(uid types.UID, rv string, digest [sha256.Size]byte)
}

type passKey struct{}

// With returns ctx carrying p.
func With(ctx context.Context, p *Pass) context.Context {
	return context.WithValue(ctx, passKey{}, p)
}

// Read is the item a kind's own pass starts from: inside a staged pass the
// object the stages planned on (Pass.View), a copy of it; outside one, r's.
//
// The kind's catalog apply is preconditioned on the resourceVersion of the
// object it read, and it carries the stages' contribution, so the two must
// be one object. They were two reads until 2026-11-27, the stages' and then
// the kind's own from the manager's cache, and the cache can catch up with
// the pass before's apply in between: the stages planned on status from
// before it, the kind read the status after it, and the apply landed at
// that newer resourceVersion with the older plan. On talos five imports ran
// twice that way in one night (Ascendance of a Bookworm 1x05, 1x26 and
// 1x27 in one pass): the pass before had sent an execute and recorded its
// seq, this one saw the answered inspection alone and sent another at a new
// seq, the first placed the file, the second found the source gone and its
// failure was the answer the entry kept. Read from the view, a pass on a
// stale object is a Conflict at the apiserver, and sends nothing.
func Read(ctx context.Context, r client.Reader, key client.ObjectKey, out client.Object) error {
	if p := From(ctx); p != nil && p.View != nil &&
		p.View.GetNamespace() == key.Namespace && p.View.GetName() == key.Name {
		view, dst := reflect.ValueOf(p.View.DeepCopyObject()), reflect.ValueOf(out)
		if view.Type() == dst.Type() && dst.Kind() == reflect.Pointer {
			dst.Elem().Set(view.Elem())
			return nil
		}
	}
	return r.Get(ctx, key, out)
}

// Now is the moment the pass on ctx plans at, in UTC: the loop's clock as
// it read when the pass began, or the process's clock outside a staged
// pass (a test's direct call, a watch's map function). A kind's pass reads
// the time here and nowhere else (TestThePassesReadOneClock): what a pass
// plans must be a function of what it read and this one moment, so that
// the same item read at a later moment plans the same until the due time
// it named (the resumable-reconcile design §5, the time test), and a test
// can move the moment.
func Now(ctx context.Context) time.Time {
	if p := From(ctx); p != nil && !p.Now.IsZero() {
		return p.Now.UTC()
	}
	return time.Now().UTC()
}

// From is the pass ctx carries; nil outside a staged pass (tests, F4's
// harness), which every helper below treats as "decided nothing".
func From(ctx context.Context) *Pass {
	p, _ := ctx.Value(passKey{}).(*Pass)
	return p
}

// Landed records that the catalog apply landed at rv. itemstatus.Apply
// calls it; a nil Pass ignores it.
func (p *Pass) Landed(rv string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.landedRV, p.landed = rv, true
}

// Kept records that the catalog apply was not sent because the item, at rv,
// already is what it declares (Applies): the pass goes on as if it had
// landed there. itemstatus.Apply calls it; a nil Pass ignores it.
func (p *Pass) Kept(rv string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.landedRV, p.landed, p.unchanged = rv, true, true
}

// Unchanged reports that this pass's catalog apply was kept back as a
// no-op (Kept).
func (p *Pass) Unchanged() bool {
	if p == nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.unchanged
}

// LandedRV is the resourceVersion the catalog apply returned, and whether
// it landed this pass.
func (p *Pass) LandedRV() (string, bool) {
	if p == nil {
		return "", false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.landedRV, p.landed
}

// Downloads is the entry list a catalog apply sends: the pass's decision
// when it made one, else the stored list.
func Downloads(p *Pass, stored []catalogv1alpha1.DownloadEntry) []catalogv1alpha1.DownloadEntry {
	if p != nil && p.Contribution.Downloads != nil {
		return *p.Contribution.Downloads
	}
	return stored
}

// Phase is the downloadPhase a catalog apply sends.
func Phase(p *Pass, stored commonv1.DownloadPhase) commonv1.DownloadPhase {
	if p != nil && p.Contribution.DownloadPhase != nil {
		return *p.Contribution.DownloadPhase
	}
	return stored
}

// Nonces is the downloadNonces a catalog apply sends.
func Nonces(p *Pass, stored *catalogv1alpha1.DownloadNonces) *catalogv1alpha1.DownloadNonces {
	if p != nil && p.Contribution.DownloadNonces != nil {
		return p.Contribution.DownloadNonces
	}
	return stored
}

// ActiveRef is an Episode's or Issue's activeDownloadRef: the covering
// entry's id when the view was computed this pass, else the stored value.
func ActiveRef(p *Pass, stored *string) *string {
	if p != nil && p.Contribution.Viewed {
		return p.Contribution.ActiveDownloadRef
	}
	return stored
}

// Donor reports a covering audio donor entry open, when the view was
// computed this pass; else fallback (the kind's own reading).
func Donor(p *Pass, fallback bool) bool {
	if p != nil && p.Contribution.Viewed {
		return p.Contribution.DonorOpen
	}
	return fallback
}

// Donors are the imported audio donors the downloads stage found this
// pass; nil outside a staged pass or when it found none, which keeps the
// stored donor.
func Donors(p *Pass) []catalogv1alpha1.AudioDonor {
	if p == nil {
		return nil
	}
	return p.Contribution.Donors
}

// HasContribution reports that a stage decided something for the catalog
// apply this pass; the deletion path applies status only then.
func HasContribution(p *Pass) bool {
	if p == nil {
		return false
	}
	c := p.Contribution
	return c.Downloads != nil || c.DownloadPhase != nil || c.DownloadNonces != nil || c.Viewed
}

// EntryACs renders entries as apply configurations: the one place a
// DownloadEntry becomes one, shared by every kind's renderer so all eight
// declare the same leaves.
func EntryACs(entries []catalogv1alpha1.DownloadEntry) []*catalogac.DownloadEntryApplyConfiguration {
	out := make([]*catalogac.DownloadEntryApplyConfiguration, 0, len(entries))
	for i := range entries {
		out = append(out, EntryAC(&entries[i]))
	}
	return out
}

// NoncesAC renders downloadNonces, nil for none.
func NoncesAC(n *catalogv1alpha1.DownloadNonces) *catalogac.DownloadNoncesApplyConfiguration {
	if n == nil || (n.Remove == "" && n.Resume == "" && n.Import == "" && n.Unblock == "") {
		return nil
	}
	ac := catalogac.DownloadNonces()
	if n.Remove != "" {
		ac = ac.WithRemove(n.Remove)
	}
	if n.Resume != "" {
		ac = ac.WithResume(n.Resume)
	}
	if n.Import != "" {
		ac = ac.WithImport(n.Import)
	}
	if n.Unblock != "" {
		ac = ac.WithUnblock(n.Unblock)
	}
	return ac
}

// EntryAC renders one entry as its apply configuration through JSON: an
// apply configuration has the type's JSON shape with every field a pointer,
// so the round trip sends exactly the fields the entry serialises -- its
// always-written booleans included -- and stays complete as the type grows.
func EntryAC(e *catalogv1alpha1.DownloadEntry) *catalogac.DownloadEntryApplyConfiguration {
	ac := &catalogac.DownloadEntryApplyConfiguration{}
	roundTrip(e, ac)
	return ac
}

// roundTrip copies from into an apply configuration of the same JSON shape.
// A typed API struct always marshals, and its own JSON always decodes into
// its apply configuration, so a failure is a programming error.
func roundTrip(from, into any) {
	b, err := json.Marshal(from)
	if err != nil {
		panic("itempass: marshal " + err.Error())
	}
	if err := json.Unmarshal(b, into); err != nil {
		panic("itempass: unmarshal " + err.Error())
	}
}

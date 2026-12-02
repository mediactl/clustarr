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

package tunerconfig

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/types"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/records"
)

const (
	// PlanVersion is the form of Plan.Config this build writes and reads.
	// It moves when a Config an older executor would misread can be
	// written: a field added that it may ignore moves nothing.
	PlanVersion = 1
	// Kind is the kind a plan's item names.
	Kind = "IPTVProvider"
	// MaxPlanValue is the bucket's value limit. A plan over it is refused
	// whole, never cut: about 9,000 channels fit.
	MaxPlanValue = int(events.LiveTVPlansMaxValueSize)
	// maxConfig bounds what Decode inflates.
	maxConfig = 64 << 20
)

// ErrUnknownVersion is a plan of a version this build does not read.
var ErrUnknownVersion = errors.New("tunerconfig: the plan's version is not one this build reads")

// KeyRef names a Secret a plan's credentials are in: Key is the key of a
// token's Secret (an account's Secret holds the two fixed keys), Version the
// Secret's resourceVersion as the manager last read it, so a Secret
// rewritten in place is a new plan and the executor reads it again.
type KeyRef struct {
	Name    string `json:"name"`
	Key     string `json:"key,omitempty"`
	Version string `json:"version,omitempty"`
}

// SecretRefs are the Secrets a provider's credentials are read from, all in
// Namespace: its account's (nil for an M3U provider naming none), its Plex
// guide's token and its guide sources' token. No value of one is ever in a
// plan.
type SecretRefs struct {
	Namespace    string  `json:"namespace"`
	Account      *KeyRef `json:"account,omitempty"`
	PlexGuide    *KeyRef `json:"plexGuide,omitempty"`
	GuideSources *KeyRef `json:"guideSources,omitempty"`
}

// Credentials are what the Secrets a plan names hold. A token's error says
// why there is none; the Config carries it to the tuner's snapshot as the
// manager's own read once did.
type Credentials struct {
	Username, Password          string
	PlexToken, PlexTokenError   string
	GuideToken, GuideTokenError string
}

// Plan is one provider's Config as the manager decided it, for the Live TV
// executor to serve: the record the provider controller writes when the
// Config changes, and the only thing the executor reads of a provider.
type Plan struct {
	schema.RecordHeader
	// Version is PlanVersion as its writer knew it.
	Version int `json:"version"`
	// Digest names the plan: its provider, its Config and the Secrets it
	// names. The executor's status record repeats it once a render was built
	// from the plan.
	Digest  string     `json:"digest,omitempty"`
	Secrets SecretRefs `json:"secrets"`
	// Removed withdraws the plan: the provider is deleted or disabled, and
	// the executor stops serving it. A withdrawn plan carries no Config.
	Removed bool `json:"removed,omitempty"`
	// Config is the gzip of the Config's JSON, its credentials left out and
	// its channels in the order of their object names.
	Config []byte `json:"config,omitempty"`
}

// PlanSpec is clustarr-livetv-plans' protocol: one record per IPTVProvider,
// keyed PlanKey(namespace, name), written by the manager's provider
// controller and read by the Live TV executor.
func PlanSpec() records.Spec[*Plan] {
	return records.Spec[*Plan]{
		Remediation: "livetv-plan",
		Bucket:      events.BucketLiveTVPlans,
		Schema:      "livetv.Plan.v1",
		MaxValue:    MaxPlanValue,
		New:         func() *Plan { return &Plan{} },
		KeyOf: func(p *Plan) (string, string) {
			if p.Item == nil {
				return "", ""
			}
			return p.Item.Namespace + "/" + p.Item.Name, ""
		},
	}
}

// PlanKey is a provider's plan key. It is the provider's namespace and
// name, not its UID: the reconcile of a provider that is gone knows no UID,
// and the tuner keys a provider the same way.
func PlanKey(key types.NamespacedName) string {
	return events.RecordKey(key.Namespace + "/" + key.Name)
}

// Provider is the provider a plan is for.
func (p *Plan) Provider() (schema.Ref, bool) {
	if p.Item == nil {
		return schema.Ref{}, false
	}
	return p.Item.Ref, true
}

// wire is c as a plan carries it: no credential, no token's error (the
// executor's own read says it), no plan digest, and its channels in one
// order whatever order they were listed in. c is not changed.
func wire(c Config) Config {
	c.Username, c.Password, c.Plan = "", "", ""
	if c.Plex != nil {
		pc := *c.Plex
		pc.Token, pc.TokenError = "", ""
		c.Plex = &pc
	}
	if c.GuideSources != nil {
		gc := *c.GuideSources
		gc.Token, gc.TokenError = "", ""
		c.GuideSources = &gc
	}
	c.Channels = slices.Clone(c.Channels)
	slices.SortStableFunc(c.Channels, func(a, b ChannelConfig) int { return strings.Compare(a.Object, b.Object) })
	return c
}

// WithCredentials is c with the credentials its plan left out.
func (c Config) WithCredentials(cr Credentials) Config {
	c.Username, c.Password = cr.Username, cr.Password
	if c.Plex != nil {
		pc := *c.Plex
		pc.Token, pc.TokenError = cr.PlexToken, cr.PlexTokenError
		c.Plex = &pc
	}
	if c.GuideSources != nil {
		gc := *c.GuideSources
		gc.Token, gc.TokenError = cr.GuideToken, cr.GuideTokenError
		c.GuideSources = &gc
	}
	return c
}

func digestOf(provider schema.Ref, config []byte, refs SecretRefs) (string, error) {
	who, err := json.Marshal(struct {
		Version  int        `json:"version"`
		Provider schema.Ref `json:"provider"`
		Secrets  SecretRefs `json:"secrets"`
	}{PlanVersion, provider, refs})
	if err != nil {
		return "", err
	}
	h := sha256.New()
	h.Write(who)
	h.Write([]byte{0})
	h.Write(config)
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Encode is c as provider's plan: its credentials left out, the Secrets
// they are in named by refs.
func Encode(provider schema.Ref, c Config, refs SecretRefs) (*Plan, error) {
	raw, err := json.Marshal(wire(c))
	if err != nil {
		return nil, fmt.Errorf("tunerconfig: encode %s/%s: %w", provider.Namespace, provider.Name, err)
	}
	sum, err := digestOf(provider, raw, refs)
	if err != nil {
		return nil, fmt.Errorf("tunerconfig: encode %s/%s: %w", provider.Namespace, provider.Name, err)
	}
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err == nil {
		_, err = zw.Write(raw)
	}
	if err == nil {
		err = zw.Close()
	}
	if err != nil {
		return nil, fmt.Errorf("tunerconfig: encode %s/%s: %w", provider.Namespace, provider.Name, err)
	}
	return &Plan{
		RecordHeader: schema.RecordHeader{Item: &schema.ItemRef{Kind: Kind, Ref: provider}, State: records.StateAnswered},
		Version:      PlanVersion, Digest: sum, Secrets: refs, Config: buf.Bytes(),
	}, nil
}

// Decode is the Config p carries, its credentials still to be read and its
// Plan naming p. A plan of another version is ErrUnknownVersion, and one
// whose Config is not the one its digest names is refused.
func (p *Plan) Decode() (Config, error) {
	provider, ok := p.Provider()
	switch {
	case p.Version != PlanVersion:
		return Config{}, fmt.Errorf("%w: %d, and this build reads %d", ErrUnknownVersion, p.Version, PlanVersion)
	case !ok:
		return Config{}, errors.New("tunerconfig: the plan names no provider")
	case p.Removed:
		return Config{}, errors.New("tunerconfig: the plan is withdrawn")
	}
	zr, err := gzip.NewReader(bytes.NewReader(p.Config))
	if err != nil {
		return Config{}, fmt.Errorf("tunerconfig: decode %s/%s: %w", provider.Namespace, provider.Name, err)
	}
	raw, err := io.ReadAll(io.LimitReader(zr, maxConfig+1))
	if err != nil {
		return Config{}, fmt.Errorf("tunerconfig: decode %s/%s: %w", provider.Namespace, provider.Name, err)
	}
	if len(raw) > maxConfig {
		return Config{}, fmt.Errorf("tunerconfig: decode %s/%s: the Config is over %d bytes", provider.Namespace, provider.Name, maxConfig)
	}
	sum, err := digestOf(provider, raw, p.Secrets)
	if err != nil || sum != p.Digest {
		return Config{}, fmt.Errorf("tunerconfig: decode %s/%s: the Config is not the one the plan's digest names", provider.Namespace, provider.Name)
	}
	var c Config
	if err := json.Unmarshal(raw, &c); err != nil {
		return Config{}, fmt.Errorf("tunerconfig: decode %s/%s: %w", provider.Namespace, provider.Name, err)
	}
	c.Plan = p.Digest
	return c, nil
}

// Planner writes each provider's plan when it changes. It is the manager's
// provider controller's, and safe for concurrent use.
type Planner struct {
	W *records.Writer[*Plan]
	// Now is the clock; nil is time.Now.
	Now func() time.Time
	// OnWritten, when set, is told of each plan written: its provider and
	// the bytes of its record, of the MaxPlanValue a record may be.
	OnWritten func(ctx context.Context, provider schema.Ref, bytes int)

	mu sync.Mutex
	// last is each provider's digest on record, "" for a withdrawn plan.
	last map[string]string
}

func (pl *Planner) now() time.Time {
	if pl.Now != nil {
		return pl.Now().UTC()
	}
	return time.Now().UTC()
}

func (pl *Planner) recall(key string) (string, bool) {
	pl.mu.Lock()
	defer pl.mu.Unlock()
	d, ok := pl.last[key]
	return d, ok
}

func (pl *Planner) remember(key, digest string) {
	pl.mu.Lock()
	defer pl.mu.Unlock()
	if pl.last == nil {
		pl.last = map[string]string{}
	}
	pl.last[key] = digest
}

func seqAfter(cur *Plan, ok bool, now time.Time) int64 {
	seq := now.UnixMilli()
	if ok && cur.Seq >= seq {
		seq = cur.Seq + 1
	}
	return seq
}

// Publish writes c as provider's plan unless the plan on record is already
// it: digest names the plan either way, and written is whether it wrote. A
// Config too large for a record is records.ErrTooLarge, the plan on record
// left as it was.
func (pl *Planner) Publish(ctx context.Context, provider schema.Ref, c Config, refs SecretRefs) (digest string, written bool, err error) {
	plan, err := Encode(provider, c, refs)
	if err != nil {
		return "", false, err
	}
	key := PlanKey(types.NamespacedName{Namespace: provider.Namespace, Name: provider.Name})
	if d, ok := pl.recall(key); ok && d == plan.Digest {
		return plan.Digest, false, nil
	}
	now := pl.now()
	verdict, err := pl.W.Update(ctx, key, func(cur *Plan, ok bool) (*Plan, bool) {
		if ok && !cur.Removed && cur.Digest == plan.Digest {
			return cur, false
		}
		plan.Seq, plan.AnsweredAt = seqAfter(cur, ok, now), &now
		return plan, true
	})
	if err != nil {
		return "", false, err
	}
	pl.remember(key, plan.Digest)
	if verdict == records.Wrote && pl.OnWritten != nil {
		if raw, err := json.Marshal(plan); err == nil {
			pl.OnWritten(ctx, provider, len(raw))
		}
	}
	return plan.Digest, verdict == records.Wrote, nil
}

// Withdraw marks key's plan removed, once: a provider that is deleted or
// disabled. One that never had a plan has nothing to withdraw.
func (pl *Planner) Withdraw(ctx context.Context, key types.NamespacedName) error {
	k := PlanKey(key)
	if d, ok := pl.recall(k); ok && d == "" {
		return nil
	}
	now := pl.now()
	_, err := pl.W.Update(ctx, k, func(cur *Plan, ok bool) (*Plan, bool) {
		if !ok || cur.Removed {
			return cur, false
		}
		return &Plan{
			RecordHeader: schema.RecordHeader{Item: cur.Item, Seq: seqAfter(cur, ok, now), State: records.StateWithdrawn, AnsweredAt: &now},
			Version:      PlanVersion, Secrets: SecretRefs{Namespace: cur.Secrets.Namespace}, Removed: true,
		}, true
	})
	if err != nil {
		return err
	}
	pl.remember(k, "")
	return nil
}

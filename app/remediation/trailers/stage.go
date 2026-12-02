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

// Package trailers is the remediation loop's trailers stage and the
// removal of gone items' trailers (ADR-0028, the data service design
// §7.2): the manager decides which Movie or Series is owed a look at its
// trailer and hands the trailers agent a task carrying what the look reads
// of the item; the agent, which reads no custom resource, answers in the
// item's record in clustarr-trailers and acks. The stage writes no status:
// what it knows of an item's trailer is that record.
package trailers

import (
	"context"
	"errors"
	"math"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/trailerplan"
	"github.com/mediactl/clustarr/app/dispatch"
	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/records/recordsource"
	pkgtrailers "github.com/mediactl/clustarr/pkg/trailers"
)

// Durable is the trailers agent's consumer a look is admitted on.
const Durable = events.ConsumerTrailers

// Options is what the stage reads through.
type Options struct {
	// Reader is the manager's cache: the item's root folder is read from it.
	Reader client.Reader
	Bus    events.Bus
	// Dispatch admits each look, so a library with no trailers yet is asked
	// for a few at a time; nil admits every one.
	Dispatch *dispatch.Ledger
}

// Stage is the trailers stage (remediation.ItemStage and Watcher).
type Stage struct {
	o  Options
	kv events.KV
}

var (
	_ remediation.ItemStage = (*Stage)(nil)
	_ remediation.Watcher   = (*Stage)(nil)
)

// New builds the stage.
func New(o Options) *Stage {
	return &Stage{o: o, kv: o.Bus.KV(events.BucketTrailers)}
}

// Name implements remediation.ItemStage.
func (s *Stage) Name() remediation.ItemStageName { return remediation.StageTrailers }

// Applies implements remediation.ItemStage: movies and series.
func (s *Stage) Applies(k remediation.KeyKind) bool { return applies(k) }

func applies(k remediation.KeyKind) bool {
	return k == remediation.KindMovie || k == remediation.KindSeries
}

// Plan implements remediation.ItemStage: gather what trailerplan.Plan
// decides from, tell the ledger when no look is out, and publish the look
// that is owed once it is admitted.
func (s *Stage) Plan(ctx context.Context, _ *remediation.Env, v *remediation.ItemView) (remediation.ItemResult, error) {
	var res remediation.ItemResult
	if v.Item == nil || v.Item.GetDeletionTimestamp() != nil {
		return res, nil
	}
	now := v.Now.Time
	in := trailerplan.Input{Now: now}
	var task schema.TrailerLookTask
	if wanted, ok := trailerplan.Wanted(v.Item); !ok {
		return res, nil
	} else if wanted {
		in.Wanted = true
		root, err := s.root(ctx, v.Item)
		if err != nil {
			return res, remediation.Transient(err)
		}
		task, in.Ready = trailerplan.Task(v.Item, root)
	}
	if in.Wanted && in.Ready {
		entry, has, err := s.record(ctx, pkgtrailers.Key(trailerplan.Kind(v.Item), string(v.Item.GetUID())))
		if err != nil {
			return res, remediation.Transient(err)
		}
		in.Entry, in.Has = entry, has
	}
	d := trailerplan.Plan(in)
	res.Due = d.Due
	key := remediation.ItemLedgerKey(v.Key)
	if d.Settled {
		res.Effects = append(res.Effects, remediation.DispatchAnswered{Durable: Durable, Ledger: key, Seq: math.MaxInt64})
	}
	if !d.Look {
		return res, nil
	}
	seq := now.Unix()
	if s.o.Dispatch != nil {
		if dec := s.o.Dispatch.Admit(Durable, key, seq); !dec.Admitted {
			s.o.Dispatch.Waiting(Durable, key, dec.Reason)
			res.Due = now.Add(max(dec.RetryAfter, time.Second))
			return res, nil
		}
	}
	subject, id, env, err := trailerplan.LookMessage(task, d.Epoch, now)
	if err != nil {
		return res, err
	}
	res.Effects = append(res.Effects, remediation.DispatchPublish{
		Publish: remediation.Publish{Subject: subject, MsgID: id, ExpectStream: events.StreamWorkCatalog, Envelope: env},
		Durable: Durable, Ledger: key, Seq: seq,
	})
	return res, nil
}

// root is the path of the root folder obj is kept under, "" while the
// folder is not there.
func (s *Stage) root(ctx context.Context, obj client.Object) (string, error) {
	name := trailerplan.RootFolder(obj)
	if name == "" {
		return "", nil
	}
	var rf catalogv1alpha1.RootFolder
	err := s.o.Reader.Get(ctx, client.ObjectKey{Namespace: obj.GetNamespace(), Name: name}, &rf)
	if apierrors.IsNotFound(err) {
		return "", nil
	}
	return rf.Spec.Path, err
}

// record is the item's record. One that cannot be read as an entry is an
// empty one, which is due: the agent decides it again and replaces it.
func (s *Stage) record(ctx context.Context, key string) (pkgtrailers.Entry, bool, error) {
	e, err := s.kv.Get(ctx, key)
	if errors.Is(err, events.ErrKeyNotFound) {
		return pkgtrailers.Entry{}, false, nil
	}
	if err != nil {
		return pkgtrailers.Entry{}, false, err
	}
	entry, _ := pkgtrailers.Decode(e.Value)
	return entry, true, nil
}

// Sources implements remediation.Watcher: the agent's answer wakes the
// item it names, so the look's slot is freed and the item's next look is
// timed from what the answer says.
func (s *Stage) Sources(ctrl.Manager) ([]remediation.Source, error) {
	src := recordsource.NewItems(s.o.Bus, events.BucketTrailers, func(item schema.ItemRef, _ []byte) []remediation.Key {
		k := remediation.KeyKind(item.Kind)
		if !applies(k) || item.Name == "" {
			return nil
		}
		return []remediation.Key{{Kind: k, Namespace: item.Namespace, Name: item.Name}}
	})
	return []remediation.Source{{Name: "S42/" + events.BucketTrailers, Raw: src}}, nil
}

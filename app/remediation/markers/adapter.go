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

package markers

import (
	"context"
	"encoding/json"
	"time"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/mediafile"
	catalogmarkers "github.com/mediactl/clustarr/app/catalog/markers"
	"github.com/mediactl/clustarr/app/catalog/segmentplan"
	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/records"
	"github.com/mediactl/clustarr/pkg/segments"
)

// Options configures the markers planner.
type Options struct{ Bus events.Bus }

// Adapter is the markers planner.
type Adapter struct {
	bus      events.Bus
	admin    events.StreamAdmin // nil when the bus reads no stream: no evidence, no republish
	records  *catalogmarkers.Records
	segments *segments.Store
}

// New is the markers planner over o.Bus's clustarr-markers and
// clustarr-segments buckets.
func New(o Options) *Adapter {
	admin, _ := o.Bus.(events.StreamAdmin)
	return &Adapter{bus: o.Bus, admin: admin, records: catalogmarkers.NewRecords(o.Bus), segments: segments.NewStore(o.Bus.KV(events.BucketSegments))}
}

// planAskTimeout is how long an ask for a file's segment analysis stands
// before the stream is read for its plan and its analysis task: the
// analysis backlog drains season by season, and while either is stored
// the ask is not lost.
const planAskTimeout = time.Hour

// Input is what Gather read.
type Input struct {
	catalogmarkers.Input
	Episode *catalogv1alpha1.Episode
	Read    bool
	// PlanStored is whether the stream holds the plan or the analysis
	// task of the file's standing segment ask, read once the ask is past
	// planAskTimeout; nil when not read.
	PlanStored *bool
}

// Name implements remediation.Planner.
func (*Adapter) Name() remediation.PlannerName { return remediation.PlannerMarkers }

// Applies: only movie and episode files have markers.
func (*Adapter) Applies(mf *catalogv1alpha1.MediaFile) bool {
	k := mf.Spec.MediaRef.Kind
	return k == commonv1.MediaKindMovie || k == commonv1.MediaKindEpisode
}

// Gather reads the file's segments record, and, when its markers or its
// analysis are due by the stored status, the query from the cache and its
// clustarr-markers record.
func (a *Adapter) Gather(ctx context.Context, env *remediation.Env, v *remediation.View) (Input, error) {
	in := Input{Read: true}
	uid := string(v.File.UID)
	rec, _, ok, err := a.segments.Get(ctx, uid)
	if err != nil {
		return in, remediation.Transient(err)
	}
	in.Segments, in.SegmentsOK = rec, ok
	due, _ := catalogmarkers.Due(v.File, v.Now.Time)
	if !due && !segmentplan.Due(v.File, v.Now.Time) {
		return in, nil
	}
	q, ep, err := query(ctx, env.Reader, v.File)
	if err != nil {
		return in, remediation.Transient(err)
	}
	in.Query, in.Episode = q, ep
	if err := a.gatherPlan(ctx, v, &in); err != nil {
		return in, remediation.Transient(err)
	}
	if !due || q.NotAsked != "" {
		return in, nil
	}
	if in.Record, in.RecordRev, in.RecordOK, err = a.records.Get(ctx, uid); err != nil {
		return in, remediation.Transient(err)
	}
	in.RecordRead = true
	if err := a.gatherTask(ctx, v, &in); err != nil {
		return in, remediation.Transient(err)
	}
	if env.Pacer != nil {
		// Reserve only when this pass would write a new request: an
		// incorporation or an outstanding request spends no slot (§4.7).
		dry := a.input(v, in, v.Prev)
		if d := catalogmarkers.Plan(dry); d.Request != nil {
			if at := env.Pacer.Reserve(records.PaceMarkers, uid); at.After(v.Now.Add(time.Second)) {
				in.PacedUntil = at.Add(mediafile.PacerJitter(uid))
			}
		}
	}
	return in, nil
}

// gatherTask reads whether the stream still holds the record's task, for a
// requested, unclaimed record and a deferral whose reset has come: the
// evidence a republish or a resume is owed on (catalogmarkers.Input.TaskStored).
func (a *Adapter) gatherTask(ctx context.Context, v *remediation.View, in *Input) error {
	rec := in.Record
	if a.admin == nil || !in.RecordOK || rec == nil {
		return nil
	}
	requested := rec.State == records.StateRequested && rec.ClaimedAt == nil
	reset := rec.State == records.StateDeferred && rec.DeferredUntil != nil && !v.Now.Time.Before(*rec.DeferredUntil)
	if !requested && !reset {
		return nil
	}
	subject, msgID, _, err := catalogmarkers.TaskMessage(*rec, v.Now.Time)
	if reset {
		subject, msgID, _, err = catalogmarkers.ResumeMessage(*rec, v.Now.Time)
	}
	if err != nil {
		return err
	}
	in.TaskStored, err = remediation.TaskStored(ctx, a.admin, events.StreamWorkMarkers, subject, msgID)
	return err
}

// gatherPlan reads, for a file whose segment analysis is due with an ask
// standing for its probe past planAskTimeout, whether the stream holds its
// plan or its analysis task.
func (a *Adapter) gatherPlan(ctx context.Context, v *remediation.View, in *Input) error {
	if a.admin == nil || !segmentplan.Due(v.File, v.Now.Time) {
		return nil
	}
	ask := standingAsk(v.Prev)
	if ask == nil || v.Now.Time.Before(ask.At.Add(planAskTimeout)) {
		return nil
	}
	if v.File.Spec.MediaRef.Kind != commonv1.MediaKindMovie && in.Episode == nil {
		return nil
	}
	key := segmentplan.Key(v.File, in.Episode)
	// The plan the ask published carries the ask's own Msg-Id -- its
	// season's five-minute bucket of the ask's time, or the file's probe and
	// analyzer version -- so a plan the stream gave up on is read in the dead
	// letters, and held: never published again every hour for good.
	_, msgID, _, _, err := segmentplan.PlanMessage(v.File, in.Episode, ask.At.Time)
	if err != nil {
		return err
	}
	held, ok, err := remediation.TaskHeld(ctx, a.admin, events.StreamWorkMarkers, events.WorkSegmentsPlanSubject(key), msgID)
	if err != nil || !ok {
		return err
	}
	if !held {
		stored, err := a.admin.Subjects(ctx, events.StreamWorkMarkers, events.WorkSegmentsAnalyzeSubject(key))
		if err != nil {
			return err
		}
		held = len(stored) > 0
	}
	in.PlanStored = new(held)
	return nil
}

// standingAsk is s's segment ask for its own probe and the analyzer's
// version, nil when none stands.
func standingAsk(s *catalogv1alpha1.MediaFileStatus) *catalogv1alpha1.SegmentPlanAsk {
	if s == nil || s.Markers == nil || s.Markers.PlanAsk == nil {
		return nil
	}
	if ask := s.Markers.PlanAsk; ask.ForProbeHash == s.ProbeHash && ask.Version == segments.AnalyzerVersion {
		return ask
	}
	return nil
}

// input is the pure planner's input from what Gather read and the status s
// the pass plans over.
func (a *Adapter) input(v *remediation.View, in Input, s *catalogv1alpha1.MediaFileStatus) catalogmarkers.Input {
	pin := in.Input
	pin.Kind, pin.Now, pin.Prev = v.File.Spec.MediaRef.Kind, v.Now.Time, v.Prev.Markers
	pin.File = schema.Ref{Namespace: v.File.Namespace, Name: v.File.Name, UID: string(v.File.UID)}
	pin.ProbeHash, pin.Probed = s.ProbeHash, s.MediaInfo != nil
	if pin.SegmentsOK && pin.Segments.ProbeHash != s.ProbeHash && s.SameBytes(pin.Segments.ProbeHash) {
		// Analysed under a path the file was renamed or moved from: the
		// same bytes, so the segments record is read as theirs, where a
		// record of another hash is another file's and contributes
		// nothing. The worker writes it under the new hash when it next
		// analyses the season.
		pin.Segments.ProbeHash = s.ProbeHash
	}
	if s.MediaInfo != nil {
		pin.DurationMs, pin.Chapters = s.MediaInfo.RuntimeMillis, s.MediaInfo.ChapterList
	}
	return pin
}

// Plan is catalogmarkers.Plan over the draft's probe, its request,
// republish and a deferral's resume turned into effects (the record write,
// then the task), and the segment plan published when analysis is due.
func (a *Adapter) Plan(v *remediation.View, in Input, out *catalogv1alpha1.MediaFileStatus) (remediation.Result, error) {
	var res remediation.Result
	if !in.Read {
		return res, nil
	}
	pin := a.input(v, in, v.Draft)
	d := catalogmarkers.Plan(pin)
	out.Markers = d.Markers.DeepCopy()
	res.Due, res.Again, res.Unpaced = d.Due, d.Again, d.Unpaced
	for _, n := range d.Notes {
		res.Records = append(res.Records, remediation.RecordNote{State: n.State, TimedOut: n.TimedOut})
	}
	if d.Request != nil {
		value, err := json.Marshal(d.Request)
		if err != nil {
			return res, err
		}
		res.Effects = append(res.Effects, remediation.RecordWrite{
			Bucket: events.BucketMarkers, Key: events.RecordKey(pin.File.UID),
			Revision: in.RecordRev, Value: value, Remediation: "markers", Lane: "none", Pace: records.PaceMarkers,
		})
	}
	for _, rec := range []*schema.MarkersRecord{d.Request, d.Republish} {
		if rec == nil {
			continue
		}
		subject, id, env, err := catalogmarkers.TaskMessage(*rec, v.Now.Time)
		if err != nil {
			return res, err
		}
		// The request's task is its paced record's (Pace above); a
		// republish is not paced.
		res.Effects = append(res.Effects, remediation.Publish{Subject: subject, MsgID: id, ExpectStream: events.StreamWorkMarkers, Envelope: env, Paced: rec == d.Request})
	}
	if d.Resume != nil {
		// A deferral's reset: the worker deferred and acked; the loop
		// republishes (ADR-0019 §5.6).
		subject, id, env, err := catalogmarkers.ResumeMessage(*d.Resume, v.Now.Time)
		if err != nil {
			return res, err
		}
		res.Effects = append(res.Effects, remediation.Publish{Subject: subject, MsgID: id, ExpectStream: events.StreamWorkMarkers, Envelope: env})
	}
	planned := v.File.DeepCopy()
	planned.Status = *out
	analysable := v.File.Spec.MediaRef.Kind == commonv1.MediaKindMovie || in.Episode != nil
	if at := segmentplan.DueAt(planned, v.Now.Time); !at.IsZero() && (res.Due.IsZero() || at.Before(res.Due)) {
		// A failed analysis is asked again a day on: the pass is owed
		// then, or the ask waits for whatever wakes the file next. A file
		// not due yet reads no episode (Gather), so the kind alone decides.
		res.Due = at
	}
	if segmentplan.Due(planned, v.Now.Time) && analysable {
		// The ask is on record (status.markers.planAsk): published once for
		// this probe and analyzer version, and again only once the ask is
		// past its timeout and the stream holds neither its plan nor its
		// analysis task -- a pass at rest publishes nothing (the
		// architect's ruling on set 16b's start).
		now := v.Now.Time
		ask := standingAsk(out)
		var due time.Time
		switch {
		case ask != nil && now.Before(ask.At.Add(planAskTimeout)):
			due = ask.At.Add(planAskTimeout)
		case ask != nil && (in.PlanStored == nil || *in.PlanStored):
			// Past its timeout, and not lost (or not read): looked at
			// again a timeout on, counted from the ask.
			due = ask.At.Add((now.Sub(ask.At.Time)/planAskTimeout + 1) * planAskTimeout)
		default:
			subject, id, env, at, err := segmentplan.PlanMessage(planned, in.Episode, now)
			if err != nil {
				return res, err
			}
			res.Effects = append(res.Effects, remediation.Publish{Subject: subject, MsgID: id, Envelope: env, At: at})
			if out.Markers == nil {
				out.Markers = &catalogv1alpha1.FileMarkers{}
			}
			out.Markers.PlanAsk = &catalogv1alpha1.SegmentPlanAsk{At: v.Now, ForProbeHash: out.ProbeHash, Version: segments.AnalyzerVersion}
			due = now.Add(planAskTimeout)
		}
		if res.Due.IsZero() || due.Before(res.Due) {
			res.Due = due
		}
	}
	return res, nil
}

// Copy is markers' row of §3.5's table.
func (*Adapter) Copy(from, into *catalogv1alpha1.MediaFileStatus) {
	into.Markers = from.Markers.DeepCopy()
}

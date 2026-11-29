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

package mediafile

import (
	"fmt"
	"hash/fnv"
	"io/fs"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	clustarrevents "github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/mediainfo"
	"github.com/mediactl/clustarr/pkg/probestore"
)

// fileMissingRetry is how soon a file the stat did not find is looked at again.
const fileMissingRetry = time.Minute

// swapStatRetry is how soon a swap whose output the stat does not show yet
// is looked at again, and swapStatGrace how long after the worker finished
// a stat of the source's own bytes is read as this node's stale view
// rather than as a swap that never landed (swapUnseen).
const (
	swapStatRetry = 15 * time.Second
	swapStatGrace = 5 * time.Minute
)

// swapUnseen reports whether the stat of a Swapping transcode's target
// still shows the bytes the swap replaced -- the source's planned probe
// hash, so its path, size and mtime -- within swapStatGrace of the worker
// finishing. The manager's node stats /data through its own NFS client,
// whose cached attributes (up to a minute) can outlive a rename another
// node's transcode pod made: the stat then matched the probe record
// already held for the old bytes, which was incorporated as the swap's
// probe with this pass's time, and the swap was refused for the old file's
// tag (talos, 2026-11-03: 36 files, among them every 10-bit remux encoded
// in place that the manager had stat'd within the minute before its swap).
// Past the grace the stat is believed, and a swap that never landed fails
// as before.
func swapUnseen(swap *catalogv1alpha1.TranscodeState, ps probeState, now time.Time) bool {
	return swap.ProbeHash != "" && ps.Hash == swap.ProbeHash &&
		swap.FinishedAt != nil && now.Sub(swap.FinishedAt.Time) < swapStatGrace
}

// ProbeInput is what PlanProbe decides from: everything the probe adapter's
// Gather read. It holds no client.
type ProbeInput struct {
	File    *catalogv1alpha1.MediaFile
	Prev    *catalogv1alpha1.MediaFileStatus
	Path    string      // spec.path, or a transcode swap's target (SwapTarget)
	Info    fs.FileInfo // Path's stat; nil when Missing
	Missing error       // the stat found nothing at Path
	// Swap is the file's Swapping transcode block whose output's probe is
	// not incorporated yet (loop spec §5.9 "The swap"); SwapTag is the tag
	// it was dispatched under, transcodeplan.Tag(Profile, ProfileHash).
	Swap    *catalogv1alpha1.TranscodeState
	SwapTag string
	// GraftSwapping is a file whose graft swapped it and whose grafted bytes
	// are not probed yet (status.graft Swapping): their probe is asked as a
	// swap's is. GraftInFlight is a file a graft is rewriting or has
	// rewritten (status.graft Queued, Running or Swapping): a probe
	// incorporated then hands the main apply the takeover, which it applies
	// once the graft planner sets status.graftTag (loop spec §3.10).
	GraftSwapping bool
	GraftInFlight bool
	Record        probestore.Current
	Read          bool      // Record was read
	PacedUntil    time.Time // a low-lane request waits for this pacer slot
	Version       int32     // the wanted probe version; 0 is mediainfo.ProbeVersion
	Now           metav1.Time
	// TaskStored is whether the stream still holds a requested record's
	// task, read while the request is pending; nil when not read. The
	// task is published again only on evidence it is lost (false).
	TaskStored *bool
}

// Takeover is the spec this pass's incorporation hands catalog.
type Takeover struct {
	Path      string
	SizeBytes int64
	ModTime   metav1.Time
	Swap      bool
}

// ProbeEvent is one Event PlanProbe asks for on the MediaFile.
type ProbeEvent struct{ Type, Reason, Note string }

// ProbeOutcome is what PlanProbe decided beyond out.
type ProbeOutcome struct {
	Takeover  *Takeover
	Request   *probestore.Want    // write this request and publish its task, after the apply
	Republish *schema.ProbeRecord // publish this outstanding request again under its Msg-Id
	Due       time.Time
	Again     bool
	Unpaced   bool
	Records   []string // record states incorporated
	Events    []ProbeEvent
}

func (in ProbeInput) version() int32 {
	if in.Version == 0 {
		return mediainfo.ProbeVersion
	}
	return in.Version
}

// NeedsProbeRecord reports whether in's file needs its probe record read
// (the probe is due, or a swap or graft waits) and whether a new
// request for it would ride the low lane, the one the pacer meters.
func NeedsProbeRecord(in ProbeInput) (need, low bool) {
	if in.Missing != nil || in.Info == nil {
		return false, false
	}
	ps := evaluateProbe(in.Path, in.Info.Size(), in.Info.ModTime(), in.Prev.ProbeHash)
	swapOrKept := in.Swap != nil || in.GraftSwapping
	switch {
	case pathOnly(in.File, ps, swapOrKept):
		return false, false
	case swapOrKept || probeDue(in.Prev.ProbeHash, in.Prev.ProbeVersion, ps, in.version()):
		return true, probeLane(in.File, ps, swapOrKept) == clustarrevents.PriorityLow && reprobeNonce(in.File, in.Prev) == ""
	case reprobeNonce(in.File, in.Prev) != "":
		return true, false
	}
	return false, false
}

// reprobeNonce is the file's pending catalog.clustarr.io/reprobe nonce: ""
// when it carries none or status.handledNonces.reprobe records it.
func reprobeNonce(mf *catalogv1alpha1.MediaFile, prev *catalogv1alpha1.MediaFileStatus) string {
	v := mf.Annotations[catalogv1alpha1.AnnotationReprobe]
	if v == "" {
		return ""
	}
	var handled string
	if prev != nil && prev.HandledNonces != nil {
		handled = prev.HandledNonces.Reprobe
	}
	if catalogv1alpha1.HandledNonce(v) == handled {
		return ""
	}
	return v
}

// answersReprobe reports whether rec was asked for after the probe status
// holds, so it can answer a reprobe nonce: the answer already in the record
// when the nonce arrived describes what status already says.
func answersReprobe(rec probestore.Current, prev *catalogv1alpha1.MediaFileStatus) bool {
	return rec.OK && (prev.ProbedAt == nil || rec.Record.RequestedAt.After(prev.ProbedAt.Time))
}

// SetReprobeNonce sets status.handledNonces.reprobe alone, beside the
// other planners' leaves, on a copy of st's HandledNonces.
func SetReprobeNonce(st *catalogv1alpha1.MediaFileStatus, v string) {
	if st.HandledNonces == nil {
		if v == "" {
			return
		}
		st.HandledNonces = &catalogv1alpha1.HandledNonces{}
	} else {
		cp := *st.HandledNonces
		st.HandledNonces = &cp
	}
	st.HandledNonces.Reprobe = v
	if *st.HandledNonces == (catalogv1alpha1.HandledNonces{}) {
		st.HandledNonces = nil
	}
}

// PacerJitter spreads a paced key's pass over five seconds, from its key.
func PacerJitter(key string) time.Duration {
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	return time.Duration(h.Sum32()%5000) * time.Millisecond
}

// PlanProbe is the MediaFile reconciler's probe path (split §6.5.3, plan
// W4.13) as a pure planner: it writes only the probe's fields of out (out
// starts as a copy of the draft) and returns the request, the takeover, the
// timer and the Events. The request is an effect: the status says
// ProbePending first (loop spec §3.8).
func PlanProbe(in ProbeInput, out *catalogv1alpha1.MediaFileStatus) ProbeOutcome {
	var o ProbeOutcome
	mf, now := in.File, in.Now
	transcoded := mf.Spec.Original != nil && !*mf.Spec.Original
	if in.Missing != nil {
		k8s.MarkFalse(mf, &out.Conditions, catalogv1alpha1.MediaFileConditionReady, "FileMissing", "stat %s: %s", in.Path, in.Missing)
		o.Due = now.Add(fileMissingRetry)
		return o
	}
	if ready := k8s.FindCondition(out.Conditions, catalogv1alpha1.MediaFileConditionReady); ready != nil &&
		ready.Status == metav1.ConditionFalse && ready.Reason == "FileMissing" && in.Prev.ProbeHash != "" {
		k8s.MarkTrue(mf, &out.Conditions, catalogv1alpha1.MediaFileConditionReady, "Ready", "file present and probed")
	}
	ps := evaluateProbe(in.Path, in.Info.Size(), in.Info.ModTime(), in.Prev.ProbeHash)
	swapOrKept := in.Swap != nil || in.GraftSwapping
	if in.Swap != nil && swapUnseen(in.Swap, ps, now.Time) {
		o.Due = now.Add(swapStatRetry)
		return o
	}
	nonce := reprobeNonce(mf, in.Prev)
	if nonce != "" && !catalogv1alpha1.ValidNonce(nonce) {
		SetReprobeNonce(out, catalogv1alpha1.HandledNonce(nonce))
		o.Events = append(o.Events, ProbeEvent{Type: "Warning", Reason: "InvalidAnnotation", Note: catalogv1alpha1.AnnotationReprobe + " is not a valid nonce; ignored"})
		nonce = ""
	}
	switch {
	case pathOnly(mf, ps, swapOrKept):
		// The bytes status.mediaInfo describes, under a new name: record the
		// new hash and the container the name says, and probe nothing. The
		// hash they had is kept beside it, so what the later planners, the
		// segments record and the fingerprint cache hold under it is still
		// read as this file's (MediaFileStatus.SameBytes).
		out.FormerProbeHashes = catalogv1alpha1.WithFormerProbeHash(in.Prev.FormerProbeHashes, in.Prev.ProbeHash, ps.Hash)
		out.ProbeHash = ps.Hash
		out.MediaInfo = mediainfo.AtPath(in.Prev.MediaInfo, in.Path)
		out.ProbedAt = &now
		o.Again = in.Prev.ProbeVersion < in.version()
	case swapOrKept || nonce != "" || probeDue(in.Prev.ProbeHash, in.Prev.ProbeVersion, ps, in.version()):
		want := probestore.Want{
			MediaFile: schema.Ref{Namespace: mf.Namespace, Name: mf.Name, UID: string(mf.UID)},
			Path:      in.Path, ProbeHash: ps.Hash, ProbeVersion: in.version(), Lane: probeLane(mf, ps, swapOrKept),
		}
		if nonce != "" {
			want.Lane = clustarrevents.PriorityHigh
		}
		j := judgeProbe(in.Record.Record, in.Record.OK, want, in.Prev.ProbeHash, now.Time)
		if nonce != "" && !answersReprobe(in.Record, in.Prev) {
			// A reprobe nonce wants these bytes probed again: the record's
			// answer is the one status already holds.
			j = judgement{verdict: verdictRequest, lane: want.Lane, requeueAt: now.Add(requestTimeout(want.Lane))}
		}
		switch j.verdict {
		case verdictIncorporate:
			incorporateProbe(&o, in, ps, out, in.Record.Record.MediaInfo, in.Record.Record.ProbeVersion, transcoded)
			o.Due, o.Unpaced = earliest(o.Due, j.requeueAt), true
			o.Records = append(o.Records, in.Record.Record.State)
			if nonce != "" {
				SetReprobeNonce(out, nonce)
			}
		case verdictWait:
			o.Due = j.requeueAt
		case verdictFailed, verdictGiveUp:
			k8s.MarkFalse(mf, &out.Conditions, catalogv1alpha1.MediaFileConditionProbed, "ProbeFailed", "%s", j.failure)
			k8s.MarkFalse(mf, &out.Conditions, catalogv1alpha1.MediaFileConditionReady, "ProbeFailed", "probe failed: %s", j.failure)
			o.Due, o.Unpaced = j.requeueAt, true
			o.Records = append(o.Records, in.Record.Record.State)
			if nonce != "" && j.verdict == verdictGiveUp {
				SetReprobeNonce(out, nonce)
			}
		case verdictRequest:
			want.Lane = j.lane
			if want.Lane == clustarrevents.PriorityLow && in.PacedUntil.After(now.Time) {
				o.Due = in.PacedUntil
				break
			}
			o.Request, o.Due = &want, j.requeueAt
			if !versionOnly(mf, ps, swapOrKept) {
				markProbePending(mf, out, now.Time, laneName(j.lane))
			}
			o.Unpaced = in.Prev.ProbeHash == ""
		case verdictPending:
			// Published again only on evidence the task is lost: the
			// stream holds it no more (TaskStored), never on every pass.
			if j.republish && in.TaskStored != nil && !*in.TaskStored {
				rec := in.Record.Record
				o.Republish = &rec
			}
			o.Due = j.requeueAt
			if p := k8s.FindCondition(in.Prev.Conditions, catalogv1alpha1.MediaFileConditionProbed); !versionOnly(mf, ps, swapOrKept) &&
				(p == nil || p.Reason != catalogv1alpha1.MediaFileReasonProbePending) {
				markProbePending(mf, out, in.Record.Record.RequestedAt, in.Record.Record.Lane)
			}
		}
	}
	o.Due = earliest(o.Due, recheckAt(out, now.Time))
	return o
}

// recheckAt is when a file is looked at again with nothing else due: the
// next whole RecheckInterval from when s -- the status this pass leaves, so
// a pass that takes in a probe counts from it -- was probed, so every pass
// of a settled file names the same moment (now plus a day moved with every
// pass: the file time test, 2026-11-29); a day on for a file never probed.
func recheckAt(s *catalogv1alpha1.MediaFileStatus, now time.Time) time.Time {
	if s == nil || s.ProbedAt == nil || s.ProbedAt.IsZero() || now.Before(s.ProbedAt.Time) {
		return now.Add(RecheckInterval)
	}
	from := s.ProbedAt.Time
	return from.Add((now.Sub(from)/RecheckInterval + 1) * RecheckInterval)
}

// incorporateProbe folds mi -- a summary of in.Path's current bytes by probe
// version version -- into out: W4.13's incorporate without its apply, which
// the loop's main-resource apply makes from o.Takeover (loop spec §3.10).
// A swap's output is taken over (spec.path, size, mtime and spec.original)
// only when its probe carries the tag the swap was dispatched under: a file
// carrying another is recorded as probed but taken over by nothing, and the
// transcode planner fails the swap (transcodeplan.SwapIncorporated). This
// planner never writes status.transcode (§3.5: it is the transcode
// planner's).
func incorporateProbe(o *ProbeOutcome, in ProbeInput, ps probeState, out *catalogv1alpha1.MediaFileStatus,
	mi *commonv1.MediaInfo, version int32, transcoded bool,
) {
	mf, now := in.File, in.Now
	swapped := in.Swap != nil && mi != nil && mi.TranscodeProfile == in.SwapTag
	original := (mf.Spec.Original == nil || *mf.Spec.Original) && !swapped
	// An audio graft rewrites the file in place (anime dual-audio spec §7.2):
	// not a transcode -- spec.original stays -- but its bytes are new, and
	// this summary is of them. The graft planner, which owns
	// status.graftTag, sets it in the pass the grafted bytes' probe lands;
	// the takeover is handed over here, and the main apply takes it once the
	// final draft carries the tag (§3.10).
	if !original || out.GraftTag != "" || in.GraftInFlight {
		o.Takeover = &Takeover{Path: in.Path, SizeBytes: ps.SizeBytes, ModTime: ps.ModTime, Swap: swapped}
	}
	k8s.MarkTrue(mf, &out.Conditions, catalogv1alpha1.MediaFileConditionProbed, "Probed", "probed at %s", now.UTC().Format(time.RFC3339))
	k8s.MarkTrue(mf, &out.Conditions, catalogv1alpha1.MediaFileConditionReady, "Ready", "file present and probed")
	if ps.Hash != in.Prev.ProbeHash {
		// Other bytes: no earlier hash names them.
		out.FormerProbeHashes = nil
	}
	out.ProbeHash, out.ProbedAt, out.ProbeVersion, out.MediaInfo = ps.Hash, &now, version, mi
	o.Events = append(o.Events, ProbeEvent{Type: "Normal", Reason: "Probed", Note: "probed " + mf.Spec.Path})
	if in.Swap == nil && !in.GraftInFlight && transcoded && bytesChanged(mf, ps) && in.Prev.ProbeHash != "" {
		// The bytes of a file catalog already took over changed with no
		// transcode to explain them: the transcode planner drops the verdict
		// the old bytes earned (transcodeplan.Plan's Succeeded row).
		o.Events = append(o.Events, ProbeEvent{Type: "Warning", Reason: "TranscodedFileChanged", Note: fmt.Sprintf(
			"the transcoded file at %s changed on disk with no transcode to explain it; re-probed, compliance cleared", mf.Spec.Path)})
	}
}

func markProbePending(mf *catalogv1alpha1.MediaFile, out *catalogv1alpha1.MediaFileStatus, at time.Time, lane string) {
	msg := fmt.Sprintf("probe requested %s (%s)", at.UTC().Format(time.RFC3339), lane)
	k8s.MarkFalse(mf, &out.Conditions, catalogv1alpha1.MediaFileConditionProbed, catalogv1alpha1.MediaFileReasonProbePending, "%s", msg)
	k8s.MarkFalse(mf, &out.Conditions, catalogv1alpha1.MediaFileConditionReady, catalogv1alpha1.MediaFileReasonProbePending, "%s", msg)
}

func laneName(p clustarrevents.Priority) string {
	if p == clustarrevents.PriorityLow {
		return "low"
	}
	return "high"
}

func earliest(a, b time.Time) time.Time {
	switch {
	case a.IsZero():
		return b
	case b.IsZero() || a.Before(b):
		return a
	}
	return b
}

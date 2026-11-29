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

package segmentplan

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"sort"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/series"
	"github.com/mediactl/clustarr/app/remediation/mfindex"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/version"
)

// planDelay holds a season's plan so a season being imported is planned
// once, after its episodes are probed.
const planDelay = 5 * time.Minute

// PublishPlan asks for mf's analysis: its season's (ep non-nil), held to the
// end of the current 5-minute bucket and deduplicated within it, or its own
// as a movie, at once. It publishes PlanMessage.
func PublishPlan(ctx context.Context, bus events.Publisher, mf *catalogv1alpha1.MediaFile, ep *catalogv1alpha1.Episode, now time.Time) error {
	subject, id, env, at, err := PlanMessage(mf, ep, now)
	if err != nil {
		return err
	}
	opts := []events.PublishOption{events.WithMsgID(id)}
	if !at.IsZero() {
		opts = append(opts, events.WithScheduleAt(at))
	}
	if _, err := bus.Publish(ctx, subject, env, opts...); err != nil {
		return fmt.Errorf("segmenting: publish %s: %w", env.Key, err)
	}
	return nil
}

func seasonKey(ns, series string, season int32) string {
	return fmt.Sprintf("%s/%s-s%02d", ns, series, season)
}

func publish(ctx context.Context, bus events.Publisher, subject, typ, key, id string, now time.Time, p schema.Payload, opts ...events.PublishOption) error {
	env, err := envelope(typ, key, id, now, p)
	if err != nil {
		return err
	}
	if _, err := bus.Publish(ctx, subject, env, append(opts, events.WithMsgID(id))...); err != nil {
		return fmt.Errorf("segmenting: publish %s: %w", key, err)
	}
	return nil
}

func envelope(typ, key, id string, now time.Time, p schema.Payload) (*events.Envelope, error) {
	name, data, err := schema.Encode(p)
	if err != nil {
		return nil, err
	}
	return &events.Envelope{ID: id, Type: typ, Schema: name, Source: "catalog@" + version.String(), Key: key, Time: now, Data: data}, nil
}

// Planner is the catalog-segments-plan durable's handler: it turns a plan
// into one AnalyzeTask. It reads through the controller manager's cache,
// whose field indexes find a season's episodes and their files.
type Planner struct {
	Reader client.Reader
	Bus    events.Publisher
	Clock  func() time.Time
}

// Handle implements events.Handler.
func (p *Planner) Handle(ctx context.Context, m events.Message) error {
	env := m.Envelope()
	var task schema.SegmentsPlanTask
	if err := schema.Decode(env.Schema, env.Data, &task); err != nil {
		return events.Discard("undecodable plan", err)
	}
	now := time.Now()
	if p.Clock != nil {
		now = p.Clock()
	}
	var files []*catalogv1alpha1.MediaFile
	kind, key, anime := "movie", task.Namespace+"/"+task.Movie, false
	if task.Movie != "" {
		var mf catalogv1alpha1.MediaFile
		if err := p.Reader.Get(ctx, client.ObjectKey{Namespace: task.Namespace, Name: task.Movie}, &mf); err != nil {
			return client.IgnoreNotFound(err)
		}
		files = []*catalogv1alpha1.MediaFile{&mf}
	} else {
		kind, key = "episode", seasonKey(task.Namespace, task.Series, task.Season)
		var err error
		if files, anime, err = p.season(ctx, task); err != nil {
			return err
		}
	}
	// The plan's publish time is when the loop asked: each file's record
	// carries it (schema.AnalyzeTask.RequestedAt).
	out := schema.AnalyzeTask{Namespace: task.Namespace, Key: key, Kind: kind, RequestedAt: env.Time.UTC()}
	due := sha256.New()
	for _, mf := range files {
		if !analyzable(mf) {
			continue
		}
		f := schema.AnalyzeFile{
			MediaFile: mf.Name, UID: string(mf.UID), Path: mf.Spec.Path, ProbeHash: mf.Status.ProbeHash,
			FormerProbeHashes: slices.Clone(mf.Status.FormerProbeHashes),
			DurationMs:        mf.Status.MediaInfo.RuntimeMillis, Chapters: mf.Status.MediaInfo.ChapterList,
			Due: Due(mf, now), Anime: anime,
		}
		if f.Due {
			due.Write([]byte(f.ProbeHash))
		}
		out.Files = append(out.Files, f)
	}
	if !anyDue(out.Files) {
		return nil
	}
	id := "segments-analyze-" + key + "-" + hex.EncodeToString(due.Sum(nil))[:16]
	return publish(ctx, p.Bus, events.WorkSegmentsAnalyzeSubject(key), "catalog.AnalyzeTask", key, id, now, out)
}

// season is the season's files in episode order, each once, and whether the
// series is anime.
func (p *Planner) season(ctx context.Context, task schema.SegmentsPlanTask) ([]*catalogv1alpha1.MediaFile, bool, error) {
	var sr catalogv1alpha1.Series
	if err := p.Reader.Get(ctx, client.ObjectKey{Namespace: task.Namespace, Name: task.Series}, &sr); err != nil {
		return nil, false, client.IgnoreNotFound(err)
	}
	var eps catalogv1alpha1.EpisodeList
	if err := p.Reader.List(ctx, &eps, client.InNamespace(task.Namespace),
		client.MatchingFields{series.EpisodeBySeriesRefIndex: task.Series}); err != nil {
		return nil, false, fmt.Errorf("segmenting: episodes of %s: %w", task.Series, err)
	}
	sort.Slice(eps.Items, func(i, j int) bool { return eps.Items[i].Spec.EpisodeNumber < eps.Items[j].Spec.EpisodeNumber })
	var out []*catalogv1alpha1.MediaFile
	seen := map[string]bool{}
	for _, ep := range eps.Items {
		if ep.Spec.SeasonNumber != task.Season {
			continue
		}
		var mfs catalogv1alpha1.MediaFileList
		if err := p.Reader.List(ctx, &mfs, client.InNamespace(task.Namespace),
			client.MatchingFields{mfindex.Item: mfindex.ItemKey(commonv1.MediaKindEpisode, ep.Name)}); err != nil {
			return nil, false, fmt.Errorf("segmenting: files of %s: %w", ep.Name, err)
		}
		for i := range mfs.Items {
			if mf := &mfs.Items[i]; !seen[mf.Name] {
				seen[mf.Name] = true
				out = append(out, mf)
			}
		}
	}
	return out, sr.Spec.SeriesType == catalogv1alpha1.SeriesTypeAnime, nil
}

// analyzable is a probed file whose file the reconciler has not found
// missing.
func analyzable(mf *catalogv1alpha1.MediaFile) bool {
	if mf.Status.MediaInfo == nil || mf.Status.ProbeHash == "" || mf.Status.MediaInfo.RuntimeMillis <= 0 {
		return false
	}
	c := meta.FindStatusCondition(mf.Status.Conditions, catalogv1alpha1.MediaFileConditionReady)
	return c == nil || c.Reason != "FileMissing"
}

func anyDue(files []schema.AnalyzeFile) bool {
	for _, f := range files {
		if f.Due {
			return true
		}
	}
	return false
}

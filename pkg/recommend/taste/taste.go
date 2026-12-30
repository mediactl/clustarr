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

// Package taste weighs what a person watched (the recommender design,
// 2026-12-16, §4): a weight on Plex's 0 to 10 and a confidence from each
// entry of their signals, their own scale, the two clocks of age, the class
// each title falls in, its role in §5.1, the trend lift and the habits. It
// is pure: the trend needs the pool a title is in, so the caller (package
// profile) works the weights out, forms the pools, then lifts and settles.
//
// Every number is a default of the design and is named here; TasteVersion is
// raised when one changes.
package taste

import (
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
)

// TasteVersion names the table below. Raise it when a number changes: the
// journal records it with each turn.
const TasteVersion = "2026-12-30.1"

// §4.2's table.
const (
	WeightPlays3      = 9.0
	ConfPlays3        = 0.8
	WeightPlays2      = 8.2
	ConfPlays2        = 0.8
	WeightFinishedOne = 7.0
	ConfFinishedOne   = 0.4
	// A title on their watchlist, never touched, weighs as a film finished
	// once: it says what they would like to see, which is a little.
	WeightWanted = WeightFinishedOne
	ConfWanted   = ConfFinishedOne

	// A film stopped between StopLow and StopHigh (thousandths) and not
	// resumed in StopQuiet is a drop.
	StopLow    = 100
	StopHigh   = 700
	StopQuiet  = 14 * 24 * time.Hour
	WeightStop = 4.6
	// A film left part way says little: the evening ended, someone else
	// was watching, it was finished elsewhere. It was trusted more than a
	// film finished (0.5 against 0.4), and on talos, 2026-12-29, two
	// children's films stopped half way put the one the person finished at
	// the bottom of everything.
	ConfStop = 0.2
	// A title marked as watched and never played here was watched
	// somewhere and thought worth marking: for it, a little (owner,
	// 2026-12-16: "Make marked-as-watched count"). It weighed nothing, which
	// left 61 of one person's 117 titles out of their taste.
	WeightMarked = 6.8
	ConfMarked   = 0.25

	WeightSeasons3  = 8.8 // every held episode of SeasonsWide or more seasons
	SeasonsWide     = 3
	WeightThrough   = 8.0 // WatchedThrough or more of the held episodes
	ConfThrough     = 0.7
	WatchedThrough  = 0.8
	BusySeasonDays  = 7
	BusySeasonLift  = 0.6
	WeightRecent    = 7.2 // played inside RecentDays, unfinished: provisional
	ConfRecent      = 0.3
	RecentDays      = 30
	WeightSampled   = 4.4 // 1 to SampledEpisodes episodes, then none for RecentDays
	ConfSampled     = 0.25
	SampledEpisodes = 3

	// A watch of a rated title again adds this to the rating's weight.
	RewatchLift = 0.4
)

// §4.2's trend lift.
const (
	// TrendSum is the likeness sum that makes a trend of 1.
	TrendSum = 1.5
	// LiftWeight and LiftConfidence are what a full trend adds.
	LiftWeight     = 1.2
	LiftConfidence = 0.4
)

// §4.3.
const (
	DefaultCentre = 6.0
	DefaultSpread = 2.0
	// ScalePrior is how many ratings of the default a person starts with.
	ScalePrior = 5
	MinSpread  = 1.0
)

// §4.4's two clocks.
const (
	LastingHalfLife = 2 * 365 * 24 * time.Hour
	LastingFloor    = 0.4
	// LastingFloorLoved is the floor of a title rated well above the
	// person's centre.
	LastingFloorLoved = 0.7
	MoodHalfLife      = 45 * 24 * time.Hour
)

// §4.5's classes, by lasting pull.
const (
	PullLoved    = 2.4
	PullLiked    = 1.2
	PullWatched  = 0.4
	PullDisliked = -1.2
)

// §5.1.
const (
	// SeedWeight and SeedConfidence are the bar of an unrated seed.
	SeedWeight     = 8.0
	SeedConfidence = 0.6
	// Stars are Plex's rating units a star: four stars is 8.
	SeedRating = 8 // four stars
	EdgeRating = 6 // three stars
	// A seed counts for its pull over SeedShareOver; an edge for EdgeShare.
	SeedShareOver = 4.0
	EdgeShare     = 0.2
	// MinSeedShare and MaxSeedShare bound a seed's share.
	MinSeedShare = 0.1
	MaxSeedShare = 1.5
	// DropStrength is how much of a dislike's strength a drop has.
	DropStrength = 0.5
	// MinStrength is the least a rated dislike pushes down.
	MinStrength = 0.5
)

// Scale is one person's own way of rating (§4.3).
type Scale struct {
	Centre float64 `json:"centre"`
	Spread float64 `json:"spread"`
	// Count is how many ratings it was worked out from.
	Count int `json:"count"`
}

// NewScale works a scale out from ratings, Plex's 0 to 10.
func NewScale(ratings []int32) Scale {
	n := len(ratings)
	var sum float64
	for _, r := range ratings {
		sum += float64(r)
	}
	centre := (sum + ScalePrior*DefaultCentre) / float64(n+ScalePrior)
	var sd float64
	if n > 1 {
		mean := sum / float64(n)
		var ss float64
		for _, r := range ratings {
			d := float64(r) - mean
			ss += d * d
		}
		sd = math.Sqrt(ss / float64(n))
	}
	spread := (float64(n)*sd + ScalePrior*DefaultSpread) / float64(n+ScalePrior)
	return Scale{Centre: centre, Spread: math.Max(spread, MinSpread), Count: n}
}

// Weight is a rating on the person's own scale: 6 + 2 x (rating - centre) /
// spread. With no ratings of their own a rating is its own weight.
func (s Scale) Weight(rating int32) float64 {
	spread := s.Spread
	if spread <= 0 {
		spread = DefaultSpread
	}
	return Neutral + 2*(float64(rating)-s.Centre)/spread
}

// Neutral is the weight of neither for nor against.
const Neutral = recommend.Neutral

// Evidence is what one entry says before the trend and age: §4.2's table.
type Evidence struct {
	Weight     float64
	Confidence float64
	// Rated: the person said so. Dropped: inferred from stopping.
	Rated   bool
	Dropped bool
	// Provisional: a series in progress.
	Provisional bool
	// Again: a rated title watched again.
	Again bool
	// Wanted: the title is on their watchlist and the entry says nothing
	// else; it has class wanted and no role.
	Wanted bool
	// Basis is a short phrase for the ledger: "rated 8", "finished once".
	Basis string
	// At is when the evidence was last added to.
	At time.Time
}

// Has says the entry tells something: a weight with a confidence.
func (e Evidence) Has() bool { return e.Confidence > 0 }

// Weigh is §4.2's table for one entry, with the person's scale.
func Weigh(e signals.Entry, sc Scale, now time.Time) Evidence {
	ev := Evidence{At: evidenceAt(e)}
	if e.Rated {
		w := sc.Weight(e.Rating)
		if again(e) {
			w += RewatchLift
			ev.Again = true
		}
		ev.Weight = math.Max(0, w)
		ev.Confidence = 1
		ev.Rated = true
		ev.Basis = "rated " + itoa(int(e.Rating))
		return ev
	}
	if e.Kind == recommend.KindSeries {
		ev = weighSeries(e, ev, now)
	} else {
		ev = weighMovie(e, ev, now)
	}
	if !ev.Has() && e.Wanted {
		ev.Weight, ev.Confidence, ev.Wanted = WeightWanted, ConfWanted, true
		ev.Basis = "on their watchlist"
		if ev.At.IsZero() {
			ev.At = e.WantedAt
		}
	}
	return ev
}

func weighMovie(e signals.Entry, ev Evidence, now time.Time) Evidence {
	switch {
	case e.Plays >= 3:
		ev.Weight, ev.Confidence, ev.Basis = WeightPlays3, ConfPlays3, itoa(int(e.Plays))+" plays"
	case e.Plays == 2:
		ev.Weight, ev.Confidence, ev.Basis = WeightPlays2, ConfPlays2, "2 plays"
	case e.Plays == 1:
		ev.Weight, ev.Confidence, ev.Basis = WeightFinishedOne, ConfFinishedOne, "finished once"
	case e.Marked:
		ev.Weight, ev.Confidence = WeightMarked, ConfMarked
		ev.Basis = "marked as watched, never played here"
	case e.Progress > 0:
		switch {
		case e.Progress < StopLow:
			ev.Basis = "sampled, stopped before 10%"
		case e.Progress <= StopHigh && now.Sub(e.ProgressAt) >= StopQuiet:
			ev.Weight, ev.Confidence, ev.Dropped = WeightStop, ConfStop, true
			ev.Basis = "stopped at " + itoa(int(e.Progress)/10) + "%, not resumed"
		default:
			ev.Basis = "partly watched"
		}
	}
	return ev
}

func weighSeries(e signals.Entry, ev Evidence, now time.Time) Evidence {
	through := e.Held > 0 && float64(e.Episodes) >= WatchedThrough*float64(e.Held)
	switch {
	case e.Marked:
		// Every episode they have seen was marked as watched: watched
		// somewhere. Marked through, it is for it a little, as a film is;
		// part of it marked says nothing of how they took it.
		if through {
			ev.Weight, ev.Confidence = WeightMarked, ConfMarked
		}
		ev.Basis = "marked as watched, never played here"
	case e.Seasons >= SeasonsWide && through:
		ev.Weight, ev.Confidence = WeightSeasons3, ConfThrough
		ev.Basis = itoa(int(e.Episodes)) + " of " + itoa(int(e.Held)) + " episodes, " + itoa(int(e.Seasons)) + " seasons through"
	case through:
		ev.Weight, ev.Confidence = WeightThrough, ConfThrough
		ev.Basis = itoa(int(e.Episodes)) + " of " + itoa(int(e.Held)) + " episodes"
	case e.Episodes > 0 && !e.LastAt.IsZero() && now.Sub(e.LastAt) < RecentDays*24*time.Hour:
		ev.Weight, ev.Confidence, ev.Provisional = WeightRecent, ConfRecent, true
		ev.Basis = itoa(int(e.Episodes)) + " of " + itoa(int(e.Held)) + " episodes, in progress"
	case e.Episodes > 0 && e.Episodes <= SampledEpisodes && e.Held > e.Episodes:
		ev.Weight, ev.Confidence, ev.Dropped = WeightSampled, ConfSampled, true
		ev.Basis = itoa(int(e.Episodes)) + " of " + itoa(int(e.Held)) + " episodes, none since " + e.LastAt.Format("2006-01-02")
	case e.Episodes > 0:
		ev.Basis = itoa(int(e.Episodes)) + " of " + itoa(int(e.Held)) + " episodes, left part way"
	}
	if ev.Confidence > 0 && (e.Seasons >= 1 && e.BusiestDays > 0 && e.BusiestDays <= BusySeasonDays) && !ev.Dropped {
		ev.Weight += BusySeasonLift
		if e.BusiestDays == 1 {
			ev.Basis += ", a season in a day"
		} else {
			ev.Basis += ", a season in " + itoa(int(e.BusiestDays)) + " days"
		}
	}
	return ev
}

// again says a rated title was watched more than once.
func again(e signals.Entry) bool {
	if e.Kind == recommend.KindSeries {
		return e.Episodes > 0 && e.Plays > e.Episodes
	}
	return e.Plays >= 2
}

// evidenceAt is when the entry last said something.
func evidenceAt(e signals.Entry) time.Time {
	t := e.LastAt
	for _, c := range []time.Time{e.RatedAt, e.ProgressAt} {
		if c.After(t) {
			t = c
		}
	}
	if t.IsZero() {
		t = e.FirstAt
	}
	return t
}

// TrendOf is how much of a title's pool resembles it: the sum of its
// likeness to the pool's other members over TrendSum, at most 1.
func TrendOf(likenessSum float64) float64 {
	return math.Max(0, math.Min(1, likenessSum/TrendSum))
}

// Lift is §4.2's trend lift: a title they are for weighs 1.2 x trend more
// and is trusted 0.4 x trend more; a dropped one weighs less by the same,
// pushed down by the others like it. A rating is not lifted, and nothing is
// lifted where there is no evidence.
func Lift(e Evidence, trend float64) Evidence {
	if !e.Has() || e.Rated || trend <= 0 {
		return e
	}
	if e.Dropped {
		e.Weight -= LiftWeight * trend
	} else {
		e.Weight += LiftWeight * trend
	}
	e.Confidence = math.Min(1, e.Confidence+LiftConfidence*trend)
	return e
}

// Age is how long before now the evidence stands; never negative.
func Age(at, now time.Time) time.Duration {
	if at.IsZero() || !now.After(at) {
		return 0
	}
	return now.Sub(at)
}

// Lasting is a confidence after the lasting clock: halving every two
// years, never below LastingFloor of itself (LastingFloorLoved for a title
// rated well above the person's centre).
func Lasting(conf float64, age time.Duration, floor float64) float64 {
	f := math.Pow(0.5, float64(age)/float64(LastingHalfLife))
	return conf * math.Max(f, floor)
}

// Mood is a confidence after the mood clock: halving every 45 days, fading
// to nothing.
func Mood(conf float64, age time.Duration) float64 {
	return conf * math.Pow(0.5, float64(age)/float64(MoodHalfLife))
}

// Floor is the lasting clock's floor for a title: a rating well above the
// person's centre (by half their spread) holds to LastingFloorLoved.
func Floor(e Evidence, sc Scale) float64 {
	if e.Rated && e.Weight-sc.Centre >= sc.Spread/2 && e.Weight > Neutral {
		return LastingFloorLoved
	}
	return LastingFloor
}

// Settle is a title's Weighted from its evidence, lifted by the trend if
// the caller lifted it, and aged by both clocks at now: weight and
// confidence as given, Lasting and Mood after each clock's fade, then the
// class and the role.
func Settle(e signals.Entry, ev Evidence, trend float64, sc Scale, now time.Time) recommend.Weighted {
	age := Age(ev.At, now)
	w := recommend.Weighted{
		ID:         e.ID,
		Weight:     ev.Weight,
		Confidence: ev.Confidence,
		Trend:      trend,
		Rated:      e.Rated,
		Rating:     e.Rating,
		RatedAt:    e.RatedAt,
		FirstAt:    e.FirstAt,
		LastAt:     e.LastAt,
		Plays:      e.Plays,
		Finished:   Finished(e),
	}
	w.NewSeasonAt = e.NewSeasonAt
	if ev.Has() {
		w.Lasting = Lasting(ev.Confidence, age, Floor(ev, sc))
		w.Mood = Mood(ev.Confidence, age)
	} else {
		w.Weight = Neutral
	}
	w.Class = ClassOf(w, ev)
	w.Role = RoleOf(w, ev)
	return w
}

// Finished says they watched it through: a film to its end, a series to 80%
// of what the library held.
func Finished(e signals.Entry) bool {
	if e.Kind == recommend.KindSeries {
		return e.Held > 0 && float64(e.Episodes) >= WatchedThrough*float64(e.Held)
	}
	return e.Plays > 0 || e.Marked
}

// ClassOf is §4.5's class from the lasting pull.
func ClassOf(w recommend.Weighted, ev Evidence) recommend.Class {
	if !ev.Has() {
		return recommend.ClassSeen
	}
	if ev.Wanted {
		return recommend.ClassWanted
	}
	pull := w.Pull()
	switch {
	case pull >= PullLoved:
		return recommend.ClassLoved
	case pull >= PullLiked:
		return recommend.ClassLiked
	case pull >= PullWatched:
		return recommend.ClassWatched
	case pull <= PullDisliked && ev.Rated:
		return recommend.ClassDisliked
	case ev.Dropped && pull < 0:
		// A title they left is dropped whatever it counts for: the class
		// says what happened (Up next reads it to leave a series alone),
		// the confidence how little it tells. It was a pull of -0.4 or
		// less, which a stop at ConfStop no longer reaches.
		return recommend.ClassDropped
	}
	return recommend.ClassSeen
}

// RoleOf is §5.1: a rating gates by its stars; without one the weight does.
func RoleOf(w recommend.Weighted, ev Evidence) recommend.Role {
	if w.Rated {
		switch {
		case w.Rating >= SeedRating:
			return recommend.RoleSeed
		case w.Rating >= EdgeRating:
			return recommend.RoleEdge
		case w.Rating <= EdgeRating-2:
			return recommend.RoleDislike
		}
		return recommend.RoleNone
	}
	if !ev.Has() || ev.Wanted {
		return recommend.RoleNone
	}
	switch {
	case ev.Dropped:
		return recommend.RoleDislike
	case w.Weight >= SeedWeight && w.Confidence >= SeedConfidence:
		return recommend.RoleSeed
	case w.Weight > Neutral && w.Finished:
		return recommend.RoleEdge
	case w.Weight > Neutral && ev.Provisional:
		return recommend.RoleEdge
	}
	return recommend.RoleNone
}

// Positive says the title is one they are for: a seed or an edge.
func Positive(r recommend.Role) bool { return r == recommend.RoleSeed || r == recommend.RoleEdge }

// Share is what a member counts for in its pool's profile (§5.1): a seed
// its pull over 4, an edge 0.2.
func Share(w recommend.Weighted) float64 {
	switch w.Role {
	case recommend.RoleSeed:
		return math.Max(MinSeedShare, math.Min(MaxSeedShare, w.Pull()/SeedShareOver))
	case recommend.RoleEdge:
		return EdgeShare
	}
	return 0
}

// Strength is how hard a dislike pushes down, 0 to 1: its pull over 2,
// at least MinStrength for a rating, and DropStrength of that for a drop.
func Strength(w recommend.Weighted) float64 {
	if w.Role != recommend.RoleDislike {
		return 0
	}
	s := math.Max(MinStrength, math.Min(1, -w.Pull()/2))
	if w.Class == recommend.ClassDropped || !w.Rated {
		s *= DropStrength
	}
	return s
}

// ---- habits (§4.6) ----

// Share of a name in the person's positive weight.
type NamedShare struct {
	Name  string  `json:"name"`
	Share float64 `json:"share"`
}

// Habits is what a history says in aggregate.
type Habits struct {
	// Genres, Decades and Languages are each one's share of the person's
	// positive lasting pull: the titles holding it over all titles', so
	// the shares of a list can add to more than 1.
	Genres    []NamedShare `json:"genres"`
	Decades   []NamedShare `json:"decades"`
	Languages []NamedShare `json:"languages"`
	// MovieShare is films' part of the positive pull; the rest is series.
	MovieShare float64 `json:"movieShare"`
	// WeeknightMinutes and WeekendMinutes are the median runtime of the
	// films they finished Monday to Friday and Saturday or Sunday, UTC;
	// 0 for none.
	WeeknightMinutes int `json:"weeknightMinutes,omitempty"`
	WeekendMinutes   int `json:"weekendMinutes,omitempty"`
	// TopCertification is the highest they have finished three times.
	TopCertification string `json:"topCertification,omitempty"`
	// Ratings is how many they gave and Centre their centre.
	Ratings int     `json:"ratings"`
	Centre  float64 `json:"centre"`
	// ShelfPicked is how many titles they were once picked and
	// ShelfWatched how many of those they went on to watch.
	ShelfPicked  int `json:"shelfPicked"`
	ShelfWatched int `json:"shelfWatched"`
}

// MinCertificationFinishes is how many finished titles make a
// certification theirs.
const MinCertificationFinishes = 3

var certRank = map[string]int{
	"g": 1, "tv-y": 1, "tv-y7": 1, "tv-g": 1, "nr": 1,
	"pg": 2, "tv-pg": 2,
	"pg-13": 3, "tv-14": 3,
	"r": 4, "tv-ma": 4,
	"nc-17": 5,
}

// CertRank orders certifications from the mildest; 0 for one unknown.
func CertRank(c string) int { return certRank[strings.ToLower(strings.TrimSpace(c))] }

// Weigh habits out from the weighted titles. title finds a title's
// catalog document; shelf is the titles once picked, by when.
func WorkHabits(ws []recommend.Weighted, sc Scale, title func(string) (recommend.Title, bool), shelf map[string]time.Time) Habits {
	h := Habits{Ratings: sc.Count, Centre: sc.Centre, ShelfPicked: len(shelf)}
	genres, decades, langs := map[string]float64{}, map[string]float64{}, map[string]float64{}
	var total, movies float64
	var weeknight, weekend []int
	certs := map[string]int{}
	seen := make(map[string]recommend.Weighted, len(ws))
	for _, w := range ws {
		seen[w.ID] = w
		t, ok := title(w.ID)
		pull := w.Pull()
		if pull > 0 {
			total += pull
			if t.Kind == recommend.KindMovie || (!ok && len(w.ID) > 0 && w.ID[0] == 'm') {
				movies += pull
			}
		}
		if !ok {
			continue
		}
		if pull > 0 {
			for _, g := range t.Genres {
				genres[g] += pull
			}
			if t.Year > 0 {
				decades[itoa(int(t.Year)/10*10)+"s"] += pull
			}
			if t.Language != "" {
				langs[t.Language] += pull
			}
		}
		if w.Finished && t.Kind == recommend.KindMovie && !w.LastAt.IsZero() && t.Runtime > 0 {
			switch w.LastAt.UTC().Weekday() {
			case time.Saturday, time.Sunday:
				weekend = append(weekend, int(t.Runtime))
			default:
				weeknight = append(weeknight, int(t.Runtime))
			}
		}
		if w.Finished && t.Certification != "" && CertRank(t.Certification) > 0 {
			certs[strings.ToUpper(t.Certification)]++
		}
	}
	rank := func(m map[string]float64) []NamedShare {
		out := make([]NamedShare, 0, len(m))
		for k, v := range m {
			if total > 0 {
				out = append(out, NamedShare{Name: k, Share: v / total})
			}
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i].Share != out[j].Share {
				return out[i].Share > out[j].Share
			}
			return out[i].Name < out[j].Name
		})
		return out
	}
	h.Genres, h.Decades, h.Languages = rank(genres), rank(decades), rank(langs)
	if total > 0 {
		h.MovieShare = movies / total
	}
	h.WeeknightMinutes, h.WeekendMinutes = median(weeknight), median(weekend)
	best := 0
	for c, n := range certs {
		if n >= MinCertificationFinishes && CertRank(c) > best {
			best, h.TopCertification = CertRank(c), c
		}
	}
	for id, at := range shelf {
		if w, ok := seen[id]; ok && w.LastAt.After(at) {
			h.ShelfWatched++
		}
	}
	return h
}

func median(v []int) int {
	if len(v) == 0 {
		return 0
	}
	slices.Sort(v)
	return v[len(v)/2]
}

func itoa(n int) string { return strconv.Itoa(n) }

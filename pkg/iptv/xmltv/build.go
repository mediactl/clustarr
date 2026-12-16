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

package xmltv

import (
	"bytes"
	"encoding/xml"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Mapping names an XMLTV channel in one of a provider's guides.
type Mapping struct {
	Guide     string
	ChannelID string
}

// LineupChannel is one active channel of the built guide. A nil Map with
// DummyMinutes > 0 is a dummy: blocks of DummyMinutes titled Name.
type LineupChannel struct {
	Number           string
	Name             string
	Logo             string
	Map              *Mapping
	DummyMinutes     int
	TimeshiftMinutes int
	// Group is the IPTVChannel's group ("Sports", "News"), which the
	// Enricher classifies programmes by.
	Group string
}

// BuildGuide writes the XEPG guide: one <channel id="<number>"> per lineup
// channel, since Plex maps an XMLTV channel to a lineup entry by its
// GuideNumber (as xTeVe does), then each channel's programmes from its
// mapped guide, timeshifted, or dummy blocks, over [from, from+days). A
// source's placeholder listings are left out (Filler).
// Channels go in number order, so the same input gives the same bytes.
func BuildGuide(w io.Writer, lineup []LineupChannel, guides map[string]Guide, from time.Time, days int) error {
	return BuildGuideWith(w, lineup, guides, from, days, nil)
}

// BuildGuideWith is BuildGuide with each mapped programme passed through e
// (nil adds nothing), which reads how the guide's listings recur
// (repeats).
func BuildGuideWith(w io.Writer, lineup []LineupChannel, guides map[string]Guide, from time.Time, days int, e *Enricher) error {
	chans := slices.Clone(lineup)
	slices.SortStableFunc(chans, func(a, b LineupChannel) int { return CompareNumbers(a.Number, b.Number) })
	to := from.AddDate(0, 0, days)
	inWindow := func(c LineupChannel, p Programme) (time.Time, time.Time, bool) {
		shift := time.Duration(c.TimeshiftMinutes) * time.Minute
		start, stop := p.Start.Add(shift), p.Stop.Add(shift)
		return start, stop, stop.After(from) && start.Before(to)
	}
	// A source's placeholders are no programmes (Filler): each mapped
	// channel's listings are read once, without them, and one to a moment
	// (tidy).
	listed := map[[2]string][]Programme{}
	listings := func(c LineupChannel) []Programme {
		key := [2]string{c.Map.Guide, c.Map.ChannelID}
		ps, ok := listed[key]
		if !ok {
			for _, p := range guides[c.Map.Guide].Programmes[c.Map.ChannelID] {
				if !Filler(p.Inner) {
					ps = append(ps, p)
				}
			}
			ps = tidy(ps)
			listed[key] = ps
		}
		return ps
	}
	var rep *repeats
	if e != nil {
		rep = &repeats{episodes: map[string]*recurrence{}, titles: map[string]int{}}
		for _, c := range chans {
			if c.Map == nil {
				continue
			}
			for _, p := range listings(c) {
				if start, _, ok := inWindow(c, p); ok {
					rep.count(p.Inner, c.Number, start)
				}
			}
		}
	}
	var bw bytes.Buffer
	bw.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n" + `<tv generator-info-name="clustarr">` + "\n")
	for _, c := range chans {
		bw.WriteString(`<channel id="`)
		escape(&bw, c.Number)
		// The shown name first, which PMS takes as the channel's call sign
		// (spec §2.3), then "<number> <name>" for the readers that list
		// every display name.
		bw.WriteString(`"><display-name>`)
		escape(&bw, c.Name)
		bw.WriteString(`</display-name><display-name>`)
		escape(&bw, strings.TrimSpace(c.Number+" "+c.Name))
		bw.WriteString(`</display-name>`)
		if c.Logo != "" {
			bw.WriteString(`<icon src="`)
			escape(&bw, c.Logo)
			bw.WriteString(`"></icon>`)
		}
		bw.WriteString("</channel>\n")
	}
	for _, c := range chans {
		if c.Map != nil {
			for _, p := range listings(c) {
				start, stop, ok := inWindow(c, p)
				if !ok {
					continue
				}
				inner := p.Inner
				if e != nil {
					inner = e.enrich(inner, c, start, stop, rep)
				}
				programme(&bw, c.Number, start, stop, inner)
			}
			continue
		}
		if c.DummyMinutes <= 0 {
			continue
		}
		block := time.Duration(c.DummyMinutes) * time.Minute
		var title bytes.Buffer
		title.WriteString("<title>")
		escape(&title, c.Name)
		title.WriteString("</title><sub-title>")
		escape(&title, c.Name) // the episode's title, where PMS would say "Episode 8561"
		title.WriteString("</sub-title>")
		// Each block is its own episode of the channel's one show: its
		// dd_progid's show is the channel's name and its episode the block's
		// place in time, the same from one day's guide to the next. Under a
		// bare title PMS files every block of a channel as one movie with an
		// airing a block, and a Live TV session reads every airing of what is
		// on now on every channel of its DVR (2026-11-16: 478 such channels on
		// one DVR, 76,480 rows a tune, and Plex stopped answering).
		//
		// And no block is a first showing: PMS reads an episode without
		// previously-shown as a premiere, which Plex's apps badge (the iOS
		// app's "Live" banner on every placeholder channel, 2026-11-16) and
		// its What's On hubs put first.
		series := progSum("dummy", c.Name)
		for t := from.UTC().Truncate(block); t.Before(to); t = t.Add(block) {
			inner := append(bytes.Clone(title.Bytes()), formatProgID("EP", series, uint64(t.Unix()/int64(block/time.Second)))...)
			inner = append(inner, "<previously-shown></previously-shown>"...)
			programme(&bw, c.Number, t, t.Add(block), inner)
		}
	}
	bw.WriteString("</tv>\n")
	_, err := w.Write(bw.Bytes())
	return err
}

func programme(w *bytes.Buffer, number string, start, stop time.Time, inner []byte) {
	w.WriteString(`<programme start="`)
	w.WriteString(start.UTC().Format(timeLayout))
	w.WriteString(`" stop="`)
	w.WriteString(stop.UTC().Format(timeLayout))
	w.WriteString(`" channel="`)
	escape(w, number)
	w.WriteString(`">`)
	w.Write(inner)
	w.WriteString("</programme>\n")
}

func escape(w io.Writer, s string) { _ = xml.EscapeText(w, []byte(s)) }

// CompareNumbers orders guide numbers numerically: "9" < "9.2" < "10".
func CompareNumbers(a, b string) int {
	am, an := splitNumber(a)
	bm, bn := splitNumber(b)
	if am != bm {
		return compareInt(am, bm)
	}
	if an != bn {
		return compareInt(an, bn)
	}
	return strings.Compare(a, b)
}

func splitNumber(s string) (major, minor int) {
	ma, mi, _ := strings.Cut(s, ".")
	major, _ = strconv.Atoi(ma)
	minor, _ = strconv.Atoi(mi)
	return major, minor
}

func compareInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

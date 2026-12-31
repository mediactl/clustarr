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

package main

import (
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"

	"github.com/mediactl/clustarr/pkg/recommend/measure"
)

// tolerance is how far a cell may stand from the design's and pass.
const tolerance = 0.005

// cells is a row of the design's tables: nDCG@10 then recall@100 of the
// library folds k=3, k=5, k=10 and 80%.
type cells [8]float64

// The names of the rows the design has figures for. "(h)" marks the
// harness's own arithmetic.
const (
	rowPopular   = "popularity"
	rowWalk4     = "walk b0.4 K200"
	rowWalk6     = "walk b0.6 K200"
	rowEASE      = "EASE every weight (h)"
	rowEASETop   = "EASE top100 |w| (h)"
	rowEASEThin  = "EASE top100 positive"
	rowEqual     = "fused equal, walk b0.4 (h)"
	rowFull10    = "crowd full EASE k10 (h)"
	rowFull20    = "crowd full EASE k20 (h)"
	rowCrowd     = "crowd tree"
	rowJoin90    = "join a=0.9 full tokens (h)"
	rowJoin80    = "join a=0.8 full tokens (h)"
	rowJoin65    = "join a=0.65 full tokens (h)"
	rowJoin50    = "join a=0.5 full tokens (h)"
	rowNothing   = "hid: nothing"
	rowContent75 = "hid: 0.75 content "
	rowVotes35   = "hid: 0.35 votes "
	rowVotes50   = "hid: 0.5 votes "
	rowVotes75   = "hid: 0.75 votes "
	rowMixVotes  = "hid: 0.5 mix votes "
	rowMixLikes  = "hid: 0.5 mix likes "
	rowNoneLikes = "none: likes "
	rowNoneVotes = "none: votes "
)

// published are the figures of the design's section 2 (films, the Movies
// library of 1,149 titles, universe 3,000 and support 20). They are public
// figures from the design. Rows of the tokens encoder end in "tok"; the
// facts encoder has none, being experiment 1.
var published = map[string]cells{
	rowPopular:  {.236, .640, .208, .627, .165, .592, .116, .587},
	rowWalk4:    {.284, .705, .266, .707, .218, .684, .161, .709},
	rowWalk6:    {.280, .702, .271, .715, .234, .702, .182, .744},
	rowEASE:     {.251, .589, .250, .635, .227, .670, .206, .782},
	rowEASETop:  {.250, .592, .250, .634, .228, .668, .205, .773},
	rowEASEThin: {.251, .619, .249, .662, .225, .686, .199, .773},
	rowEqual:    {.272, .659, .266, .689, .230, .701, .188, .777},
	rowFull10:   {.275, .691, .268, .705, .235, .701, .200, .787},
	rowFull20:   {.277, .699, .269, .716, .236, .710, .197, .786},
	rowCrowd:    {.275, .694, .268, .710, .233, .707, .194, .773},

	"tokens alone":        {.080, .242, .090, .271, .084, .295, .080, .358},
	"tokens alone top100": {.081, .234, .089, .262, .084, .291, .079, .356},
	rowJoin90:             {.275, .690, .269, .704, .238, .700, .204, .787},
	rowJoin80:             {.270, .688, .266, .703, .238, .699, .205, .788},
	rowJoin65:             {.252, .681, .251, .698, .225, .696, .197, .781},
	rowJoin50:             {.224, .663, .225, .684, .202, .682, .175, .764},
	"engine tokens":       {.274, .694, .268, .711, .237, .707, .199, .774},

	rowNothing:           {.240, .560, .238, .573, .217, .570, .177, .617},
	rowContent75 + "tok": {.234, .568, .236, .584, .218, .585, .181, .647},
	rowVotes35 + "tok":   {.239, .639, .238, .655, .219, .646, .180, .707},
	rowVotes50 + "tok":   {.239, .622, .238, .629, .219, .615, .180, .689},
	rowVotes75 + "tok":   {.241, .539, .240, .546, .220, .531, .180, .609},
	rowMixVotes + "tok":  {.239, .643, .238, .651, .219, .634, .180, .708},
	rowMixLikes + "tok":  {.239, .667, .238, .678, .219, .665, .180, .732},

	rowNoneLikes + "+0":       {.236, .640, .208, .627, .165, .592, .116, .587},
	rowNoneLikes + "+.15 tok": {.253, .644, .229, .633, .185, .602, .139, .609},
	rowNoneLikes + "+.3 tok":  {.219, .642, .206, .635, .174, .608, .138, .619},
	rowNoneVotes + "+0":       {.184, .526, .161, .511, .121, .475, .091, .487},
	rowNoneVotes + "+.15 tok": {.194, .529, .174, .516, .136, .483, .109, .499},
	rowNoneVotes + "+.3 tok":  {.161, .528, .151, .516, .121, .484, .102, .509},
}

// distinctTitles are the design's "distinct titles in everyone's top ten".
var distinctTitles = map[string]int{
	rowPopular: 15, rowWalk4: 453, rowWalk6: 711, rowEASE: 600, rowEASETop: 598,
	rowEqual: 539, rowFull10: 670, rowFull20: 690,
}

// distinct writes the design's counts beside the report's, which are of its
// k=5 fold over every title. It judges nothing.
func distinct(w io.Writer, report measure.Report) {
	at := slices.Index(report.Folds, measure.Fold{K: 5})
	if at < 0 {
		return
	}
	printf(w, "\ndistinct titles in everyone's top ten (not judged)\n")
	for _, row := range report.Rows {
		if want, ok := distinctTitles[row.Name]; ok {
			printf(w, "%-30s design %4d, measured %4d\n", row.Name, want, row.Test[at].Cover)
		}
	}
}

// unmeasured are the names of the published rows the report has no cells
// for, sorted. A control, one of skip, measures no row.
func unmeasured(report measure.Report, want map[string]cells, skip map[string]bool) []string {
	measured := map[string]bool{}
	for _, row := range report.Rows {
		if !skip[row.Name] && len(row.Test) >= len(cells{})/2 {
			measured[row.Name] = true
		}
	}
	var out []string
	for name := range want {
		if !measured[name] {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// verdict is what -check answers: the rows off their figures and, unless
// partial, the published rows nothing measured.
func verdict(failed, missing []string, partial bool) error {
	var off, absent error
	if len(failed) > 0 {
		off = fmt.Errorf("%w: %s", errCheck, strings.Join(failed, "; "))
	}
	if len(missing) > 0 && !partial {
		absent = fmt.Errorf("%w: %s", errUnmeasured, strings.Join(missing, "; "))
	}
	return errors.Join(off, absent)
}

// compare writes, for each row of the report that has published figures, the
// figures, the measured cells and the largest difference, and returns the
// names of the rows that are off by more than tol and are not in skip.
func compare(w io.Writer, report measure.Report, want map[string]cells, skip map[string]bool, tol float64) []string {
	var failed []string
	printf(w, "\nagainst the design's section 2, tolerance %.3f\n", tol)
	for _, row := range report.Rows {
		ref := row.Name
		// A diagnostic control is held against the row it repeats.
		if skip[row.Name] {
			ref = controlled(row.Name)
		}
		c, ok := want[ref]
		if !ok || len(row.Test) < len(c)/2 {
			continue
		}
		var worst float64
		printf(w, "%-30s design  ", row.Name)
		test := row.Test[:len(c)/2]
		for f := range test {
			printf(w, " %.3f/%.3f", c[2*f], c[2*f+1])
		}
		printf(w, "\n%-30s measured", "")
		for f, got := range test {
			printf(w, " %.3f/%.3f", got.NDCG, got.Recall)
			worst = max(worst, math.Abs(got.NDCG-c[2*f]), math.Abs(got.Recall-c[2*f+1]))
		}
		verdict := "PASS"
		if worst > tol {
			verdict = "FAIL"
			if skip[row.Name] {
				verdict = "differs (control)"
			} else {
				failed = append(failed, row.Name)
			}
		}
		printf(w, "  max %.4f %s\n", worst, verdict)
	}
	return failed
}

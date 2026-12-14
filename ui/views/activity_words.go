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

package views

import (
	"regexp"
	"strings"
	"unicode"
)

// activityWords are the Activity popovers' words for the enums the data
// service hands on as they are recorded (the designer's ruling
// R5-activity-dashboard-6, 2026-12-14: "one vocabulary across the Activity
// popovers: sentence-case words for State and Reason"). A transcode's
// reason is the worker's or the planner's (app/transcode/task,
// app/transcode/grafttask, the remediation loop's), a marker source's
// result TheIntroDB's or the analysis'. An enum not listed is split at its
// case changes and sentence-cased (activityWord), never shown raw.
var activityWords = map[string]string{
	// A transcode's attempt.
	"InvalidSource":    "Unreadable source",
	"SourceChanged":    "Source changed",
	"VerifyFailed":     "Failed verification",
	"DeadlineExceeded": "Ran out of time",
	"Retriable":        "Failed, will retry",
	"GPUUnavailable":   "No GPU free",
	"GPUEncodeFailed":  "GPU encode failed",
	"Cancelled":        "Cancelled",
	"RetriesExhausted": "Out of retries",
	"DeadLettered":     "Given up",
	"JobLost":          "Job lost",
	"Backoff":          "Waiting to retry",
	// The planner's.
	"PlanSkip":    "Nothing to do",
	"Transcoded":  "Already transcoded",
	"ProfileGone": "Profile removed",
	// An audio graft's.
	"Grafted":              "Grafted",
	"Present":              "Already has the language",
	"InvalidTask":          "Invalid task",
	"UnsupportedContainer": "Unsupported container",
	"TargetChanged":        "File changed",
	"TargetLacksAnchor":    "No anchor in the file",
	"DonorLacksLanguage":   "Donor lacks the language",
	"AlignmentRejected":    "Could not align",
	"MuxFailed":            "Mux failed",
	"Error":                "Error",
	// A marker source's result.
	"NotFound": "Not found",
	"Found":    "Found",
}

// failureWords are a failed download's reasons (DownloadFailureReason,
// api/common/v1alpha1/download_enums.go) as a person reads them; "none" has
// no line (R6-activity-dashboard-1).
var failureWords = func() func(string) string {
	m := map[string]string{
		"missingArticles":    "Articles missing from the server",
		"diskFull":           "The disk is full",
		"encrypted":          "The release is encrypted",
		"stalled":            "The download stalled",
		"writeError":         "The files could not be written",
		"timeout":            "The download timed out",
		"importRejected":     "The import refused it",
		"importExpired":      "The import waited too long",
		"manual":             "Marked failed by hand",
		"payloadMismatch":    "Not the release that was asked for",
		"payloadUnavailable": "The download can no longer be fetched",
		"releaseRefused":     "The release was refused",
	}
	return func(reason string) string { return m[reason] }
}()

// cleanMessage is an engine's message line for a popover: cut at the first
// HTML document it carries, a trailing separator trimmed, and each enum
// token between ": " separators in words ("opensubtitlescom:
// ServiceUnavailable: http 503: <!DOCTYPE html>..." reads
// "opensubtitlescom: service unavailable: http 503"). Import text is not
// touched here (R6-carried-activity-dashboard-6).
func cleanMessage(msg string) string {
	low := strings.ToLower(msg)
	cut := len(msg)
	for _, marker := range []string{"<!doctype", "<html"} {
		if i := strings.Index(low, marker); i >= 0 && i < cut {
			cut = i
		}
	}
	msg = strings.TrimRight(msg[:cut], ": \t\r\n")
	parts := strings.Split(msg, ": ")
	for i, p := range parts {
		if enumToken.MatchString(p) {
			parts[i] = lowerLead(activityWord(p))
		}
	}
	return strings.Join(parts, ": ")
}

// encoderWords are a transcode's encoder class (the transcode pool's tier
// names) as a person reads them.
var encoderWords = map[string]string{
	"intel":    "Intel GPU",
	"nvidia":   "NVIDIA GPU",
	"amd":      "AMD GPU",
	"cpu":      "CPU",
	"software": "CPU",
}

// activityWord is an Activity state or reason in words: the table's, else
// the enum split at its case changes and sentence-cased ("GPUEncodeFailed"
// reads "GPU encode failed"); "" for none.
func activityWord(enum string) string {
	if w, ok := activityWords[enum]; ok {
		return w
	}
	return sentenceWords(enum)
}

// encoderName is an encoder class in words, as a popover's fact.
func encoderName(class string) string {
	if w, ok := encoderWords[strings.ToLower(class)]; ok {
		return w
	}
	return sentenceWords(class)
}

// enumToken is a value that reads as an enum: two capitalised words run
// together ("NotFound").
var enumToken = regexp.MustCompile(`^[A-Z][a-z0-9]+(?:[A-Z][A-Za-z0-9]*)+$`)

// resultWords words the enums of a detail made of "<source>: <Result>"
// parts joined by " · " (a marker file's "TheIntroDB: NotFound · analysis:
// Error"), each result in lower case after its source: "TheIntroDB: not
// found · analysis: error". Anything else is left as it is.
func resultWords(detail string) string {
	parts := strings.Split(detail, " · ")
	for i, p := range parts {
		src, result, ok := strings.Cut(p, ": ")
		if !ok {
			continue
		}
		if _, known := activityWords[result]; !known && !enumToken.MatchString(result) {
			continue
		}
		parts[i] = src + ": " + lowerLead(activityWord(result))
	}
	return strings.Join(parts, " · ")
}

// lowerLead lower-cases a phrase's first word unless it is an acronym.
func lowerLead(s string) string {
	first, rest, _ := strings.Cut(s, " ")
	if isAcronym(first) {
		return s
	}
	if rest == "" {
		return strings.ToLower(first)
	}
	return strings.ToLower(first) + " " + rest
}

// sentenceWords splits an enum into words -- at a case change, an
// underscore, a dash or a space, an acronym kept whole -- and sentence-cases
// them: "AllDownloading" is "All downloading", "no_slot" "No slot".
func sentenceWords(enum string) string {
	var words []string
	for _, field := range strings.FieldsFunc(enum, func(r rune) bool { return r == '_' || r == '-' || unicode.IsSpace(r) }) {
		words = append(words, splitCase(field)...)
	}
	for i, w := range words {
		if !isAcronym(w) {
			w = strings.ToLower(w)
		}
		if i == 0 {
			r := []rune(w)
			r[0] = unicode.ToUpper(r[0])
			w = string(r)
		}
		words[i] = w
	}
	return strings.Join(words, " ")
}

// splitCase splits one run of letters at its case changes: a lower case
// letter or digit before a capital, and an acronym's last capital before a
// lower case letter ("GPUEncode" is "GPU", "Encode").
func splitCase(s string) []string {
	r := []rune(s)
	var out []string
	start := 0
	for i := 1; i < len(r); i++ {
		prev, cur := r[i-1], r[i]
		next := rune(0)
		if i+1 < len(r) {
			next = r[i+1]
		}
		if (unicode.IsLower(prev) || unicode.IsDigit(prev)) && unicode.IsUpper(cur) ||
			unicode.IsUpper(prev) && unicode.IsUpper(cur) && unicode.IsLower(next) {
			out = append(out, string(r[start:i]))
			start = i
		}
	}
	return append(out, string(r[start:]))
}

// isAcronym is a word of two or more capitals ("GPU", "NVIDIA").
func isAcronym(w string) bool {
	if len(w) < 2 {
		return false
	}
	for _, r := range w {
		if !unicode.IsUpper(r) && !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

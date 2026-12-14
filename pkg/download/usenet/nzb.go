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

package usenet

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/javi11/nzbparser"
)

// ErrPayloadTooLarge is returned by [Client.Add] when the .nzb body exceeds
// the configured cap. Same discipline as every HTTP body in this repo: a
// package-level max, a capped read and a sentinel.
var ErrPayloadTooLarge = errors.New("usenet: nzb payload exceeds the size limit")

// ErrEmptyNZB is returned when a payload parses but carries no segments.
var ErrEmptyNZB = errors.New("usenet: nzb contains no articles")

// defaultMaxNZBBytes caps a .nzb body. A 100GB release with 700KiB segments is
// about 140,000 segments, roughly 12.5MB of XML; a 302 GB season pack's was
// 38.2 MB (2026-11-27), so the cap is 64MiB, a release of about 500 GB, and
// still bounded.
const defaultMaxNZBBytes = 64 << 20

// fileKind classifies one file inside an NZB. The pipeline branches on it:
// par2 files drive repair, archives drive extraction, and everything else is
// content that is published as-is.
type fileKind int

const (
	kindContent fileKind = iota
	kindPar2Index
	kindPar2Volume
	kindArchive
)

var (
	// par2VolumeRE matches "name.vol000+01.par2", where the second number is
	// how many recovery blocks the volume carries (parchive spec, research
	// note §2.4), and the block-less "name.vol-01.par2" scheme real posts
	// use (nzbgeek, 2026-09-24: seven volumes named vol-01..vol-07, the
	// first of them the 65 KB index). Group 3 is the block count, empty when
	// the name carries none; criticalHealthPercent then estimates from the
	// volumes' size instead of reading the set as unrepairable.
	par2VolumeRE = regexp.MustCompile(`(?i)^(.*)\.vol[+\-]?(\d+)(?:[+\-](\d+))?\.par2$`)

	// rarVolumeRE matches both multi-volume naming schemes: name.partNN.rar
	// and the old name.rNN.
	rarVolumeRE = regexp.MustCompile(`(?i)^(.*?)(?:\.part(\d+)\.rar|\.r(\d+))$`)

	// passwordInNameRE is SABnzbd's "Name{{password}}" convention.
	passwordInNameRE = regexp.MustCompile(`\{\{(.+?)\}\}`)
)

// segment is one article to fetch.
type segment struct {
	// ID is the message-id WITHOUT angle brackets, exactly as the NZB
	// carries it. The wire layer adds them.
	ID string
	// Number is the NZB's 1-based part index. It orders segments; it does
	// NOT decide where the bytes go, which is what yEnc's "=ypart begin"
	// is for.
	Number int
	// Bytes is the article's wire size, used for progress before the part is
	// decoded and for the job's total.
	Bytes int64
}

// nzbFile is one file inside the NZB after classification.
type nzbFile struct {
	Name     string
	Kind     fileKind
	Bytes    int64
	Segments []segment
	// Blocks is the recovery-block count of a par2 volume, zero otherwise.
	// It is what decides whether a damaged set is repairable at all.
	Blocks int
	// Posted is the article's post time, for the propagation-delay check.
	Posted time.Time
	// Highest is the highest segment number the NZB lists for the file,
	// which no article of the post can number past (segmentMismatch).
	Highest int
	// Unlisted is how many of the file's articles the NZB does not list
	// (unlistedSegments): no server can be asked for them, so they are
	// missing from the first moment, and the file is par2's to judge.
	Unlisted int
}

// nzbJob is a parsed, classified NZB.
type nzbJob struct {
	// ID is the deterministic handle for this payload. It is what makes
	// [Client.Add] idempotent: the same .nzb added twice hashes to the same
	// id and returns the running transfer rather than starting a second copy.
	ID string

	Title    string
	Password string
	Files    []nzbFile

	TotalBytes    int64
	TotalSegments int
	// Unlisted is the files' Unlisted together, counted in TotalSegments;
	// UnlistedBytes is what they come to in the non-par2 files, at each
	// file's own average article, and every file's share is in TotalBytes.
	Unlisted      int
	UnlistedBytes int64
	// Posted is the earliest post time across the files, which is what the
	// propagation delay is measured from.
	Posted time.Time
}

// nzbID is the content hash that makes Add idempotent.
//
// It hashes the RAW payload rather than the parsed structure: two byte-equal
// .nzb bodies are the same job by definition, and hashing the parse would make
// the id depend on this package's own classification rules, so a change here
// would orphan every in-flight transfer on upgrade.
func nzbID(payload []byte) string {
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:20])
}

// nameScopedID is the id of a transfer whose payload another Download's
// transfer already runs under (Client.Add): the payload's id and the name,
// hashed to the same forty hex digits. It is stable, so the same Download
// added again finds its own job, and a restart keeps it: the manifest
// carries a job's id, and nothing derives it from the payload again.
func nameScopedID(payloadID, name string) string {
	sum := sha256.Sum256([]byte(payloadID + "\x00" + name))
	return hex.EncodeToString(sum[:20])
}

// parseNZB parses and classifies a .nzb body.
func parseNZB(payload []byte, maxBytes int64) (*nzbJob, error) {
	if maxBytes > 0 && int64(len(payload)) > maxBytes {
		return nil, fmt.Errorf("%w: %d bytes", ErrPayloadTooLarge, len(payload))
	}

	parsed, err := nzbparser.ParseWithOptions(bytes.NewReader(payload), nzbparser.ParseOptions{RemoveDuplicates: true})
	if err != nil {
		return nil, fmt.Errorf("usenet: parse nzb: %w", err)
	}

	job := &nzbJob{ID: nzbID(payload)}
	job.Title = strings.TrimSpace(parsed.Meta["title"])
	job.Password = strings.TrimSpace(parsed.Meta["password"])

	for i := range parsed.Files {
		f := &parsed.Files[i]
		name := fileName(f)
		if name == "" {
			// Never guess. A file with no derivable name cannot be written,
			// renamed or matched to a par2 description, so it is dropped with
			// its segments rather than written to a made-up path.
			continue
		}
		nf := nzbFile{Name: name, Bytes: f.Bytes, Kind: classify(name)}
		if nf.Kind == kindPar2Volume {
			if m := par2VolumeRE.FindStringSubmatch(name); m != nil {
				nf.Blocks, _ = strconv.Atoi(m[3])
			}
		}
		if f.Date > 0 {
			nf.Posted = time.Unix(int64(f.Date), 0).UTC()
		}
		for _, s := range f.Segments {
			id := strings.TrimSpace(s.ID)
			id = strings.TrimPrefix(id, "<")
			id = strings.TrimSuffix(id, ">")
			if id == "" {
				continue
			}
			nf.Segments = append(nf.Segments, segment{ID: id, Number: s.Number, Bytes: int64(s.Bytes)})
			nf.Highest = max(nf.Highest, s.Number)
			job.TotalBytes += int64(s.Bytes)
			job.TotalSegments++
		}
		if len(nf.Segments) == 0 {
			continue
		}
		if nf.Unlisted = unlistedSegments(f.Subject, nf); nf.Unlisted > 0 {
			var listed int64
			for _, s := range nf.Segments {
				listed += s.Bytes
			}
			est := listed / int64(len(nf.Segments)) * int64(nf.Unlisted)
			job.Unlisted += nf.Unlisted
			job.TotalSegments += nf.Unlisted
			job.TotalBytes += est
			if nf.Kind != kindPar2Index && nf.Kind != kindPar2Volume {
				job.UnlistedBytes += est
			}
		}
		if !nf.Posted.IsZero() && (job.Posted.IsZero() || nf.Posted.Before(job.Posted)) {
			job.Posted = nf.Posted
		}
		job.Files = append(job.Files, nf)
	}

	if job.TotalSegments == 0 {
		return nil, ErrEmptyNZB
	}
	nameApart(job.Files)
	if job.Title == "" {
		job.Title = longestContentName(job.Files)
	}
	if job.Password == "" {
		job.Password = passwordFromTitle(job.Title)
	}
	job.Title = passwordInNameRE.ReplaceAllString(job.Title, "")
	job.Title = strings.TrimSpace(job.Title)
	return job, nil
}

// yencPartsRE reads the part count a yEnc subject ends with: `"name" yEnc
// (1/2087)`, with or without the file's size between. Only that form is
// read: a subject's other counter, `[3/74]`, numbers the post's files.
var yencPartsRE = regexp.MustCompile(`(?i)\byenc\b[^()]*\((\d+)/(\d+)\)\s*$`)

// unlistedSegments is how many of f's articles the NZB does not list: the
// numbers absent below the highest it lists, and below the part count its
// yEnc subject states when that is higher. An indexer's NZB can hold only
// part of a post. On talos (2026-11-17) nzbgeek's NZBs for two episodes of
// Fena: Pirate Princess listed 1,735 of a file's 2,087 articles and 1,248
// of 2,079, par2 volumes short the same way; the transfer preallocates a
// file to the size its first article declares, so the unlisted parts stayed
// holes, nothing asked for had failed, par2 was skipped as "every article
// verified on receipt", and the files were imported and transcoded with a
// quarter and more of their frames gone. An article that is not listed is
// one no server can be asked for: it counts as missing on every server from
// the start (job.failedArticles, job.exhaustedArticles and the bytes beside
// them), so the health gate, par2 and the bare-content rule judge the post
// as they judge any other with articles gone.
func unlistedSegments(subject string, f nzbFile) int {
	total := f.Highest
	if m := yencPartsRE.FindStringSubmatch(subject); m != nil {
		part, _ := strconv.Atoi(m[1])
		parts, _ := strconv.Atoi(m[2])
		if part >= 1 && part <= parts {
			total = max(total, parts)
		}
	}
	seen := make(map[int]struct{}, len(f.Segments))
	for _, s := range f.Segments {
		if s.Number >= 1 {
			seen[s.Number] = struct{}{}
		}
	}
	return max(total-len(seen), 0)
}

// fileName derives a file's name from the NZB. nzbparser fills Filename from
// the quoted string in the subject; the fallback re-parses the subject, and if
// that yields nothing the file is unnamed and the caller drops it.
//
// A subject that quotes an empty name can leave the re-parse its whole
// wrapper: "[PRiVATE]-[EnCrYpTnZb]-[S01E01-Yuki's.World.[D7A77AE7].mkv]-[1/12]
// - "" yEnc" re-parsed as "[PRiVATE]-[EnCrYpTnZb]-[S01E01-...].mkv]" (A Sign
// of Affection's EMBER pack, talos 2026-10-27), a name no parser reads. For a
// subject that quotes no name, a re-parse ending in no extension gives way to
// the file-name-shaped token SABnzbd's name_extractor finds in the subject
// (subjectFileNameRE). A name the poster quoted is never second-guessed: an
// obfuscated one has no extension either, and is named from its magic bytes
// after the transfer (renameObfuscated).
func fileName(f *nzbparser.NzbFile) string {
	name := strings.TrimSpace(f.Filename)
	if name == "" {
		if s, err := nzbparser.ParseSubject(f.Subject); err == nil {
			name = strings.TrimSpace(s.Filename)
		}
	}
	if name != "" {
		name = path.Base(name)
	}
	if !quotedNameRE.MatchString(f.Subject) && !nameExtensionRE.MatchString(name) {
		if m := subjectFileNameRE.FindStringSubmatch(f.Subject); m != nil {
			return strings.TrimSpace(m[1])
		}
	}
	return name
}

// quotedNameRE is a subject quoting a name, SABnzbd's
// RE_SUBJECT_FILENAME_QUOTES less the empty quote.
var quotedNameRE = regexp.MustCompile(`"[^"]*[^"\s][^"]*"`)

// nameExtensionRE is a name ending in a file extension.
var nameExtensionRE = regexp.MustCompile(`\.[A-Za-z0-9]{2,4}$`)

// subjectFileNameRE is SABnzbd's RE_SUBJECT_BASIC_FILENAME, its \w as Unicode
// letters and digits and without the slash its bracketed runs allowed (no
// file name holds one): name characters and bracketed runs, then an
// extension.
var subjectFileNameRE = regexp.MustCompile(`\b([\p{L}\p{N}_\-+()' .,]+(?:\[[\p{L}\p{N}_\-+()' .,]*\][\p{L}\p{N}_\-+()' .,]*)*\.[A-Za-z0-9]{2,4})\b`)

// split7zRE is a volume of a 7-Zip archive split in parts: "x.7z.001" and
// on. The parts are the archive's bytes cut at a size, so only the first
// opens with the 7z signature.
var split7zRE = regexp.MustCompile(`(?i)^(.*)\.7z\.(\d{3})$`)

func classify(name string) fileKind {
	lower := strings.ToLower(name)
	switch {
	case par2VolumeRE.MatchString(lower):
		return kindPar2Volume
	case strings.HasSuffix(lower, ".par2"):
		return kindPar2Index
	case strings.HasSuffix(lower, ".rar"), strings.HasSuffix(lower, ".7z"), strings.HasSuffix(lower, ".zip"):
		return kindArchive
	case split7zRE.MatchString(lower):
		// name.7z.001 / name.7z.002: a 7-Zip archive in parts. Read as
		// content, the first part was given a second ".7z" by its magic
		// bytes, par2 put the name its set records back, and the job
		// failed as "scratch files are gone or altered" (talos,
		// 2026-11-28, and the cause of that failure since October).
		return kindArchive
	case rarVolumeRE.MatchString(lower):
		// name.r00 / name.r01 -- the old multi-volume scheme.
		return kindArchive
	default:
		return kindContent
	}
}

// nameApart gives each of files a path of its own where the NZB lists two
// different files under one name.
//
// An indexer's listing of an obfuscated post can give every file the same
// name: the episode and its par2 index both "b0bfb9714c1bc7e48e4f76456269701b",
// with nothing else in the subject. Both were written to that one path --
// whichever first article arrived second truncated the file to its own size
// and wrote over the other's start -- and the job failed "scratch files are
// gone or altered: b0bf....mkv is 1515354440 bytes, its yEnc header declared
// 40472" (talos, 2026-11-28: ten downloads in an hour, nine of them one
// series' episodes from one indexer).
//
// The largest keeps the name, since it is the content and a name is worth
// most there; each other takes the name with "-2", "-3", ... after it, the
// first nothing holds. That is a place to write and no claim about what the
// file is: it ends in no extension the engine knows, so the file is named by
// what it holds like any obfuscated one (renameObfuscated: the par2 set's
// name for it, else an extension from its first bytes, which is what makes a
// hidden par2 index one again). Two files of one name that agree in every
// article's size are one file posted twice and keep the one path, as they
// always did. The names depend on the listing alone, so a job parsed again
// after a restart has the same ones.
func nameApart(files []nzbFile) {
	held := map[string]bool{}
	byName := map[string][]int{}
	var order []string
	for i, f := range files {
		name := safeName(f.Name)
		held[name] = true
		if _, ok := byName[name]; !ok {
			order = append(order, name)
		}
		byName[name] = append(byName[name], i)
	}
	for _, name := range order {
		group := byName[name]
		if len(group) < 2 {
			continue
		}
		// The largest first; the listing's order among equals.
		sort.SliceStable(group, func(a, b int) bool { return files[group[a]].Bytes > files[group[b]].Bytes })
		kept := []int{group[0]}
		for _, i := range group[1:] {
			if j := slices.IndexFunc(kept, func(k int) bool { return sameArticles(files[k], files[i]) }); j >= 0 {
				files[i].Name = files[kept[j]].Name
				continue
			}
			for n := 2; ; n++ {
				to := fmt.Sprintf("%s-%d", files[i].Name, n)
				if !held[safeName(to)] {
					held[safeName(to)] = true
					files[i].Name, files[i].Kind = to, classify(to)
					break
				}
			}
			kept = append(kept, i)
		}
	}
}

// sameArticles reports whether a and b list articles of the same sizes in
// the same order: one file, posted twice.
func sameArticles(a, b nzbFile) bool {
	return slices.EqualFunc(a.Segments, b.Segments, func(x, y segment) bool {
		return x.Number == y.Number && x.Bytes == y.Bytes
	})
}

func longestContentName(files []nzbFile) string {
	best := ""
	var bestBytes int64
	for _, f := range files {
		if f.Kind == kindPar2Index || f.Kind == kindPar2Volume {
			continue
		}
		if f.Bytes > bestBytes {
			best, bestBytes = f.Name, f.Bytes
		}
	}
	return strings.TrimSuffix(best, path.Ext(best))
}

// passwordFromTitle implements SABnzbd's "Name{{password}}" convention. The
// other conventions it supports ("Name / password", "password=...") are
// ambiguous against real release titles, so they are deliberately not guessed
// at -- the never-guess rule applies here too.
func passwordFromTitle(title string) string {
	if m := passwordInNameRE.FindStringSubmatch(title); m != nil {
		return m[1]
	}
	return ""
}

// recoveryBlocks totals the recovery blocks the NZB offers. A set whose
// missing articles exceed this cannot be repaired however long it runs, which
// is what criticalHealthPercent expresses.
func (j *nzbJob) recoveryBlocks() int {
	total := 0
	for _, f := range j.Files {
		total += f.Blocks
	}
	return total
}

// requiredCompletionPerMille is SABnzbd's req_completion_rate default,
// 100.2%: the share of the non-par2 bytes that must be present, counting
// par2 bytes as able to stand in for missing ones, with a 0.2% margin.
const requiredCompletionPerMille = 1002

// maxBadArticles is SABnzbd's MAX_BAD_ARTICLES: this many missing or bad
// articles are ignored before any hopelessness check runs, so a release
// with little or no par2 -- a plain RAR set unrar can verify -- is not
// abandoned for a handful of articles.
const maxBadArticles = 5

// par2Bytes totals every par2 file, index and volumes, the way SABnzbd's
// bytes_par2 does.
func (j *nzbJob) par2Bytes() int64 {
	var total int64
	for _, f := range j.Files {
		if f.Kind == kindPar2Index || f.Kind == kindPar2Volume {
			total += f.Bytes
		}
	}
	return total
}

// hopeless is SABnzbd's check_availability_ratio: with missingBytes of
// non-par2 data gone, the job cannot be completed when
//
//	100 * (bytes - missing) / (bytes - par2) < 100.2
//
// that is, when the missing data outweighs the recovery data by more than
// the margin. The caller applies maxBadArticles first. Integer arithmetic,
// so no float reaches api/.
func hopeless(totalBytes, par2Bytes, missingBytes int64) bool {
	nonPar := totalBytes - par2Bytes
	if nonPar <= 0 || missingBytes <= 0 {
		// Nothing missing is never hopeless -- the 0.2% margin would
		// otherwise read a par2-less set as short of 100.2%.
		return false
	}
	return (totalBytes-missingBytes)*1000 < requiredCompletionPerMille*nonPar
}

// unlistedNote is the clause a health message ends with when part of what
// is missing was never listed, "" otherwise.
func (j *nzbJob) unlistedNote() string {
	if j.Unlisted == 0 {
		return ""
	}
	return fmt.Sprintf("; the NZB does not list %d of the post's articles", j.Unlisted)
}

// criticalHealthPercent is the share of the non-par2 bytes that must be
// present for the job to be completable under hopeless -- 100.2% less the
// par2 share -- as a whole percentage for the status. A set without par2
// reads 100; the maxBadArticles tolerance is applied by the gate, not here.
func (j *nzbJob) criticalHealthPercent() int32 {
	nonPar := j.TotalBytes - j.par2Bytes()
	if nonPar <= 0 {
		return 100
	}
	pct := requiredCompletionPerMille/10 - j.par2Bytes()*100/nonPar
	switch {
	case pct < 0:
		return 0
	case pct > 100:
		return 100
	}
	return int32(pct) //nolint:gosec // bounded by 100.
}

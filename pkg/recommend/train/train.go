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

// Package train is what the two halves of a library's training agree on
// (ADR-0034; the recommendation engine design, sections 6.2 and 6.5): the
// objects' names, the parameters and their digest, and the metadata the model
// object carries. The manager reads it to say what is due and the recommend
// agent writes it. It imports no trainer: the manager links no gonum.
package train

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/content"
	"github.com/mediactl/clustarr/pkg/recommend/content/card"
	"github.com/mediactl/clustarr/pkg/recommend/linear"
	"github.com/mediactl/clustarr/pkg/recommend/linear/walk"
	"github.com/mediactl/clustarr/pkg/recommend/merge"
	"github.com/mediactl/clustarr/pkg/recommend/ratings"
)

// Version is the trainer's: raise it when the code would make another model
// from the same inputs, and every library is trained again.
const Version = 1

// The encoders of the content table (section 6.3). EncoderAuto chooses by
// the library.
const (
	EncoderAuto  = "auto"
	EncoderFacts = content.FactsName
	EncoderCards = "cards"
)

// Encoder checks a configured value and answers it, "" as EncoderAuto.
func Encoder(configured string) (string, error) {
	switch configured {
	case "":
		return EncoderAuto, nil
	case EncoderAuto, EncoderFacts, EncoderCards:
		return configured, nil
	}
	return "", fmt.Errorf("train: unknown content encoder %q (auto, facts or cards)", configured)
}

// EncoderFor is the encoder a library of kind gets under a configured value
// (section 6.3). Auto gives facts to a kind with a ratings dataset, films
// alone, and to the others cards when an embeddings endpoint is set.
func EncoderFor(configured string, kind recommend.Kind, embeds bool) string {
	switch configured {
	case EncoderFacts, EncoderCards:
		return configured
	}
	if kind != recommend.KindMovie && embeds {
		return EncoderCards
	}
	return EncoderFacts
}

// CardsName names what makes a card's vector: the embedding model and the
// card's layout. A card's digest is over it.
func CardsName(model string) string { return model + "/card" + strconv.Itoa(card.Version) }

// ParamsEncoder is the encoder as Params.Digest takes it: for cards it names
// the model and the layout too, so that a change of either is another model.
// The manager and the recommend agent must be given the same model.
func ParamsEncoder(encoder, model string) string {
	if encoder == EncoderCards {
		return EncoderCards + ":" + CardsName(model)
	}
	return encoder
}

// Params are every number of a training. EASE's two are ease.Lambda and
// ease.K written again, since that package links gonum; a test holds them
// equal.
type Params struct {
	Version  int     `json:"version"`
	Lambda   float64 `json:"lambda"`
	EaseK    int     `json:"easeK"`
	Alpha    float64 `json:"alpha"`
	Beta     float64 `json:"beta"`
	WalkK    int     `json:"walkK"`
	ContentK int     `json:"contentK"`
	// MinLikes is the fewest public likes of a title with a crowd row.
	MinLikes uint32 `json:"minLikes"`
	// Universe caps the model's titles.
	Universe int `json:"universe"`
	// Leads is how many of the model's titles are the best-liked titles of the
	// dataset the server lacks; 0, the default, holds none. Measured on one
	// film library with 1,000: recall@100 at 3, 5 and 10 titles fell by 0.02
	// to 0.03 and the trainer's peak memory rose from 127 MB to 235 MB,
	// because each row keeps its k neighbours over the whole universe and the
	// titles the library lacks take places in it. Phase 4, which reads them,
	// says how they are held (a table of their own, or a larger k).
	Leads int `json:"leads"`
	// HoldOut is the one public person in that many who is measured on.
	HoldOut int `json:"holdOut"`
	// JudgePeople is the fewest measured people whose five-title fold can
	// refuse a model; under it the model is published unjudged.
	JudgePeople int `json:"judgePeople"`
	// Join is the digest of the join a model is judged with.
	Join string `json:"join"`
}

// Defaults are the design's, but for Leads.
func Defaults() Params {
	return Params{
		Version: Version, Lambda: 1500, EaseK: 100,
		Alpha: walk.Alpha, Beta: walk.Beta, WalkK: walk.K,
		ContentK: content.DefaultNeighbours, MinLikes: linear.MinLikes,
		Universe: 5000, Leads: 0, HoldOut: 20, JudgePeople: 100,
		Join: merge.DefaultOptions().Digest(),
	}
}

// Digest is the parameter digest of section 6.5, the encoder included.
func (p Params) Digest(encoder string) string {
	// A struct of numbers and names marshals in field order and cannot fail.
	b, _ := json.Marshal(struct {
		Params  Params `json:"params"`
		Encoder string `json:"encoder"`
	}{p, encoder})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:16])
}

// UniverseDigest is the digest of a model's titles, ascending.
func UniverseDigest(ids []int32) string {
	b := make([]byte, 0, 4*len(ids))
	for _, id := range ids {
		b = binary.LittleEndian.AppendUint32(b, uint32(id))
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:16])
}

// The prefixes of the objects in events.BucketRecommendModels.
const (
	ModelPrefix = "linear."
	// LeadsPrefix names a library's leads file, the titles it lacks as the
	// crowd sees them (pkg/recommend/linear/lead).
	LeadsPrefix   = "leads."
	ratingsPrefix = "ratings."
	vectorsPrefix = "vectors."
	searchPrefix  = "search."
)

// ModelObject is a library's model.
func ModelObject(library string) string { return ModelPrefix + library }

// LeadsObject is a library's leads file.
func LeadsObject(library string) string { return LeadsPrefix + library }

// VectorsObject is a library's card vectors.
func VectorsObject(library string) string { return vectorsPrefix + library }

// SearchObject is the vectors the library search compares a description with,
// of every title of a kind on the server: "search.movie".
func SearchObject(kind recommend.Kind) string { return searchPrefix + string(kind) }

// RatingsObject is a dataset's compact ratings.
func RatingsObject(dataset string) string { return ratingsPrefix + dataset }

// The object kinds, the value of events.ObjectMetaKeyKind.
const (
	KindModel   = "linear"
	KindLeads   = "leads"
	KindRatings = "ratings"
	KindVectors = "vectors"
)

// The metadata of the two objects, beside events.ObjectMetaKeyVersion, Kind
// and WrittenBy.
const (
	MetaDataset = "clustarr.io/dataset"
	// MetaDatasetVersion is, on a model, the digest of the ratings object it
	// was trained from; on the ratings object, its archive's SHA-256.
	MetaDatasetVersion = "clustarr.io/dataset-version"
	MetaPeople         = "clustarr.io/people"
	MetaRatings        = "clustarr.io/ratings"
	MetaLastDay        = "clustarr.io/last-day"
	MetaLicense        = "clustarr.io/license"
	MetaAcknowledged   = "clustarr.io/acknowledgement"
	metaLibrary        = "clustarr.io/library"
	metaTitleKind      = "clustarr.io/title-kind"
	metaBuilt          = "clustarr.io/model-version"
	metaUniverse       = "clustarr.io/universe-digest"
	metaTitles         = "clustarr.io/titles"
	metaParams         = "clustarr.io/parameters-digest"
	metaEncoder        = "clustarr.io/encoder"
	metaQuality        = "clustarr.io/quality"
	metaJudged         = "clustarr.io/judged"
	metaJudgedPeople   = "clustarr.io/judged-people"
)

// RatingsMetadata is the ratings object's metadata, as the recommend agent and
// hack/recommend-ratings -put write it. verified says the archive's SHA-256
// was checked against ds's: an object without it stands, and is never fetched
// over.
func RatingsMetadata(ds ratings.Dataset, sum ratings.Summary, verified bool, writtenBy string) map[string]string {
	out := map[string]string{
		events.ObjectMetaKeyVersion:   events.RecommendModelsMetaVersion,
		events.ObjectMetaKeyKind:      KindRatings,
		events.ObjectMetaKeyWrittenBy: writtenBy,
		MetaDataset:                   ds.Name,
		MetaPeople:                    strconv.Itoa(sum.People),
		MetaRatings:                   strconv.FormatInt(sum.Ratings, 10),
		MetaLastDay:                   sum.Last().Format(time.DateOnly),
		MetaLicense:                   ds.License,
		MetaAcknowledged:              ds.Acknowledgement,
	}
	if verified {
		out[MetaDatasetVersion] = ds.SHA256
	}
	return out
}

// LeadsMetadata is the leads object's metadata. built is the build of the
// model the file stands beside: ParseMeta reads it as Meta.Built, which is how
// the manager sees a leads file of another build without reading it.
func LeadsMetadata(library string, built time.Time, writtenBy string) map[string]string {
	return map[string]string{
		events.ObjectMetaKeyVersion:   events.RecommendModelsMetaVersion,
		events.ObjectMetaKeyKind:      KindLeads,
		events.ObjectMetaKeyWrittenBy: writtenBy,
		metaLibrary:                   library,
		metaBuilt:                     strconv.FormatInt(built.UnixMilli(), 10),
	}
}

// Cell is a model's numbers on one fold, in ten-thousandths.
type Cell struct {
	NDCG   int `json:"ndcg"`
	Recall int `json:"recall"`
	People int `json:"people"`
}

// Quality is section 6.2's step 5: by model, then fold.
type Quality map[string]map[string]Cell

// Meta is what a model object says of itself.
type Meta struct {
	Library string
	Kind    string
	// Built is the model's version.
	Built time.Time
	// Dataset and DatasetVersion are "" for a model with no crowd table.
	Dataset, DatasetVersion string
	Universe                string
	Titles                  int
	Params                  string
	Encoder                 string
	Quality                 Quality
	// LastDay is the dataset's last day, as the ratings object says it; zero
	// for a model with no crowd table.
	LastDay time.Time
	// Judged says the model passed section 6.2 step 6. False is a model
	// published unmeasured: People, who were measured on the five-title
	// library fold, were too few to refuse it.
	Judged bool
	People int
}

// Metadata is m as the object's metadata map.
func (m Meta) Metadata(writtenBy string) map[string]string {
	out := map[string]string{
		events.ObjectMetaKeyVersion:   events.RecommendModelsMetaVersion,
		events.ObjectMetaKeyKind:      KindModel,
		events.ObjectMetaKeyWrittenBy: writtenBy,
		metaLibrary:                   m.Library,
		metaTitleKind:                 m.Kind,
		metaBuilt:                     strconv.FormatInt(m.Built.UnixMilli(), 10),
		metaUniverse:                  m.Universe,
		metaTitles:                    strconv.Itoa(m.Titles),
		metaParams:                    m.Params,
		metaEncoder:                   m.Encoder,
		metaJudged:                    strconv.FormatBool(m.Judged),
		metaJudgedPeople:              strconv.Itoa(m.People),
	}
	if m.Dataset != "" {
		out[MetaDataset], out[MetaDatasetVersion] = m.Dataset, m.DatasetVersion
	}
	if !m.LastDay.IsZero() {
		out[MetaLastDay] = m.LastDay.Format(time.DateOnly)
	}
	if len(m.Quality) > 0 {
		b, _ := json.Marshal(m.Quality)
		out[metaQuality] = string(b)
	}
	return out
}

// ParseMeta reads a model object's metadata. A field that is missing or does
// not parse is zero, which reads as due.
func ParseMeta(md map[string]string) Meta {
	m := Meta{
		Library: md[metaLibrary], Kind: md[metaTitleKind],
		Dataset: md[MetaDataset], DatasetVersion: md[MetaDatasetVersion],
		Universe: md[metaUniverse], Params: md[metaParams], Encoder: md[metaEncoder],
	}
	m.Titles, _ = strconv.Atoi(md[metaTitles])
	m.Judged, _ = strconv.ParseBool(md[metaJudged])
	m.People, _ = strconv.Atoi(md[metaJudgedPeople])
	if ms, err := strconv.ParseInt(md[metaBuilt], 10, 64); err == nil {
		m.Built = time.UnixMilli(ms).UTC()
	}
	if day, err := time.Parse(time.DateOnly, md[MetaLastDay]); err == nil {
		m.LastDay = day
	}
	if q := md[metaQuality]; q != "" {
		if json.Unmarshal([]byte(q), &m.Quality) != nil {
			m.Quality = nil
		}
	}
	return m
}

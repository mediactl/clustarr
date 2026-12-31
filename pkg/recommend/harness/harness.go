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

// Package harness runs a person's turn with the model (the recommender
// design, 2026-12-16, §7.3): assemble a session through the media server's
// prompt, let the model explore with its tools under a budget, commit to a
// JSON schema that names only the titles shown, verify each pick with no
// model, and store the memory and the picks. A turn is a list of asks (§7.3);
// the top ask is built, near and far are added to Asks.
package harness

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/llm"
	"github.com/mediactl/clustarr/pkg/mcp/media"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/linear"
	"github.com/mediactl/clustarr/pkg/recommend/list"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
	"github.com/mediactl/clustarr/pkg/recommend/packet"
	"github.com/mediactl/clustarr/pkg/recommend/profile"
	"github.com/mediactl/clustarr/pkg/recommend/prompt"
	"github.com/mediactl/clustarr/pkg/recommend/serve"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
	"github.com/mediactl/clustarr/pkg/recommend/taste"
)

// The numbers of §7.4, defaults of the design.
const (
	// UpdateCalls and RebuildCalls are a turn's tool calls for each ask.
	UpdateCalls  = 3
	RebuildCalls = 6
	// TopUpAfter is how long the shelf stands with the model unreachable
	// before it is topped up from its window in score order (§9).
	TopUpAfter = 24 * time.Hour
	// LedgerEvery is how often the ledger is written again (§7.2).
	LedgerEvery = 7 * 24 * time.Hour
	// IgnoredAfter and IgnoredFinished are §7.1's: a title on the shelf for
	// 6 weeks while the person finished 8 other things is ignored.
	IgnoredAfter    = 42 * 24 * time.Hour
	IgnoredFinished = 8
	// MaxPerFranchise is the most titles of one franchise on a row.
	MaxPerFranchise = 3
	// MaxReasonWords is a reason's length.
	MaxReasonWords = 25
	// ExploreTokens and CommitTokens bound one model request: reasoning and
	// answer.
	ExploreTokens = 4000
	CommitTokens  = 8000
)

// Model is the language model: *llm.Client.
type Model interface {
	Chat(ctx context.Context, req llm.Chat) (llm.Answer, error)
}

// Profiles works a person's taste out: *profile.Loader.
type Profiles interface {
	Load(ctx context.Context, account int64, now time.Time) (*profile.Profile, error)
}

// Harness runs turns. It holds no state between them.
type Harness struct {
	// Model is the agent's model, named ModelName; NewModel makes a
	// collection's own, when it names a URL or a model (nil uses Model).
	Model     Model
	ModelName string
	URL       string
	NewModel  func(url, name string) Model
	Profiles  Profiles
	Gateway   media.Gateway
	// Memory is clustarr-recommend-memory, Signals clustarr-recommend-signals
	// (read, for the other people of a shared shelf) and Picks
	// clustarr-recommend.
	Memory  memory.Store
	Signals events.KV
	Picks   events.KV
	// Lists is clustarr-recommend-lists, read: where a person has a list that
	// orders the shelf (list.Orders), it alone orders their Top picks
	// (readList). Nil is no lists.
	Lists events.KV
	// Libraries holds each library's current model, which says what stands
	// beside a title (serve.Near); nil is no models.
	Libraries Libraries
	// Form forms the rows of cols again after the packet's answer (packet.go):
	// the list task's forming. Nil leaves it to the next settle.
	Form func(ctx context.Context, account int64, cols []recommend.Declared) error
	// Context is the model's context in tokens (32768 when zero).
	Context int
	Clock   func() time.Time
}

func (h *Harness) now() time.Time {
	if h.Clock != nil {
		return h.Clock()
	}
	return time.Now()
}

// model is the model collection d asks for.
func (h *Harness) model(d recommend.Declared) (Model, string) {
	if h.NewModel == nil || (d.URL == "" && d.Model == "") {
		return h.Model, h.ModelName
	}
	url, name := d.URL, d.Model
	if url == "" {
		url = h.URL
	}
	if name == "" {
		name = h.ModelName
	}
	return h.NewModel(url, name), name
}

// Run is one turn. A model that cannot be reached leaves each shelf as it
// stands and is an error, so the task is tried again; on the last delivery
// (last) it is topped up as §9 says and the turn is done.
func (h *Harness) Run(ctx context.Context, turn recommend.Turn, last bool) (err error) {
	if turn.Packet {
		return h.runPacket(ctx, turn, last)
	}
	ctx, span := tracing.Start(logging.Subsystem(ctx, "recommend.agent"), "recommend.harness.Run")
	began := h.now()
	// made counts the shelves the turn stored; stood says one of them was
	// stored with no answer from the model, on the last delivery.
	var (
		made  int
		stood bool
		thin  bool
	)
	defer func() {
		tracing.RecordError(span, err)
		span.End()
		outcome := "done"
		switch {
		case err != nil && made > 0:
			outcome = "partial"
		case err != nil:
			outcome = "failed"
		case stood:
			outcome = "fallback"
		case thin:
			outcome = "thin"
		}
		metrics.RecommendTurnsTotal.WithLabelValues(turn.Kind, outcome).Inc()
	}()
	if turn.Kind != recommend.TurnUpdate && turn.Kind != recommend.TurnRebuild {
		return events.Discard("unknown turn", fmt.Errorf("turn kind %q", turn.Kind))
	}
	log := logging.FromContext(ctx).With("account", turn.Account, "turn", turn.Kind)
	p, err := h.Profiles.Load(ctx, turn.Account, began)
	if err != nil {
		return fmt.Errorf("recommend: the taste of %d: %w", turn.Account, err)
	}
	var errs []error
	asked := map[string]bool{}
	for _, d := range turn.Collections {
		if !slices.Contains(d.Accounts, turn.Account) {
			continue
		}
		// A shelf for several people is the turn of its first person's.
		if len(d.Accounts) > 1 && slices.Min(d.Accounts) != turn.Account {
			continue
		}
		c, err := h.newCase(ctx, turn, d, p, last)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", d.Name, err))
			continue
		}
		c.thin = Thin(p)
		thin = thin || c.thin
		err = c.run(ctx)
		// Where the person's list orders the shelf, the model's say in its
		// Top picks and panels is the packet's.
		if c.listed != nil && !c.thin && !asked[libraryOf(d)] {
			asked[libraryOf(d)] = true
			err = errors.Join(err, h.askPacket(ctx, p, c.listed, ofLibrary(turn, d), false))
		}
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			log.WarnContext(ctx, "recommend: a shelf was not made", "collection", d.Name, "err", err)
			errs = append(errs, fmt.Errorf("%s: %w", d.Name, err))
			continue
		}
		made++
		stood = stood || c.stood
	}
	return errors.Join(errs...)
}

// Case is one person's shelf in one turn: everything an ask reads and the
// change it makes.
type Case struct {
	h    *Harness
	turn recommend.Turn
	d    recommend.Declared
	p    *profile.Profile
	last bool
	now  time.Time

	model     Model
	modelName string

	// mem is the memory as the turn opened, with the feedback applied.
	mem memory.Record
	// kept is Top picks as it stands after the watched and the ignored left.
	kept []memory.Pick
	// listed is the person's list for the shelf's library, nil for none, and
	// claim the Top picks the list task wrote from it.
	listed *list.Record
	claim  []recommend.Pick
	// standing is Top picks a list made and no list orders any longer, which
	// the rows leave alone until the turn has chosen its own.
	standing []recommend.Pick
	// answer is the model's standing answer for the list, which the rows cut
	// from it are formed under.
	answer map[string]packet.Change
	// feedback is what became of earlier picks, for the model.
	feedback string
	// others are the titles the other people of a shared shelf touched.
	others map[string]bool
	// shared says the shelf is for several people: no notes are revised.
	shared bool

	shown *media.Shown
	// change is what the turn writes.
	change change
	// tools, tokens and began are the turn's journal.
	tools, tokens int
	began         time.Time
	// journaled* are the totals the last journal entry of the collection
	// had, so the next carries only what happened since; counted says what
	// Top picks lost to watching was counted.
	journaledAt                     time.Time
	journaledTools, journaledTokens int
	counted                         bool
	candidates                      map[string]bool

	// unknown is unknownTitles, made on first use.
	unknown []namedTitle
	// thin says the person has too little history to be asked about.
	thin bool
	// stood says the model could not answer on the last delivery: the shelf
	// was stored as it stands, or topped up from its window.
	stood bool
	// asking is the ask in hand; near is the rows the near ask orders,
	// formed once for the turn.
	asking string
	near   *nearPlan
}

func (h *Harness) newCase(ctx context.Context, turn recommend.Turn, d recommend.Declared, p *profile.Profile, last bool) (*Case, error) {
	now := h.now()
	mem, _, err := h.Memory.Read(ctx, turn.Account)
	if err != nil {
		return nil, err
	}
	mem.Account = turn.Account
	c := &Case{h: h, turn: turn, d: d, p: p, last: last, now: now, began: now, mem: mem, shown: &media.Shown{}, shared: len(d.Accounts) > 1}
	c.model, c.modelName = h.model(d)
	c.change.uid = d.UID
	if c.shared {
		c.others = map[string]bool{}
		for _, a := range d.Accounts {
			if a == turn.Account {
				continue
			}
			rec, ok, err := signals.Read(ctx, h.Signals, a)
			if err != nil {
				return nil, err
			}
			if ok {
				for _, e := range rec.Entries {
					if e.Touched() {
						c.others[e.ID] = true
					}
				}
			}
		}
	}
	c.candidates = map[string]bool{}
	for _, id := range p.Candidates(d.Section, d.Kind) {
		if !c.others[id] {
			c.candidates[id] = true
		}
	}
	c.kept, c.feedback = c.change.feedback(p, mem, d, c.candidates, now)
	c.change.apply(&c.mem, now)
	if err := c.readList(ctx); err != nil {
		return nil, err
	}
	if c.listed == nil {
		cur, err := c.current(ctx)
		if err != nil {
			return nil, err
		}
		if madeByList(cur.Picks) {
			// Every place is open: none of the list's picks is kept or shown
			// to the model as the shelf it has.
			c.change.stale, c.standing, c.kept = true, cur.Picks, nil
			delete(c.mem.Rows[d.UID], "top")
		}
	}
	// The ledger is written again weekly, and on a rebuild (§7.2); between
	// the model is shown the one it was.
	if c.mem.Ledger == "" || turn.Kind == recommend.TurnRebuild || now.Sub(c.mem.LedgerAt) >= LedgerEvery {
		c.change.ledger, c.change.ledgerAt = p.Ledger(), now
		c.mem.Ledger, c.mem.LedgerAt = c.change.ledger, now
	}
	return c, nil
}

// Libraries gives a Plex library's current model, nil for none.
type Libraries interface {
	Model(library string) *linear.Model
}

// beside are the titles beside id in the model of its library, through the
// person's view as it stands; none where serve.Beside gives none.
func (c *Case) beside(id string) []string {
	if c.h.Libraries == nil {
		return nil
	}
	t, ok := c.p.Title(id)
	if !ok {
		return nil
	}
	rec := c.p.Record()
	v := serve.View{Signals: &rec, Title: c.p.Title, Passed: c.mem.IsPassed}
	return serve.IDs(serve.Beside(c.h.Libraries.Model(t.Section), v, t.Section, id, 0))
}

// person is what the media server reads, with the memory as the turn is
// working it.
func (c *Case) person() media.Person {
	// The titles of every library the person's collections are in, so a
	// search of the other kind is answered from the server too.
	var titles []recommend.Title
	type lib struct {
		section string
		kind    recommend.Kind
	}
	done := map[lib]bool{{c.d.Section, c.d.Kind}: true}
	titles = append(titles, c.p.Titles(c.d.Section, c.d.Kind)...)
	for _, d := range c.turn.Collections {
		if l := (lib{d.Section, d.Kind}); !done[l] && slices.Contains(d.Accounts, c.turn.Account) {
			done[l] = true
			titles = append(titles, c.p.Titles(d.Section, d.Kind)...)
		}
	}
	p := media.Person{
		Taste: c.p, Signals: c.p.Record(), Memory: c.mem,
		Titles:   titles,
		Ledger:   c.mem.Ledger,
		Habits:   habitsText(c.p.Habits()),
		Declared: []recommend.Declared{c.d},
		Beside:   c.beside,
	}
	if c.asking == media.AskNear {
		if plan := c.plan(); plan != nil {
			p.Near, p.Recent = plan.askedRows(), plan.res.Recent
		}
	}
	if c.asking == media.AskFar {
		p.Far = c.farSources()
	}
	return p
}

// run makes each ask the turn calls for, in order, and stores what they
// decided.
func (c *Case) run(ctx context.Context) error {
	if c.thin {
		return c.runThin(ctx)
	}
	var errs []error
	asked := 0
	for _, ask := range Asks {
		// A shelf the list orders is not explored for: its Top picks and
		// panels are the list's and the packet's. Up next's order and
		// Something different stay the model's own asks.
		if c.listed != nil && ask.Name == media.AskTop {
			continue
		}
		if !ask.When(c) {
			continue
		}
		asked++
		began := c.h.now()
		err := c.ask(ctx, ask)
		metrics.RecommendAskSeconds.WithLabelValues(ask.Name).Observe(c.h.now().Sub(began).Seconds())
		if err != nil {
			errs = append(errs, fmt.Errorf("%s ask: %w", ask.Name, err))
			if errors.Is(err, llm.ErrUnavailable) || errors.Is(err, llm.ErrRefused) {
				break
			}
		}
	}
	if asked == 0 {
		// Nothing was asked: no place is open and nothing changed; the
		// feedback is still stored.
		return c.store(ctx)
	}
	if len(errs) > 0 {
		return c.unanswered(ctx, errors.Join(errs...))
	}
	return nil
}

// unanswered is a model that could not answer: the shelf stands, less what
// was watched, and the memory still learns what became of earlier picks.
// On the last delivery, and when the shelf is empty or 24 hours old, it is
// topped up from its window in score order with no reasons (§9, §12).
func (c *Case) unanswered(ctx context.Context, cause error) error {
	log := logging.FromContext(ctx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if !c.last {
		_ = c.store(ctx)
		return cause
	}
	log.WarnContext(ctx, "recommend: the model could not answer; the shelf stands", "collection", c.d.Name, "err", cause)
	c.stood = true
	cur, err := c.current(ctx)
	if err != nil {
		return err
	}
	if len(cur.Picks) == 0 || c.now.Sub(cur.BuiltAt) >= TopUpAfter {
		c.change.top = c.topUp()
		c.change.hasTop, c.change.chose, c.change.fallback = true, true, true
		return c.store(ctx)
	}
	return c.store(ctx)
}

// habitsText is §4.6 as text.
func habitsText(h taste.Habits) string {
	var lines []string
	shares := func(label string, ns []taste.NamedShare) {
		if len(ns) == 0 {
			return
		}
		var parts []string
		for _, n := range ns[:min(len(ns), 6)] {
			parts = append(parts, fmt.Sprintf("%s %d%%", n.Name, int(n.Share*100+0.5)))
		}
		lines = append(lines, label+": "+strings.Join(parts, ", "))
	}
	shares("Genres", h.Genres)
	shares("Decades", h.Decades)
	shares("Original languages", h.Languages)
	lines = append(lines, fmt.Sprintf("Films %d%%, series %d%% of what they like.", int(h.MovieShare*100+0.5), int((1-h.MovieShare)*100+0.5)))
	if h.WeeknightMinutes > 0 || h.WeekendMinutes > 0 {
		lines = append(lines, fmt.Sprintf("Usual length of a film they finish: %d minutes on weeknights, %d at weekends.", h.WeeknightMinutes, h.WeekendMinutes))
	}
	if h.TopCertification != "" {
		lines = append(lines, "Highest certification they have finished three times: "+h.TopCertification+".")
	}
	if h.Ratings > 0 {
		lines = append(lines, fmt.Sprintf("They rated %d titles, centre %.1f.", h.Ratings, h.Centre))
	}
	if h.ShelfPicked > 0 {
		lines = append(lines, fmt.Sprintf("Of %d titles once picked for them they went on to watch %d.", h.ShelfPicked, h.ShelfWatched))
	}
	if len(lines) == 0 {
		return "No habits yet."
	}
	return strings.Join(lines, "\n")
}

// promptVersion and tasteVersion are what a shelf's answer is keyed on.
func versions() (string, string) { return prompt.Version, taste.TasteVersion }

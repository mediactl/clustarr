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

package harness

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/llm"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/list"
	"github.com/mediactl/clustarr/pkg/recommend/packet"
	"github.com/mediactl/clustarr/pkg/recommend/profile"
)

// The packet's ask (the recommendation engine design, ADR-0034, section 8):
// one request with no tools and no thinking, about a list the engine has
// already shown. Nothing waits on it: a model that is down, slow or answers
// badly leaves the engine's order and reasons by template. Nothing of the
// packet, the person's profile or a title is logged or put on a span.

// packetTokens bounds the reply: 25 moves with a reason each are about 700
// tokens (measured: 649).
const packetTokens = 3000

// settleWait is how long a packet's turn is handed back for while the list
// of its settle is not written.
const settleWait = time.Minute

// errFloor is a packet that may not be asked about yet, and errUnsettled one
// whose settle has written no list yet.
var (
	errFloor     = errors.New("recommend: the model was asked about this library lately")
	errUnsettled = errors.New("recommend: the list of the settle is not written yet")
)

// libraryOf tells one library of a person's from another.
func libraryOf(d recommend.Declared) string { return string(d.Kind) + "/" + d.Section }

// ofLibrary are the turn's collections of d's library that one person's list
// orders, d among them: the rows one answer is applied to.
func ofLibrary(turn recommend.Turn, d recommend.Declared) []recommend.Declared {
	var out []recommend.Declared
	for _, c := range turn.Collections {
		if libraryOf(c) == libraryOf(d) && !c.Prompted() && len(c.Accounts) == 1 && c.Accounts[0] == turn.Account {
			out = append(out, c)
		}
	}
	return out
}

// runPacket is a turn that is the packet's ask alone. Inside the floor it is
// asked for again when the floor ends, and while a list is older than the
// turn's settle it is asked for again in settleWait, except on the last
// delivery: that one asks about the list that stands, so that a settle that
// never succeeds holds no place for ever.
func (h *Harness) runPacket(ctx context.Context, turn recommend.Turn, last bool) error {
	ctx = logging.Subsystem(ctx, "recommend.agent")
	if h.Lists == nil {
		return nil
	}
	p, err := h.Profiles.Load(ctx, turn.Account, h.now())
	if err != nil {
		return fmt.Errorf("recommend: the taste of %d: %w", turn.Account, err)
	}
	if Thin(p) {
		return nil
	}
	var errs []error
	asked := map[string]bool{}
	for _, d := range turn.Collections {
		if asked[libraryOf(d)] || len(d.Accounts) != 1 || d.Accounts[0] != turn.Account {
			continue
		}
		rec, ok, err := list.Read(ctx, h.Lists, turn.Account, d.Section)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !last && !turn.Settled.IsZero() && (!ok || rec.BuiltAt.Before(turn.Settled)) {
			errs = append(errs, events.Retry(settleWait, errUnsettled))
			continue
		}
		if !ok || rec.Kind != d.Kind || !list.Orders(d, rec) {
			continue
		}
		asked[libraryOf(d)] = true
		err = h.askPacket(ctx, p, &rec, ofLibrary(turn, d), !last)
		if err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// PacketOf is the packet of a person's list as their taste stands: what the
// list task compares with the answered one and the ask sends.
func PacketOf(p *profile.Profile, rec list.Record) packet.Packet {
	return packet.Build(packet.Input{
		List: rec, Signals: p.Record(), Title: p.Title, Library: p.Titles(rec.Library, rec.Kind),
	})
}

// askPacket asks the model about rec, for the collections cols of its
// library, the first of which names the model, unless its packet is the one
// already answered. At most one ask in packet.Floor for a person and library: inside
// it, wait asks the bus to hand the turn back when it ends.
func (h *Harness) askPacket(ctx context.Context, p *profile.Profile, rec *list.Record, cols []recommend.Declared, wait bool) error {
	pk := PacketOf(p, *rec)
	if len(pk.Candidates) == 0 {
		return nil
	}
	digest := pk.Digest()
	answer, _, err := packet.Read(ctx, h.Lists, rec.Account, rec.Library)
	if err != nil {
		return err
	}
	if answer.Digest == digest {
		if !answer.Unformed {
			return nil
		}
		// An earlier delivery stored this answer and its forming failed.
		return h.formAnswer(ctx, answer, cols)
	}
	if left := packet.Floor - h.now().Sub(answer.Asked); left > 0 {
		if wait {
			return events.Retry(time.Duration(math.Ceil(left.Seconds()))*time.Second, errFloor)
		}
		return nil
	}

	ctx, span := tracing.Start(ctx, "recommend.harness.Packet")
	defer span.End()
	log := logging.FromContext(ctx).With("account", rec.Account, "library", rec.Library)
	model, name := h.model(cols[0])
	began := h.now()
	ans, err := model.Chat(ctx, llm.Chat{
		Messages: []llm.ChatMessage{
			{Role: llm.RoleSystem, Content: packet.Instructions},
			{Role: llm.RoleUser, Content: string(pk.Bytes())},
		},
		SchemaName: packet.SchemaName, Schema: packet.Schema(), MaxTokens: packetTokens, NoThinking: true,
	})
	metrics.RecommendAskSeconds.WithLabelValues("packet").Observe(h.now().Sub(began).Seconds())
	metrics.RecommendTokensTotal.WithLabelValues("prompt").Add(float64(ans.Usage.PromptTokens))
	metrics.RecommendTokensTotal.WithLabelValues("completion").Add(float64(ans.Usage.CompletionTokens))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var moves []packet.Move
	if err == nil {
		moves, err = packet.Parse([]byte(ans.Content))
	}
	answer.Account, answer.Library, answer.Asked = rec.Account, rec.Library, h.now().UTC()
	if err != nil {
		// Only the class of the failure: a server's refusal may quote the
		// request, which holds the person's profile.
		class := "unavailable"
		switch {
		case errors.Is(err, llm.ErrRefused):
			class = "refused"
		case errors.Is(err, llm.ErrBadAnswer), errors.Is(err, packet.ErrReply):
			class = "bad answer"
		}
		tracing.RecordError(span, errors.New("recommend: the packet was not answered: "+class))
		log.WarnContext(ctx, "recommend: the packet was not answered; the list's order stands", "why", class)
		// The answer that stood stands; only the floor moves.
		return packet.Put(ctx, h.Lists, answer)
	}
	answer.Digest, answer.Model, answer.Titles = digest, name, h.checkedReasons(p, cols[0], pk, pk.Changes(moves))
	answer.Unformed = h.Form != nil
	if err := packet.Put(ctx, h.Lists, answer); err != nil {
		return err
	}
	ordered, marks := packet.Apply(rec.Entries, answer.Titles, func(id string) string {
		t, _ := p.Title(id)
		return t.Franchise
	})
	kept := map[string]bool{}
	for _, e := range ordered {
		kept[e.ID] = true
	}
	for _, e := range rec.Entries[:min(len(rec.Entries), packet.Head)] {
		if kept[e.ID] {
			metrics.RecommendPacketMoves.WithLabelValues().Observe(math.Abs(float64(marks[e.ID].Moved)))
		}
	}
	log.InfoContext(ctx, "recommend: a packet was answered", "moves", len(answer.Titles))
	return h.formAnswer(ctx, answer, cols)
}

// formAnswer forms cols again under the stored answer and notes that it is
// done.
func (h *Harness) formAnswer(ctx context.Context, answer packet.Answer, cols []recommend.Declared) error {
	if h.Form == nil {
		return nil
	}
	if err := h.Form(ctx, answer.Account, cols); err != nil {
		return err
	}
	answer.Unformed = false
	return packet.Put(ctx, h.Lists, answer)
}

// checkedReasons holds each reason of a packet's answer to what the exploring
// turn holds one to (cleanReason), the candidate's own because and by being
// what was shown of it. A refused reason is blank: the move stands, and the
// engine's reason shows.
func (h *Harness) checkedReasons(p *profile.Profile, d recommend.Declared, pk packet.Packet, changes map[string]packet.Change) map[string]packet.Change {
	c := &Case{h: h, p: p, d: d}
	for id, ch := range changes {
		cand, ok := pk.Candidate(id)
		if ch.Reason == "" || !ok {
			continue
		}
		people := map[string]bool{}
		for _, n := range cand.By {
			people[strings.ToLower(n)] = true
		}
		ch.Reason = c.checkReason(id, ch.Reason, people, cand.Because)
		changes[id] = ch
	}
	return changes
}

// Package tools is primogen's MCP surface: the server, its instructions and
// its tools, the same for the hosted endpoint, stdio and `primogen query`.
package tools

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lionel-panhaleux/primogen/internal/bundle"
)

const ServerDescription = "VTES councilor: official card texts and rulings, rules evidence, deck analysis and tournament meta. Public tools need no sign-in; VEKN Archon sign-in adds standings, player ratings and full-field meta."

const instructions = `Primogen grounds Vampire: The Eternal Struggle (VTES) answers. Never state card texts, rulings, rules or meta from memory: call vtes_cards for cards, vtes_rules_case for rules questions, vtes_deck for decklists or drafts, vtes_card_stats before advising a card, vtes_meta for meta claims, vtes_events for tournaments, rankings, members, leagues and community links, and vtes_guide for theory, modules, terms and examples. Public tools need no sign-in.

For rules questions, quote what the tools return and cite their links (each item carries its authority and its link). When the result says no ruling covers a point, search vtes_rulings_archive (the card's name, directors only) before calling it unsettled: a sitting rules director's reply settles it, even one whose own words name no card. Only when nothing does, say the point is unsettled rather than filling the gap.

When VEKN Archon sign-in would add data (full-field meta, tournament standings, player ratings, member records or published Archon decks), answer with what public data covers first and offer sign-in, naming what it adds.

When the user says an answer was wrong, offer to report it with vtes_feedback.`

// The bounds of a result, in characters: under the 50,000 past which Claude
// Code saves a result to a file and, detailed, about 20,000 tokens.
const (
	budget       = 40000
	detailBudget = 80000
)

// Live is the data the tools serve. A call reads one snapshot, so a swap lands
// between two calls.
type Live struct {
	p       atomic.Pointer[data]
	archive atomic.Pointer[archiveSearch]
	archon  atomic.Pointer[Archon]
	// LoadArchive fetches the archive on first use, for a server not handed one.
	LoadArchive func(context.Context) (*bundle.Archive, error)
	// Sites replaces "https:/" before a deckbuilder's host, for the tests.
	Sites string
	// File files a user's report; nil, the tool refuses.
	File     Filer
	loading  sync.Mutex
	amaranth struct {
		sync.Mutex
		names   map[string]string
		fetched time.Time
	}
}

type data struct {
	b     *bundle.Bundle
	ix    *cardIndex
	rules *rulesIndex
	byID  map[int]*bundle.Card
	decks map[string]*bundle.Deck
	rel   *bundle.Relatives

	measuresOnce sync.Once
	measures     map[string]*measures // of the window's decks, by id

	windowOnce sync.Once
	windowPlay map[string]int     // the window's decks playing each card, by feature
	windowRare map[string]float64 // each window deck's share of rarely played copies, by id
	newSince   string             // the date from which a card is new

	metaOnce sync.Once
	metaData *metaData
}

func NewLive(b *bundle.Bundle) *Live {
	l := &Live{}
	l.Swap(b)
	return l
}

func (l *Live) Swap(b *bundle.Bundle) {
	ix := newCardIndex(b.Cards)
	d := &data{b: b, ix: ix, rules: newRulesIndex(b, ix), byID: map[int]*bundle.Card{}, decks: map[string]*bundle.Deck{}}
	for i := range b.Cards {
		d.byID[b.Cards[i].ID] = &b.Cards[i]
	}
	for i := range b.Decks {
		d.decks[b.Decks[i].ID] = &b.Decks[i]
	}
	d.rel = bundle.NewRelatives(b)
	l.p.Store(d)
}

func (l *Live) Bundle() *bundle.Bundle { return l.p.Load().b }

// Version is the binary's module version, "dev" when it has none.
func Version() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "dev"
}

func NewServer(l *Live) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{
		Name:        "primogen",
		Title:       "Primogen",
		Description: ServerDescription,
		Version:     Version(),
		WebsiteURL:  "https://mcp.krcg.org",
		Icons: []mcp.Icon{{
			Source:   "https://mcp.krcg.org/icon.svg",
			MIMEType: "image/svg+xml",
			Sizes:    []string{"any"},
		}},
	}, &mcp.ServerOptions{
		Instructions: instructions,
		Capabilities: &mcp.ServerCapabilities{
			Tools:   &mcp.ToolCapabilities{},
			Prompts: &mcp.PromptCapabilities{},
		},
	})
	addCards(s, l)
	addCase(s, l)
	addRules(s, l)
	addArchive(s, l)
	addDeck(s, l)
	addStats(s, l)
	addMeta(s, l)
	addEvents(s, l)
	addGuide(s, l)
	addFeedback(s, l)
	addPrompts(s)
	return s
}

func addPrompts(s *mcp.Server) {
	s.AddPrompt(&mcp.Prompt{
		Name:        "rules",
		Title:       "VTES rules question",
		Description: "Answer a VTES rules question grounded in official card texts, rulings, rules sections and archive posts.",
		Arguments: []*mcp.PromptArgument{
			{Name: "question", Description: "The VTES rules question to answer", Required: true},
		},
	}, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		q := strings.TrimSpace(req.Params.Arguments["question"])
		if q == "" {
			return nil, errors.New("question is required")
		}
		return &mcp.GetPromptResult{
			Description: "Grounded VTES rules answer",
			Messages: []*mcp.PromptMessage{{
				Role: "user",
				Content: &mcp.TextContent{
					Text: fmt.Sprintf("Answer this VTES rules question using primogen: %s\n\n"+
						"Call vtes_rules_case first with the question and any cards involved. Quote the official card texts, rulings and rules sections returned, and cite their links. "+
						"If no ruling settles a point, search vtes_rulings_archive (directors: true) before calling it unsettled.", q),
				},
			}},
		}, nil
	})

	s.AddPrompt(&mcp.Prompt{
		Name:        "deck",
		Title:       "VTES deck review",
		Description: "Analyze a VTES decklist, deck link, TWDA id or draft and suggest improvements.",
		Arguments: []*mcp.PromptArgument{
			{Name: "deck", Description: "Decklist text, TWDA id, or deck link (VDB, VTES Decks, Amaranth, Archon)", Required: true},
			{Name: "goal", Description: "Optional goal, meta context or constraint for the deck"},
		},
	}, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		dk := strings.TrimSpace(req.Params.Arguments["deck"])
		if dk == "" {
			return nil, errors.New("deck is required")
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Analyze and advise on this VTES deck using primogen:\n\n%s\n", dk)
		if goal := strings.TrimSpace(req.Params.Arguments["goal"]); goal != "" {
			fmt.Fprintf(&b, "\nGoal / context: %s\n", goal)
		}
		b.WriteString("\nCall vtes_deck first (use draft: true if this is a partial idea rather than a full list), call vtes_card_stats before recommending card swaps, and follow the procedures returned.")
		return &mcp.GetPromptResult{
			Description: "Grounded VTES deck review",
			Messages: []*mcp.PromptMessage{{
				Role:    "user",
				Content: &mcp.TextContent{Text: b.String()},
			}},
		}, nil
	})

	s.AddPrompt(&mcp.Prompt{
		Name:        "meta",
		Title:       "VTES meta overview",
		Description: "Summarize the current VTES tournament meta from TWDA winners (and full-field Archon data when signed in).",
		Arguments: []*mcp.PromptArgument{
			{Name: "scope", Description: "Optional scope: country, continent, timeframe or archetype"},
		},
	}, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		scope := strings.TrimSpace(req.Params.Arguments["scope"])
		msg := "Summarize the current VTES tournament meta using primogen. Call vtes_meta and follow the meta-reading procedure returned."
		if scope != "" {
			msg = fmt.Sprintf("Summarize the VTES tournament meta for %s using primogen. Call vtes_meta with the matching filter or archetype and follow the meta-reading procedure returned.", scope)
		}
		return &mcp.GetPromptResult{
			Description: "Grounded VTES meta overview",
			Messages: []*mcp.PromptMessage{{
				Role:    "user",
				Content: &mcp.TextContent{Text: msg},
			}},
		}, nil
	})
}

// Call runs one tool through an in-memory session, as `primogen query` does,
// and returns the text the model would read.
func Call(ctx context.Context, s *mcp.Server, tool string, args map[string]any) (string, error) {
	serverEnd, clientEnd := mcp.NewInMemoryTransports()
	ss, err := s.Connect(ctx, serverEnd, nil)
	if err != nil {
		return "", err
	}
	defer ss.Close()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "primogen-query"}, nil).Connect(ctx, clientEnd, nil)
	if err != nil {
		return "", err
	}
	defer cs.Close()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		return "", err
	}
	var out strings.Builder
	for _, c := range res.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			out.WriteString(t.Text)
		}
	}
	if res.IsError {
		return "", errors.New(out.String())
	}
	return out.String(), nil
}

// DataLine dates what an answer was read from.
func DataLine(b *bundle.Bundle) string {
	parts := make([]string, 0, len(b.Sources))
	for _, s := range b.Sources {
		parts = append(parts, s.Name+" "+s.Version)
	}
	return fmt.Sprintf("Data: %s; bundle built %s.", strings.Join(parts, "; "), b.Built.Format(time.DateOnly))
}

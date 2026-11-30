package tools

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lionel-panhaleux/primogen/internal/bundle"
)

type caseInput struct {
	Question string   `json:"question"`
	Cards    []string `json:"cards,omitempty"`
	Detail   bool     `json:"detail,omitempty"`
}

var caseSchema = &jsonschema.Schema{
	Type: "object",
	Properties: map[string]*jsonschema.Schema{
		"question": {Type: "string", Description: "the rules question, as the player asked it"},
		"cards": {
			Type: "array", Items: &jsonschema.Schema{Type: "string"},
			Description: "every card the question involves, in English or translated, exact or approximate; at most 10. Given none, the cards the question names are found; given some, the others it names are only suggested",
		},
		"detail": {Type: "boolean", Description: "every ruling's original post, longer, and more sections, as far as the result's size allows"},
	},
	Required: []string{"question"},
}

// casePack is what one question gathers, before it is written.
type casePack struct {
	d        *data
	question string
	q        map[string]float64
	cards    []*bundle.Card
	notes    []string // how the names resolved
	detail   bool
	// posts holds the rulings whose original posts the pack may quote, best first.
	posts []*bundle.Ruling
	// directorPosts are the rules directors' posts on these cards, best first
	// (pair posts before single-card posts), within their caps; pairPosts and
	// singlePosts count them all; archiveErr says why the archive was not searched.
	directorPosts []directorPost
	pairPosts     map[[2]*bundle.Card]int
	singlePosts   map[*bundle.Card]int
	archiveErr    error
}

type directorPost struct {
	post   bundle.Post
	pairs  [][2]*bundle.Card // the pairs it names (or {c, c} for a card asked alone)
	single []*bundle.Card    // on multi-card queries, the card(s) it names when it matches no pair
	asked  bool              // named only by the question it answers, quoted first
	// before says where the question comes from when the reply quotes none
	before string
}

// cards answers the question's cards a post names, in the question's order.
func (dp directorPost) cards(all []*bundle.Card) []*bundle.Card {
	return slices.DeleteFunc(slices.Clone(all), func(c *bundle.Card) bool {
		return !slices.ContainsFunc(dp.pairs, func(pair [2]*bundle.Card) bool { return pair[0] == c || pair[1] == c }) &&
			!slices.Contains(dp.single, c)
	})
}

func addCase(s *mcp.Server, l *Live) {
	mcp.AddTool(s, &mcp.Tool{
		Name:  "vtes_rules_case",
		Title: "VTES rules question",
		Description: "Call first for any Vampire: The Eternal Struggle (VTES) rules question: never answer one from memory. " +
			"Give the question and the cards involved; returns in one call the evidence that settles it: each card's official text and " +
			"a breakdown of its effects, timing and limits, every ruling with the rules director's original post, the rulings naming these cards " +
			"together, the rules directors' uncited posts on them, the governing sections of the rulebook and the advanced rules, " +
			"what no source covers, and how to answer.",
		InputSchema: caseSchema,
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, DestructiveHint: new(false), IdempotentHint: true, OpenWorldHint: new(false)},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in caseInput) (*mcp.CallToolResult, any, error) {
		if strings.TrimSpace(in.Question) == "" || len(in.Cards) > maxNames || slices.ContainsFunc(in.Cards, func(n string) bool { return bundle.Fold(n) == "" }) {
			return nil, nil, fmt.Errorf(`give the question and at most %d non-empty card names, e.g. {"question": "Can I play Freak Drive after The Kiss of Ra?", "cards": ["Freak Drive", "The Kiss of Ra"]}`, maxNames)
		}
		p := newCasePack(l.p.Load(), in)
		if len(p.cards) > 0 {
			if as, err := l.archiveFor(ctx); err != nil {
				p.archiveErr = err
			} else {
				p.chooseDirectorPosts(as)
			}
		}
		return text(p.write()), nil, nil
	})
}

func newCasePack(d *data, in caseInput) *casePack {
	p := &casePack{d: d, detail: in.Detail}
	var dropped []string
	add := func(cards []*bundle.Card) {
		for _, c := range cards {
			switch {
			case slices.Contains(p.cards, c):
			case len(p.cards) < maxNames:
				p.cards = append(p.cards, c)
			default:
				dropped = append(dropped, c.Name)
			}
		}
	}
	for _, name := range in.Cards {
		cards, note := d.ix.resolve(name, "vtes_rules_case")
		if note != "" {
			p.notes = append(p.notes, note)
		}
		add(cards)
	}
	cards, maybe := d.findCards(in.Question)
	var found []string
	for _, c := range cards {
		if !slices.Contains(p.cards, c) {
			found = append(found, c.Name)
			if len(in.Cards) == 0 {
				add([]*bundle.Card{c})
			}
		}
	}
	switch {
	case len(found) > 0 && len(in.Cards) == 0:
		p.notes = append(p.notes, fmt.Sprintf("Found in the question: %s. Pass the cards yourself in cards if another was meant.", strings.Join(found, "; ")))
	case len(found) > 0:
		p.notes = append(p.notes, fmt.Sprintf("The question also names %s, not in cards: call again with them in cards if they are meant.", strings.Join(found, "; ")))
	}
	maybe = slices.DeleteFunc(maybe, func(n string) bool {
		return slices.ContainsFunc(p.cards, func(c *bundle.Card) bool { return c.Name == n })
	})
	if len(maybe) > 0 {
		p.notes = append(p.notes, fmt.Sprintf("The question may also name %s: pass them in cards if meant.", strings.Join(maybe, "; ")))
	}
	if len(dropped) > 0 {
		p.notes = append(p.notes, fmt.Sprintf("Left out past the %d cards a call takes: %s.", maxNames, strings.Join(dropped, "; ")))
	}
	p.question = in.Question
	p.q = query(in.Question, 1, nil)
	for _, c := range p.cards {
		query(strings.Join(c.Types, " ")+" "+reDisciplines.ReplaceAllString(c.Text, "$2"), 0.15, p.q)
	}
	p.choosePosts()
	return p
}

// findCards answers the cards a text names, in its order: an English name,
// then, in the words no name took, the words opening or ending one printed
// name and no other, judged by their words that are no stopword; neither a
// game term nor players' shorthand nor a phrase the rulebook uses, a single
// word only capitalized and no word of the rulebook, a name in the possessive
// read without its 's.
// It answers apart, by name, the cards it may name: a single word opening a
// sentence, a capitalized phrase of the rulebook, a single word of a name
// beside another capitalized word, words opening or ending a few names, words
// of a name none capitalized.
func (d *data) findCards(text string) (found []*bundle.Card, maybe []string) {
	words := splitWords(text)
	taken := make([]bool, len(words))
	type hit struct {
		at    int
		cards []*bundle.Card // found
		names []string       // suggested
	}
	var hits []hit
	ends := func(w string, marks string) bool { return strings.ContainsAny(w[len(w)-1:], marks) }
	capitalized := func(w string) bool {
		w = cleanWord(w)
		return w != "" && unicode.IsUpper([]rune(w)[0]) && !stopwords[bundle.Fold(w)]
	}
	for pass, index := range []map[string][]*bundle.Card{d.ix.english, d.ix.part} {
		for i := 0; i < len(words); i++ {
			matched := 0
			for n := min(8, len(words)-i); n >= 1 && matched == 0; n-- {
				if slices.Contains(taken[i:i+n], true) {
					continue
				}
				parts := make([]string, n)
				for k := range n {
					parts[k] = cleanWord(words[i+k])
				}
				name := bundle.Fold(strings.Join(parts, " "))
				base := strings.TrimSuffix(name, "'s")
				cards := index[name]
				if cards == nil {
					cards = index[base]
				}
				if cards == nil || slices.Contains(parts, "") || d.rules.terms[name] || d.rules.terms[base] {
					continue
				}
				core := parts
				capital := unicode.IsUpper([]rune(parts[0])[0])
				names, within := []string{cards[0].Name}, []string(nil)
				if pass == 1 {
					core = slices.DeleteFunc(slices.Clone(parts), func(w string) bool { return stopwords[bundle.Fold(w)] })
					if w := bundle.Fold(core[0]); len(core) == 1 && (d.rules.terms[w] || d.rules.terms[strings.TrimSuffix(w, "'s")]) {
						continue
					}
					capital = slices.ContainsFunc(core, capitalized)
					names = nil
					for _, c := range cards {
						if !slices.Contains(names, c.PrintedName) {
							names = append(names, c.PrintedName)
						}
					}
					within = names
				}
				single := len(core) == 1
				opens := i == 0 || ends(words[i-1], ".!?:")
				// a single word beside another capitalized one is part of a name given whole
				inName := pass == 1 && single && (i > 0 && !ends(words[i-1], ".!?:,") && capitalized(words[i-1]) ||
					i+n < len(words) && !ends(words[i+n-1], ".!?:,") && capitalized(words[i+n]))
				prose := d.rules.inRulebook(name, within) || d.rules.inRulebook(base, within)
				if pass == 1 && single {
					w := bundle.Fold(core[0])
					prose = prose || d.rules.inRulebook(w, within) || d.rules.inRulebook(strings.TrimSuffix(w, "'s"), within)
				}
				matched = n
				switch {
				case single && !capital:
					matched = 0
				case pass == 1 && (prose || len(names) > maxSuggested):
					// prose, or naming none: no shorter part of these words is tried
				case single && opens, inName, len(names) > 1, prose, pass == 1 && !capital:
					if capital || pass == 1 {
						hits = append(hits, hit{at: i, names: names})
					}
				default:
					hits = append(hits, hit{at: i, cards: cards})
				}
			}
			for k := range matched {
				taken[i+k] = true
			}
			i += max(0, matched-1)
		}
	}
	slices.SortStableFunc(hits, func(a, b hit) int { return cmp.Compare(a.at, b.at) })
	for _, h := range hits {
		for _, c := range h.cards {
			if !slices.Contains(found, c) {
				found = append(found, c)
			}
		}
		for _, n := range h.names {
			if !slices.Contains(maybe, n) {
				maybe = append(maybe, n)
			}
		}
	}
	return found, maybe
}

// maxSuggested is the most names words opening or ending them suggest: words
// fitting more name none.
const maxSuggested = 4

// splitWords cuts a text into words, keeping the punctuation a card's name
// holds; cleanWord trims what may end a word but no name.
func splitWords(text string) []string {
	return strings.FieldsFunc(text, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("'’-.:,!?&", r)
	})
}

func cleanWord(w string) string { return strings.Trim(w, ".,:!?'’") }

// nameWords cuts a name as findCards cuts a text.
func nameWords(name string) []string {
	words := splitWords(name)
	for i, w := range words {
		words[i] = cleanWord(w)
	}
	return words
}

// choosePosts picks the rulings whose original posts the pack quotes: all in
// detail, else the ones naming another card of the question and the ones
// closest to its words.
func (p *casePack) choosePosts() {
	type cand struct {
		r     *bundle.Ruling
		score float64
	}
	var cands []cand
	for _, c := range p.cards {
		for i := range c.Rulings {
			cands = append(cands, cand{&c.Rulings[i], p.closeness(c, &c.Rulings[i])})
		}
	}
	slices.SortStableFunc(cands, func(a, b cand) int { return cmp.Compare(b.score, a.score) })
	for i, c := range cands {
		if p.detail || (i < 6 && c.score > 0) {
			p.posts = append(p.posts, c.r)
		}
	}
}

// closeness says how near a card's ruling is to the question: its words, and
// far more, another card of the question it names.
func (p *casePack) closeness(c *bundle.Card, r *bundle.Ruling) float64 {
	s := 0.0
	for _, t := range terms(reCardToken.ReplaceAllString(r.Text, "$1")) {
		s += p.q[t]
	}
	for _, other := range p.cards {
		if other != c && strings.Contains(r.Text, fmt.Sprintf("{%d|", other.ID)) {
			s += 100
		}
	}
	return s
}

// closest answers a card with only its n rulings closest to the question, in
// their order, and how many it left out; n 0 keeps them all.
func (p *casePack) closest(c *bundle.Card, n int) (*bundle.Card, int) {
	if n == 0 || len(c.Rulings) <= n {
		return c, 0
	}
	order := make([]int, len(c.Rulings))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int {
		return cmp.Compare(p.closeness(c, &c.Rulings[b]), p.closeness(c, &c.Rulings[a]))
	})
	keep := order[:n]
	slices.Sort(keep)
	short := *c
	short.Rulings = nil
	for _, i := range keep {
		short.Rulings = append(short.Rulings, c.Rulings[i])
	}
	return &short, len(c.Rulings) - n
}

// apart answers the pairs of the question's cards no ruling names together.
func (p *casePack) apart() [][2]*bundle.Card {
	var pairs [][2]*bundle.Card
	for i, a := range p.cards {
		for _, b := range p.cards[i+1:] {
			if !p.namedTogether(a, b) {
				pairs = append(pairs, [2]*bundle.Card{a, b})
			}
		}
	}
	return pairs
}

// searched answers what the archive is searched for: the pairs of the
// question's cards no ruling names together, or a card asked about alone,
// paired with itself.
func (p *casePack) searched() [][2]*bundle.Card {
	if len(p.cards) == 1 {
		return [][2]*bundle.Card{{p.cards[0], p.cards[0]}}
	}
	return p.apart()
}

// chooseDirectorPosts picks uncited posts by the rules director then sitting:
// first those whose own words or answered question name both cards of a pair
// searched within a few sentences, then (on multi-card queries) question-relevant
// single-card posts interleaved across the cards by closeness outside the card's
// own name. Closeness is to the question it answers and its own words around the
// names: a long post would otherwise hold every word.
func (p *casePack) chooseDirectorPosts(as *archiveSearch) {
	perThread, most := 4, 8
	if p.detail {
		perThread, most = 10, 25
	}
	spelled := map[*bundle.Card][]string{}
	naming := map[*bundle.Card]map[int]named{}
	pairsOf := map[int][][2]*bundle.Card{}
	singleOf := map[int][]*bundle.Card{}
	byOwn := map[int]bool{}
	p.pairPosts = map[[2]*bundle.Card]int{}
	p.singlePosts = map[*bundle.Card]int{}
	// a post a card's ruling cites is quoted there already
	cited := map[string]bool{}
	for _, c := range p.cards {
		spelled[c] = spellings(c)
		naming[c] = as.naming(spelled[c])
		for _, r := range c.Rulings {
			for _, ref := range r.References {
				cited[ref.Archive] = true
			}
		}
	}
	isCited := func(k int) bool {
		m := as.msgs[k]
		at := fmt.Sprintf("https://usenet.krcg.org/t/%s/#", m.thread.ID)
		id := m.thread.Messages[m.i].ID
		return cited[fmt.Sprintf("%sm%d", at, m.i)] || id != "" && cited[at+id]
	}
	for _, pair := range p.searched() {
		together := func(x, y string) bool {
			return x != "" && y != "" && closeTogether(x, spelled[pair[0]], spelled[pair[1]])
		}
		for k, a := range naming[pair[0]] {
			b, ok := naming[pair[1]][k]
			if !ok || isCited(k) {
				continue
			}
			own := together(a.own, b.own)
			if own || together(a.question, b.question) && (pair[0] == pair[1] || shownNames(as, k, pair, spelled)) {
				pairsOf[k] = append(pairsOf[k], pair)
				p.pairPosts[pair]++
				byOwn[k] = byOwn[k] || own
			}
		}
	}
	if len(p.cards) > 1 {
		for _, c := range p.cards {
			for k, a := range naming[c] {
				if isCited(k) || len(pairsOf[k]) > 0 {
					continue
				}
				singleOf[k] = append(singleOf[k], c)
				p.singlePosts[c]++
				byOwn[k] = byOwn[k] || a.own != ""
			}
		}
	}
	msg := func(k int) *bundle.Message { return &as.msgs[k].thread.Messages[as.msgs[k].i] }
	score := map[int]float64{}
	for k, pairs := range pairsOf {
		var needles []string
		for _, pair := range pairs {
			needles = append(needles, spelled[pair[0]]...)
			needles = append(needles, spelled[pair[1]]...)
		}
		q := questionOf(as.msgs[k].thread, as.msgs[k].i)
		seen := map[string]bool{}
		for _, t := range terms(around(q, needles, 1000) + "\n" + around(ownLines(msg(k).Body), needles, 1000)) {
			if !seen[t] {
				seen[t] = true
				score[k] += p.q[t]
			}
		}
	}
	for k, cards := range singleOf {
		var needles []string
		nameTerms := map[string]bool{}
		for _, c := range cards {
			for _, s := range spelled[c] {
				needles = append(needles, s)
				for _, t := range terms(s) {
					nameTerms[t] = true
				}
			}
		}
		q := questionOf(as.msgs[k].thread, as.msgs[k].i)
		seen := map[string]bool{}
		for _, t := range terms(around(q, needles, 1000) + "\n" + around(ownLines(msg(k).Body), needles, 1000)) {
			if !seen[t] && !nameTerms[t] {
				seen[t] = true
				score[k] += p.q[t]
			}
		}
	}
	order := slices.Sorted(maps.Keys(pairsOf))
	slices.SortStableFunc(order, func(a, b int) int {
		return cmp.Or(cmp.Compare(score[b], score[a]), strings.Compare(msg(b).Date, msg(a).Date))
	})
	if len(singleOf) > 0 {
		byCard := make([][]int, len(p.cards))
		for i, c := range p.cards {
			var ks []int
			for k, cards := range singleOf {
				if score[k] > 0 && slices.Contains(cards, c) {
					ks = append(ks, k)
				}
			}
			slices.SortStableFunc(ks, func(a, b int) int {
				return cmp.Or(cmp.Compare(score[b], score[a]), strings.Compare(msg(b).Date, msg(a).Date), cmp.Compare(a, b))
			})
			byCard[i] = ks
		}
		added := map[int]bool{}
		for round := 0; ; round++ {
			var tier []int
			for _, ks := range byCard {
				if round < len(ks) {
					tier = append(tier, ks[round])
				}
			}
			if len(tier) == 0 {
				break
			}
			slices.SortStableFunc(tier, func(a, b int) int {
				return cmp.Or(cmp.Compare(score[b], score[a]), strings.Compare(msg(b).Date, msg(a).Date), cmp.Compare(a, b))
			})
			for _, k := range tier {
				if !added[k] {
					added[k] = true
					order = append(order, k)
				}
			}
		}
	}
	inThread := map[*bundle.Thread]int{}
	for _, k := range order {
		m := as.msgs[k]
		if len(p.directorPosts) == most {
			break
		}
		if inThread[m.thread] == perThread {
			continue
		}
		inThread[m.thread]++
		dp := directorPost{post: bundle.Post{
			Link:   fmt.Sprintf("https://usenet.krcg.org/t/%s/#m%d", m.thread.ID, m.i),
			Thread: m.thread.Title, Author: msg(k).Author, Date: msg(k).Date, Body: msg(k).Body,
		}, pairs: pairsOf[k], single: singleOf[k], asked: !byOwn[k]}
		if dp.asked || quotesNone(m.thread, m.i) {
			var needles []string
			for _, c := range dp.cards(p.cards) {
				needles = append(needles, spelled[c]...)
			}
			qLimit, ownLimit := 450, 700
			if p.detail {
				qLimit, ownLimit = 0, 0
			}
			dp.post.Body, dp.before = answering(m.thread, m.i, needles, qLimit, ownLimit)
		}
		p.directorPosts = append(p.directorPosts, dp)
	}
}

// shownNames says whether the question a reply is shown after names both cards
// of a pair within a few sentences: a reply may answer several questions, each
// naming one.
func shownNames(as *archiveSearch, k int, pair [2]*bundle.Card, spelled map[*bundle.Card][]string) bool {
	m := as.msgs[k]
	body, before := answering(m.thread, m.i, append(slices.Clone(spelled[pair[0]]), spelled[pair[1]]...), 0, 0)
	q := unquote(body)
	if before != "" {
		q = questionOf(m.thread, m.i)
	}
	return closeTogether(bundle.Fold(prose(q)), spelled[pair[0]], spelled[pair[1]])
}

// spellings answers how a post may name a card, folded: its printed name or
// another English spelling, without its trademark or a closing parenthesis, a
// leading "the" optional, and the words before a comma ("Enzo Giovanni"), but
// not a single one: "Beast" or "Mercy" would be any post's.
func spellings(c *bundle.Card) []string {
	var names []string
	add := func(n string) {
		if n = bundle.Fold(n); n != "" && !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	for _, n := range append([]string{c.PrintedName}, c.Aliases...) {
		n = reClosingParens.ReplaceAllString(strings.NewReplacer("™", "", "(TM)", "").Replace(n), "")
		if reInverted.MatchString(n) {
			continue
		}
		add(n)
		if short, ok := strings.CutPrefix(bundle.Fold(n), "the "); ok {
			add(short)
		}
		if before, _, ok := strings.Cut(n, ","); ok {
			if strings.Contains(strings.TrimSpace(before), " ") {
				add(before)
			}
		}
	}
	return names
}

var (
	reClosingParens = regexp.MustCompile(`\s*\([^)]*\)\s*$`)
	// a name filed by its noun, "Kiss of Ra, The": no post writes it
	reInverted = regexp.MustCompile(`(?i),\s*(?:the|an?)$`)
)

// closeTogether says whether a folded text names two cards within a few
// sentences of each other.
func closeTogether(text string, a, b []string) bool {
	for _, na := range a {
		for _, i := range wordsAt(text, na) {
			for _, nb := range b {
				for _, j := range wordsAt(text, nb) {
					if max(i-j, j-i) <= 300 {
						return true
					}
				}
			}
		}
	}
	return false
}

// write writes the pack within its bound: the cards, their rulings (the
// closest to the question only, when all would not fit), the rulings naming
// them together, what no source covers and the procedure always; then the
// sections and the original posts, best first, while they fit.
func (p *casePack) write() string {
	d := p.d
	total, postLimit := budget, 700
	if p.detail {
		total, postLimit = detailBudget, 4000
	}
	posts := map[string]string{} // by ruling link
	for _, r := range p.posts {
		var b strings.Builder
		for _, ref := range r.References {
			if post, ok := d.b.Posts[ref.Archive]; ok {
				writePost(&b, post, "Original post", "   ", postLimit)
			}
		}
		if b.Len() > 0 {
			posts[r.Link] = b.String()
		}
	}
	const directorsHead = "# The rules directors' posts on these cards\n\n" +
		"For a card asked about alone, the posts by the rules director then sitting naming it; for several cards, " +
		"first those naming two cards that no ruling names together within a few sentences, then question-relevant posts naming one of them. " +
		"A reply that names them only in the question it answers comes after that question, quoted: " +
		"the lines it quotes, kept in the order written, or else the post before it in its thread, named in its heading, which it may not be answering. The closest to the question first. Such a post settles what it covers as the cards and rules stood at its date " +
		"(each card's history of changes says what changed since). Quote it with its link and its author's standing.\n\n"
	var directors []string
	keptDirectors := map[int]bool{}
	for _, dp := range p.directorPosts {
		var b strings.Builder
		post, names, needles := dp.post, []string{}, []string{}
		for _, c := range dp.cards(p.cards) {
			names = append(names, c.Name)
			needles = append(needles, spellings(c)...)
		}
		heading, room := "Post naming "+strings.Join(names, " and "), postLimit
		switch {
		case dp.before != "":
			heading, room = "Reply, after "+dp.before+", naming "+strings.Join(names, " and "), 2*postLimit
		case dp.asked:
			heading, room = "Reply to a question it quotes naming "+strings.Join(names, " and "), 2*postLimit
		case !p.detail && len(ownLines(post.Body)) > postLimit:
			post.Body = around(post.Body, needles, postLimit)
		}
		writePost(&b, post, heading, "", room)
		directors = append(directors, b.String()+"\n")
	}
	head, sections, tail := p.sections()
	kept := map[string]bool{}
	rulings := 0 // the rulings a card keeps, 0 for all
	render := func(withSections []string) string {
		var out strings.Builder
		for _, n := range p.notes {
			fmt.Fprintf(&out, "%s\n\n", n)
		}
		if len(p.cards) == 0 {
			out.WriteString("No card given or found in the question: the rules sections below answer the words alone. " +
				"If a card is involved, call again with it in cards.\n\n")
		} else {
			out.WriteString("# The cards\n\n")
		}
		for _, full := range p.cards {
			c, more := p.closest(full, rulings)
			writeCard(&out, c, false, true, len(full.Rulings), func(r *bundle.Ruling) {
				if kept[r.Link] {
					out.WriteString(posts[r.Link])
				}
			})
			if more > 0 {
				fmt.Fprintf(&out, "%d more rulings on %s, less close to the question: vtes_cards gives them all.\n\n", more, c.Name)
			}
			if b := breakdown(c); len(b) > 0 {
				out.WriteString("Breakdown (computed from the text above, which governs):\n")
				for _, line := range b {
					fmt.Fprintf(&out, "- %s\n", line)
				}
				out.WriteString("\n")
			}
		}
		p.writeTogether(&out)
		if len(keptDirectors) > 0 {
			out.WriteString(directorsHead)
			for i, s := range directors {
				if keptDirectors[i] {
					out.WriteString(s)
				}
			}
		}
		if len(withSections) > 0 {
			out.WriteString(head)
			for _, s := range withSections {
				out.WriteString(s)
			}
			out.WriteString(tail)
		}
		p.writeAbsent(&out, keptDirectors)
		out.WriteString(strings.TrimSpace(d.b.RulesAnswer))
		out.WriteString("\n\nAnswer from this evidence, quoting it and citing its links, never from memory. " +
			"Where nothing here settles a point, search vtes_rulings_archive (the cards' names, directors only) for what this pack left out or did not search, " +
			"before calling it unsettled. Only when nothing does, say it is unsettled rather than filling the gap.\n\n")
		return out.String()
	}
	const trailer = 800 // what is left out, and the data line
	// fewer rulings shown in full until the closest section fits the three
	// quarters of what is left the sections are given
	need := trailer
	if len(sections) > 0 {
		need += len(head) + len(tail) + len(sections[0])*4/3
	}
	for _, n := range []int{0, 25, 15, 10, 6, 3, 1} {
		if rulings = n; len(render(nil))+need <= total {
			break
		}
	}
	// the sections first, up to most of what is left, then the rules
	// directors' posts, up to half of what is left, the rulings' posts, the
	// sections still out, and the directors' posts still out
	left := total - len(render(nil)) - len(head) - len(tail) - trailer
	var chosen []string
	in := 0
	for _, s := range sections {
		if len(s) > left*3/4-in {
			break
		}
		chosen = append(chosen, s)
		in += len(s)
	}
	left -= in
	keepDirectors := func(within int) int {
		used := 0
		for i, s := range directors {
			if keptDirectors[i] {
				continue
			}
			need := len(s)
			if len(keptDirectors) == 0 {
				need += len(directorsHead)
			}
			if used+need > within {
				break
			}
			keptDirectors[i] = true
			used += need
		}
		return used
	}
	left -= keepDirectors(left / 2)
	shown := map[string]bool{}
	for _, full := range p.cards {
		c, _ := p.closest(full, rulings)
		for _, r := range c.Rulings {
			shown[r.Link] = true
		}
	}
	postsOut := 0
	for _, r := range p.posts {
		if t, ok := posts[r.Link]; ok && shown[r.Link] {
			if len(t) <= left {
				kept[r.Link] = true
				left -= len(t)
			} else {
				postsOut++
			}
		}
	}
	for _, s := range sections[len(chosen):] {
		if len(s) > left {
			break
		}
		chosen = append(chosen, s)
		left -= len(s)
	}
	keepDirectors(left)
	directorsOut := len(directors) - len(keptDirectors)
	out := render(chosen)
	if sectionsOut := len(sections) - len(chosen); sectionsOut > 0 || postsOut > 0 || directorsOut > 0 {
		cut := fmt.Sprintf("Left out to keep this result within its size: %d sections, %d rulings' original posts and %d rules directors' posts; ", sectionsOut, postsOut, directorsOut)
		if p.detail {
			cut += "ask about fewer cards, or read the sections with vtes_rules_read.\n\n"
		} else {
			cut += "the detail mode, fewer cards, or vtes_rules_read give more.\n\n"
		}
		return out + cut + DataLine(d.b)
	}
	return out + DataLine(d.b)
}

// writePost quotes a post under its author's standing: the lines it quotes,
// shortened, then its own words, up to limit bytes (0: whole).
func writePost(out *strings.Builder, post bundle.Post, heading, indent string, limit int) {
	fmt.Fprintf(out, "%s%s: %s, %s, %q, %s\n", indent, heading, bundle.Role(post.Author, post.Date).Label, post.Date, post.Thread, post.Link)
	var quoted, own []string
	for line := range strings.Lines(post.Body) {
		line = strings.TrimRight(line, " \n\r")
		if strings.HasPrefix(strings.TrimSpace(line), ">") && len(own) == 0 {
			quoted = append(quoted, line)
			continue
		}
		if line == "" && len(own) == 0 {
			continue
		}
		own = append(own, line)
	}
	write := func(lines []string, budget int) {
		size := 0
		for i, line := range lines {
			if line == "" && i > 0 && lines[i-1] == "" {
				continue
			}
			if budget > 0 && size+len(line) > budget {
				fmt.Fprintf(out, "%s| %s\n", indent, clip(line, budget-size))
				return
			}
			size += len(line)
			fmt.Fprintf(out, "%s| %s\n", indent, line)
		}
	}
	write(quoted, limit/3)
	write(own, limit)
}

// writeTogether lists the rulings that name two cards of the question, wherever
// they are filed, and in detail the rulings on other cards naming one.
func (p *casePack) writeTogether(out *strings.Builder) {
	if len(p.cards) == 0 {
		return
	}
	ix := p.d.rules
	inCase := map[int]bool{}
	for _, c := range p.cards {
		inCase[c.ID] = true
	}
	seen := map[string]bool{}
	var together, others []string
	for _, c := range p.cards {
		for _, nr := range ix.rulingsNaming[c.ID] {
			if inCase[nr.card.ID] || seen[nr.r.Text] {
				continue
			}
			seen[nr.r.Text] = true
			named := 0
			for _, m := range reCard.FindAllStringSubmatch(nr.r.Text, -1) {
				for _, o := range p.cards {
					if fmt.Sprint(o.ID) == m[1] {
						named++
					}
				}
			}
			line := fmt.Sprintf("- on %s: %s\n  Ruling: %s", nr.card.Name, reCardToken.ReplaceAllString(nr.r.Text, "$1"), nr.r.Link)
			if named >= 2 {
				together = append(together, line)
			} else {
				others = append(others, line)
			}
		}
	}
	if len(together) > 0 {
		out.WriteString("# Rulings on other cards naming two of these cards\n\n")
		out.WriteString(strings.Join(together, "\n") + "\n\n")
	}
	if len(others) > 0 && p.detail {
		out.WriteString("# Rulings on other cards naming one of these cards\n\n")
		out.WriteString(strings.Join(others[:min(len(others), 60)], "\n") + "\n\n")
		if len(others) > 60 {
			fmt.Fprintf(out, "%d more: vtes_cards gives each card's rulings.\n\n", len(others)-60)
		}
	} else if len(others) > 0 {
		fmt.Fprintf(out, "%d rulings on other cards name one of these cards: the detail mode lists them.\n\n", len(others))
	}
}

// sections renders the sections joined to the question's cards, then the
// sections closest to its words. A section joins a card by naming it, by
// citing a post one of its rulings cites, or as the rulebook section a ruling
// links to; the joined ones are ranked by their links and the words.
func (p *casePack) sections() (head string, sections []string, tail string) {
	ix := p.d.rules
	joined, ranked, limit := 6, 8, 1300
	if p.detail {
		joined, ranked, limit = 10, 12, 3000
	}
	links := map[int]int{}
	for _, c := range p.cards {
		for _, i := range ix.sectionsNaming[c.ID] {
			links[i]++
		}
		for _, r := range c.Rulings {
			for _, ref := range r.References {
				for _, i := range ix.sectionsCiting[ref.Label] {
					links[i]++
				}
				if i, ok := ix.byID[ref.Section]; ok {
					links[i]++
				}
			}
		}
	}
	question := " " + strings.Join(terms(p.question), " ") + " "
	results := ix.search.rank(p.q, nil)
	scores := map[int]float64{}
	for _, r := range results {
		scores[r.i] = r.score
	}
	if len(results) > 0 {
		// a section the question names by its title
		for i, s := range ix.sections {
			if t := terms(reNumberPrefix.ReplaceAllString(s.Title, "")); len(t) >= 2 && strings.Contains(question, " "+strings.Join(t, " ")+" ") {
				scores[i] += results[0].score
			}
		}
		slices.SortStableFunc(results, func(a, b scored) int { return cmp.Compare(scores[b.i], scores[a.i]) })
	}
	top := 1.0
	if len(results) > 0 {
		top = results[0].score
	}
	weight := func(i int) float64 { return (scores[i] + 0.25*top) * float64(1+min(links[i], 3)) }
	join := slices.Collect(maps.Keys(links))
	slices.SortFunc(join, func(a, b int) int { return cmp.Or(cmp.Compare(weight(b), weight(a)), cmp.Compare(a, b)) })
	chosen := slices.Clone(join[:min(joined, len(join))])
	for _, r := range results {
		if len(chosen) >= joined+ranked {
			break
		}
		if !slices.Contains(chosen, r.i) {
			chosen = append(chosen, r.i)
		}
	}
	if len(chosen) == 0 {
		return "", nil, ""
	}
	head = "# The rules sections\n\n"
	if len(join) > 0 {
		head += fmt.Sprintf("%d sections name these cards, cite the posts their rulings cite, or are linked by their rulings: the %d closest to the question first, then the sections closest to the question's words.\n\n",
			len(join), min(joined, len(join)))
	}
	for _, i := range chosen {
		var b strings.Builder
		writeSection(&b, ix.sections[i], p.q, limit)
		sections = append(sections, b.String())
	}
	var rest []string
	for _, i := range join {
		if !slices.Contains(chosen, i) {
			rest = append(rest, ix.sections[i].ID)
		}
	}
	if len(rest) > 0 {
		tail = fmt.Sprintf("Other sections joined to these cards: %s (vtes_rules_read).\n\n", strings.Join(rest[:min(len(rest), 20)], ", "))
	}
	return head, sections, tail
}

// writeAbsent states what no source covers, so that the answer can say so,
// with the rules directors' posts shown, by their index.
func (p *casePack) writeAbsent(out *strings.Builder, shown map[int]bool) {
	var lines []string
	ix := p.d.rules
	for _, c := range p.cards {
		if len(c.Rulings) == 0 {
			lines = append(lines, fmt.Sprintf("No ruling of the rulings database is filed under %s.", c.Name))
		}
		if len(ix.sectionsNaming[c.ID]) == 0 {
			lines = append(lines, fmt.Sprintf("No section of the advanced rules names %s.", c.Name))
		}
	}
	if len(p.cards) == 1 {
		lines = append(lines, p.aloneLine(shown))
	}
	apart, none, others := p.apart(), 0, false
	for _, pair := range apart {
		line := fmt.Sprintf("No ruling names %s and %s together.", pair[0].Name, pair[1].Name)
		found, in := p.pairPosts[pair], 0
		for i, dp := range p.directorPosts {
			if shown[i] && slices.Contains(dp.pairs, pair) {
				in++
			}
		}
		switch {
		case p.archiveErr != nil:
		case found == 0:
			none++
		case found == 1 && in == 1:
			line += " A post by the rules director then sitting names them within a few sentences, or answers a question that does: above."
		case found == 1:
			line += " A post by the rules director then sitting names them within a few sentences, or answers a question that does, left out here."
			others = true
		case found == in:
			line += fmt.Sprintf(" %d posts by the rules director then sitting name them within a few sentences or answer a question that does: all above.", found)
		case in == 0:
			line += fmt.Sprintf(" %d posts by the rules director then sitting name them within a few sentences or answer a question that does, left out here.", found)
			others = true
		default:
			line += fmt.Sprintf(" %d posts by the rules director then sitting name them within a few sentences or answer a question that does, %d of them above.", found, in)
			others = true
		}
		lines = append(lines, line)
	}
	switch {
	case none > 0 && none == len(apart):
		lines = append(lines, "No post by the rules director then sitting names two of these cards within a few sentences either (vtes_rulings_archive searches wider).")
	case none > 0:
		lines = append(lines, "No post by the rules director then sitting names, within a few sentences, the other cards no ruling names together (vtes_rulings_archive searches wider).")
	}
	if others {
		lines = append(lines, "vtes_rulings_archive, with both names and directors only, gives the rules directors' posts left out here.")
	}
	if len(p.cards) > 1 {
		if p.archiveErr != nil {
			lines = append(lines, fmt.Sprintf("The rulings archive was not searched for rules directors' posts on these cards (%s): "+
				"vtes_rulings_archive, with their names and directors only, searches it.", strings.Join(strings.Fields(p.archiveErr.Error()), " ")))
		} else {
			singleTotal, singleOthers := 0, false
			for _, c := range p.cards {
				found := p.singlePosts[c]
				if found == 0 {
					continue
				}
				singleTotal += found
				in := 0
				for i, dp := range p.directorPosts {
					if shown[i] && slices.Contains(dp.single, c) {
						in++
					}
				}
				switch {
				case found == 1 && in == 1:
					lines = append(lines, fmt.Sprintf("1 uncited single-card post by the rules director then sitting names %s or answers a question naming it: above.", c.Name))
				case found == 1:
					lines = append(lines, fmt.Sprintf("1 uncited single-card post by the rules director then sitting names %s or answers a question naming it, left out here.", c.Name))
					singleOthers = true
				case found == in:
					lines = append(lines, fmt.Sprintf("%d uncited single-card posts by the rules director then sitting name %s or answer a question naming it: all above.", found, c.Name))
				case in == 0:
					lines = append(lines, fmt.Sprintf("%d uncited single-card posts by the rules director then sitting name %s or answer a question naming it, left out here.", found, c.Name))
					singleOthers = true
				default:
					lines = append(lines, fmt.Sprintf("%d uncited single-card posts by the rules director then sitting name %s or answer a question naming it, %d of them above.", found, c.Name, in))
					singleOthers = true
				}
			}
			if singleTotal == 0 {
				lines = append(lines, "No uncited single-card post by the rules director then sitting names any of these cards (vtes_rulings_archive searches wider).")
			} else if singleOthers {
				lines = append(lines, "vtes_rulings_archive, with a card's name and directors only, gives the single-card rules directors' posts left out here.")
			}
		}
	}
	if len(lines) == 0 {
		return
	}
	out.WriteString("# What no source here covers\n\n")
	for _, l := range lines {
		fmt.Fprintf(out, "- %s\n", l)
	}
	out.WriteString("\n")
}

// aloneLine says what the archive holds on a card asked about alone, with the
// rules directors' posts shown, by their index.
func (p *casePack) aloneLine(shown map[int]bool) string {
	c := p.cards[0]
	if p.archiveErr != nil {
		return fmt.Sprintf("The rulings archive was not searched for a rules director's post on %s (%s): "+
			"vtes_rulings_archive, with its name and directors only, searches it.", c.Name, strings.Join(strings.Fields(p.archiveErr.Error()), " "))
	}
	found, in := p.pairPosts[[2]*bundle.Card{c, c}], 0
	for i := range p.directorPosts {
		if shown[i] {
			in++
		}
	}
	switch {
	case found == 0:
		return fmt.Sprintf("No post by the rules director then sitting names %s, or answers a question naming it (vtes_rulings_archive searches wider).", c.Name)
	case found == in:
		return fmt.Sprintf("%d posts by the rules director then sitting name %s or answer a question naming it: all above.", found, c.Name)
	}
	return fmt.Sprintf("%d posts by the rules director then sitting name %s or answer a question naming it, %d of them above: "+
		"vtes_rulings_archive, with its name and directors only, gives the others.", found, c.Name, in)
}

func (p *casePack) namedTogether(a, b *bundle.Card) bool {
	names := func(r *bundle.Ruling, c *bundle.Card) bool {
		return strings.Contains(r.Text, fmt.Sprintf("{%d|", c.ID))
	}
	for i := range a.Rulings {
		if names(&a.Rulings[i], b) {
			return true
		}
	}
	for i := range b.Rulings {
		if names(&b.Rulings[i], a) {
			return true
		}
	}
	for _, nr := range p.d.rules.rulingsNaming[a.ID] {
		if names(nr.r, b) {
			return true
		}
	}
	return false
}

var (
	reNumberPrefix = regexp.MustCompile(`^\d+(?:\.\d+)*[a-z]?\.?\s+`)
	reDisciplines  = regexp.MustCompile(`^((?:\[[a-zA-Z]+\]\s*)+)(.*)$`)
	reLimits       = regexp.MustCompile(`(?i)(?:^|[^-\w])unique\b|\b((?:only|not) usable|only one|once each|do not replace|(?:are|is) not replaced|cannot (?:both )?be played|cannot be used|cannot play|limited)\b`)
	reTiming       = regexp.MustCompile(`(?i)\b(usable|as the action is announced|before range|after (?:combat|resolution|action resolution|blocks? (?:are|is) declined)|during (?:an?|your|the|each)|out-of-turn|reaction)\b`)
	reSentence     = regexp.MustCompile(`[^.]+[.)]*`)
)

func breakdown(c *bundle.Card) []string {
	if c.IsCrypt() {
		return nil
	}
	var lines []string
	var timing, limits []string
	for line := range strings.Lines(c.Text) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if m := reDisciplines.FindStringSubmatch(line); m != nil {
			marks := strings.Fields(strings.NewReplacer("][", "] [").Replace(m[1]))
			level := "With"
			switch {
			case allCase(marks, unicode.IsLower):
				level = "Inferior"
			case allCase(marks, unicode.IsUpper):
				level = "Superior"
			}
			lines = append(lines, fmt.Sprintf("%s %s: %s", level, strings.Join(marks, " "), m[2]))
		} else {
			lines = append(lines, "Any level: "+line)
		}
		for _, s := range reSentence.FindAllString(line, -1) {
			s = strings.TrimSpace(reDisciplines.ReplaceAllString(strings.TrimSpace(s), "$2"))
			// Check limits before timing so "Only usable ..." and "Not usable ..." are not classified as permissive timing.
			switch {
			case reLimits.MatchString(s):
				if !slices.Contains(limits, s) {
					limits = append(limits, s)
				}
			case reTiming.MatchString(s):
				if !slices.Contains(timing, s) {
					timing = append(timing, s)
				}
			}
		}
	}
	if len(timing) > 0 {
		lines = append(lines, "Timing: "+strings.Join(timing, " / "))
	}
	if len(limits) > 0 {
		lines = append(lines, "Limits: "+strings.Join(limits, " / "))
	}
	if len(timing) == 0 && len(limits) == 0 {
		lines = append(lines, "Timing and limits: the text states none; the card type's rules apply.")
	}
	return slices.Concat([]string{"Type: " + strings.Join(c.Types, " / ")}, lines)
}

func allCase(marks []string, is func(rune) bool) bool {
	for _, m := range marks {
		for _, r := range strings.Trim(m, "[]") {
			if unicode.IsLetter(r) && !is(r) {
				return false
			}
		}
	}
	return true
}

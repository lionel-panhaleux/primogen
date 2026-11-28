package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lionel-panhaleux/primogen/internal/bundle"
	"github.com/lionel-panhaleux/primogen/internal/tools"
)

// nightly is the hour (UTC) after which the archive is fetched again: its
// scheduled sweep runs at 04:17, and GitHub's schedules run late.
const nightly = 6

func serve(ctx context.Context, fs *flag.FlagSet, path *string, args []string) error {
	addr := fs.String("addr", "127.0.0.1:8050", "the address to listen on")
	knowledge := fs.String("knowledge", "", "a local knowledge directory (default: knowledge/ at primogen's main branch on GitHub)")
	appID := fs.String("github-app", "", "the client ID of the GitHub App filing vtes_feedback's reports (none: the tool refuses)")
	appKey := fs.String("github-key", "", "the GitHub App's private key, a PEM file")
	archonClient := fs.String("archon-client", "", "the Archon OAuth client ID, with api:read and profile:read (none: no Archon login or export)")
	archonSecret := fs.String("archon-secret", "", "the Archon OAuth client secret, a file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *path == "" {
		return errors.New("serve needs -bundle: the file it keeps current and publishes")
	}
	p := *path
	up := bundle.KRCG
	up.KnowledgeDir = *knowledge
	r, err := newRefresher(ctx, up, p, slog.Default())
	if err != nil {
		return err
	}
	if (*appID == "") != (*appKey == "") {
		return errors.New("-github-app and -github-key go together")
	}
	if *appID != "" {
		g, err := newGitHubApp("https://api.github.com", "lionel-panhaleux/primogen", *appID, *appKey)
		if err != nil {
			return err
		}
		r.fileWith(g)
	}
	if (*archonClient == "") != (*archonSecret == "") {
		return errors.New("-archon-client and -archon-secret go together")
	}
	if *archonClient != "" {
		a, err := newArchonApp("https://archon.vekn.net", "https://api.archon.vekn.net", *archonClient, *archonSecret)
		if err != nil {
			return err
		}
		r.withArchon(a)
	}
	go func() {
		t := time.NewTicker(15 * time.Minute)
		defer t.Stop()
		for step, now := 0, time.Now(); ctx.Err() == nil; step++ {
			r.refreshArchon(ctx, now)
			if step%4 == 0 {
				r.refresh(ctx, now)
			}
			select {
			case <-ctx.Done():
			case now = <-t.C:
			}
		}
	}()
	srv := &http.Server{Addr: *addr, Handler: r.handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		srv.Shutdown(shutdown)
	}()
	slog.Info("serving", "addr", *addr, "bundle", p)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// refresher keeps the live bundle current: the cheap sources at each call,
// the archive once a night, and a new bundle only when it passes the checks.
type refresher struct {
	up      bundle.Upstream
	path    string
	log     *slog.Logger
	live    *tools.Live
	archive *bundle.Archive
	fetched time.Time
	links   *http.Client
	archon  *archonApp

	mu            sync.Mutex
	checked       time.Time
	failure       error
	warnings      []string
	dead          []string
	archonChecked time.Time
	archonFailure error
}

// newRefresher serves the bundle at path, built first if there is none.
func newRefresher(ctx context.Context, up bundle.Upstream, path string, log *slog.Logger) (*refresher, error) {
	r := &refresher{up: up, path: path, log: log, links: &http.Client{Timeout: 30 * time.Second}}
	b, err := bundle.Load(path)
	if errors.Is(err, os.ErrNotExist) {
		log.Info("no bundle yet: building one", "path", path)
		now := time.Now()
		b, err = r.build(ctx, now, nil)
		r.checked = now
	}
	if err != nil {
		return nil, err
	}
	r.live = tools.NewLive(b)
	return r, nil
}

func (r *refresher) refresh(ctx context.Context, now time.Time) {
	b, err := r.build(ctx, now, r.live.Bundle())
	if r.archive != nil {
		r.live.SetArchive(r.archive)
	}
	if b != nil {
		r.live.Swap(b)
		r.log.Info("refreshed", "data", tools.DataLine(b))
	}
	dead := r.deadLinks(ctx)
	for _, d := range dead {
		r.log.Warn("needs a person: " + d)
	}
	r.mu.Lock()
	r.dead = dead
	r.mu.Unlock()
	r.done(now, err)
}

func (r *refresher) withArchon(a *archonApp) {
	r.archon = a
}

func (r *refresher) refreshArchon(ctx context.Context, now time.Time) {
	if r.archon == nil {
		return
	}
	a, err := r.archon.export(ctx)
	if err != nil {
		r.log.Error("Archon export refresh failed, the previous export keeps serving", "err", err)
	} else {
		r.live.SetArchon(a)
		r.log.Info("refreshed Archon export", "date", a.Date(), "tournaments", len(a.Tournaments), "decks", len(a.Decks), "users", len(a.Users))
	}
	r.mu.Lock()
	r.archonChecked, r.archonFailure = now, err
	r.mu.Unlock()
}

var reLink = regexp.MustCompile(`\]\(([^)\s]+)\)`)

// deadLinks names the links of the live catalog that do not answer: a 405 or
// a 401 answers, an endpoint refusing a GET or wanting a token.
func (r *refresher) deadLinks(ctx context.Context) []string {
	var links []string
	for _, m := range reLink.FindAllStringSubmatch(r.live.Bundle().Catalog, -1) {
		if !slices.Contains(links, m[1]) {
			links = append(links, m[1])
		}
	}
	dead := make([]string, len(links))
	var wg sync.WaitGroup
	for i, link := range links {
		wg.Go(func() {
			if u, err := url.Parse(link); err != nil || !u.IsAbs() {
				dead[i] = "not an absolute URL"
				return
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
			if err != nil {
				dead[i] = err.Error()
				return
			}
			req.Header.Set("User-Agent", "primogen")
			resp, err := r.links.Do(req)
			if err != nil {
				dead[i] = err.(*url.Error).Err.Error()
				return
			}
			resp.Body.Close()
			if c := resp.StatusCode; c == http.StatusNotFound || c == http.StatusGone || c >= 500 {
				dead[i] = resp.Status
			}
		})
	}
	wg.Wait()
	var out []string
	for i, d := range dead {
		if d != "" {
			out = append(out, fmt.Sprintf("a link of the catalog, knowledge/llms.txt, does not answer: %s: %s", links[i], d))
		}
	}
	return out
}

func (r *refresher) done(now time.Time, err error) {
	if err != nil {
		r.log.Error("refresh failed, the previous bundle keeps serving", "err", err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.checked, r.failure = now, err
}

// build answers a new, saved bundle, or nil when the live one is current. A
// failed fetch of the archive keeps the one held and still reports.
func (r *refresher) build(ctx context.Context, now time.Time, live *bundle.Bundle) (*bundle.Bundle, error) {
	last := time.Date(now.Year(), now.Month(), now.Day(), nightly, 0, 0, 0, time.UTC)
	if now.Before(last) {
		last = last.AddDate(0, 0, -1)
	}
	var stale error
	if r.archive == nil || r.fetched.Before(last) {
		a, err := bundle.FetchArchive(ctx, r.up)
		switch {
		case err == nil:
			r.archive, r.fetched = a, now
		case r.archive == nil:
			return nil, err
		default:
			stale = err
		}
	}
	if live != nil {
		probed, err := bundle.Probe(ctx, r.up)
		if err != nil {
			return nil, errors.Join(stale, err)
		}
		if current(live, append(probed, bundle.Source{Name: bundle.SourceArchive, Version: r.archive.LastPost})) {
			return nil, stale
		}
	}
	b, warnings, err := bundle.Build(ctx, r.up, r.archive)
	if err != nil {
		return nil, errors.Join(stale, err)
	}
	if live != nil && len(b.Cards) < len(live.Cards) {
		return nil, errors.Join(stale, fmt.Errorf("the new bundle has %d cards, the live one %d", len(b.Cards), len(live.Cards)))
	}
	// a deck may leave the TWDA; a cut file loses many
	if live != nil && len(b.Decks) < len(live.Decks)*99/100 {
		return nil, errors.Join(stale, fmt.Errorf("the new bundle has %d TWDA decks, the live one %d", len(b.Decks), len(live.Decks)))
	}
	if err := b.Save(r.path); err != nil {
		return nil, errors.Join(stale, err)
	}
	for _, w := range warnings {
		r.log.Warn("needs a person: " + w)
	}
	r.mu.Lock()
	r.warnings = warnings
	r.mu.Unlock()
	return b, stale
}

func current(live *bundle.Bundle, probed []bundle.Source) bool {
	for _, p := range probed {
		found := false
		for _, s := range live.Sources {
			found = found || s == p
		}
		if !found {
			return false
		}
	}
	return true
}

func (r *refresher) fileWith(g *githubApp) {
	r.live.File = func(ctx context.Context, rep tools.Report, from string) (string, error) {
		return g.file(ctx, rep, from, tools.DataLine(r.live.Bundle()))
	}
}

//go:embed landing.html
var landingHTML []byte

//go:embed icon.png
var iconPNG []byte

const iconSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" fill="none">
  <rect x="3" y="3" width="58" height="58" rx="12" fill="#111216" stroke="#262932" stroke-width="1.5"/>
  <path fill-rule="evenodd" clip-rule="evenodd" d="M16.8 10.2H36.4C46.0 10.2 51.8 16.2 51.8 25.5C51.8 34.8 46.0 40.8 36.4 40.8H26.6L23.6 57.5L20.6 40.8H16.4L20.6 36.4V14.6L16.8 10.2ZM26.2 15.4V35.6H35.8C42.2 35.6 46.2 31.8 46.2 25.5C46.2 19.2 42.2 15.4 35.8 15.4H26.2Z" fill="#EAE5DC"/>
  <path d="M 35.80 17.20 C 35.99 22.47, 40.50 25.71, 40.50 28.18 C 40.50 30.62, 38.40 32.60, 35.80 32.60 C 33.20 32.60, 31.10 30.62, 31.10 28.18 C 31.10 25.71, 35.61 22.47, 35.80 17.20 Z" fill="#C41E2A"/>
</svg>
`

func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Accept, MCP-Protocol-Version, Mcp-Session-Id, Last-Event-ID, Mcp-Method, Mcp-Name")
		w.Header().Set("Access-Control-Expose-Headers", "WWW-Authenticate, Mcp-Session-Id")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func getOnly(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		h(w, r)
	})
}

func browserRedirect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			accept := r.Header.Get("Accept")
			if acceptQ(accept, "text/html") > 0 && acceptQ(accept, "text/event-stream") == 0 {
				http.Redirect(w, r, "/#connect", http.StatusSeeOther)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func acceptQ(header, target string) float64 {
	best := 0.0
	for part := range strings.SplitSeq(header, ",") {
		media, params, _ := strings.Cut(part, ";")
		if !strings.EqualFold(strings.TrimSpace(media), target) {
			continue
		}
		q := 1.0
		for p := range strings.SplitSeq(params, ";") {
			k, v, ok := strings.Cut(p, "=")
			if ok && strings.EqualFold(strings.TrimSpace(k), "q") {
				if parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
					q = parsed
				}
			}
		}
		if q > best {
			best = q
		}
	}
	return best
}

func wantsCatalog(accept string) bool {
	textQ := max(acceptQ(accept, "text/markdown"), acceptQ(accept, "text/plain"))
	return textQ > 0 && textQ > acceptQ(accept, "text/html")
}

func (r *refresher) handler() http.Handler {
	s := tools.NewServer(r.live)
	mcpHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, &mcp.StreamableHTTPOptions{
		Stateless:                    true,
		JSONResponse:                 true,
		PropagateRequestCancellation: true,
		// behind nginx on the loopback, every request carries the public Host
		DisableLocalhostProtection: true,
	})
	mux := http.NewServeMux()
	if r.archon != nil {
		r.archon.registerRoutes(mux)
		root, member := r.archon.wrapMCP(mcpHandler)
		mux.Handle("/mcp", withCORS(browserRedirect(root)))
		mux.Handle("/mcp/member", withCORS(browserRedirect(member)))
	} else {
		mux.Handle("/mcp", withCORS(browserRedirect(mcpHandler)))
	}
	mux.Handle("/.well-known/mcp.json", withCORS(getOnly(r.serverCard)))
	mux.Handle("/icon.svg", withCORS(getOnly(r.icon)))
	mux.Handle("/icon.png", withCORS(getOnly(r.iconPNG)))
	mux.HandleFunc("GET /bundle.json.gz", func(w http.ResponseWriter, req *http.Request) {
		http.ServeFile(w, req, r.path)
	})
	mux.HandleFunc("GET /{$}", r.home)
	mux.HandleFunc("GET /llms.txt", r.catalog)
	mux.HandleFunc("GET /status", r.status)
	return mux
}

func (r *refresher) home(w http.ResponseWriter, req *http.Request) {
	w.Header().Set("Vary", "Accept")
	if wantsCatalog(req.Header.Get("Accept")) {
		r.catalog(w, req)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(landingHTML)
}

func (r *refresher) icon(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Write([]byte(iconSVG))
}

func (r *refresher) iconPNG(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Write(iconPNG)
}

func (r *refresher) serverCard(w http.ResponseWriter, req *http.Request) {
	base := baseURL(req)
	authInfo := map[string]any{
		"required": false,
		"methods":  []string{"none"},
	}
	if r.archon != nil {
		authInfo["methods"] = []string{"none", "oauth2"}
		authInfo["memberUrl"] = base + "/mcp/member"
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(map[string]any{
		"name":        "org.krcg.mcp/primogen",
		"title":       "Primogen",
		"description": tools.ServerDescription,
		"version":     tools.Version(),
		"websiteUrl":  base,
		"icons": []mcp.Icon{{
			Source:   base + "/icon.svg",
			MIMEType: "image/svg+xml",
			Sizes:    []string{"any"},
		}},
		"remotes": []map[string]any{{
			"type": "streamable-http",
			"url":  base + "/mcp",
		}},
		"authentication": authInfo,
	})
}

func (r *refresher) catalog(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write([]byte(r.live.Bundle().Catalog))
}

// status is the page a person reads: what is served, and what needs them.
func (r *refresher) status(w http.ResponseWriter, _ *http.Request) {
	r.mu.Lock()
	checked, failure, warnings := r.checked, r.failure, slices.Concat(r.warnings, r.dead)
	archonChecked, archonFailure := r.archonChecked, r.archonFailure
	r.mu.Unlock()
	var out strings.Builder
	fmt.Fprintf(&out, "Primogen %s, an MCP server for Vampire: The Eternal Struggle: add the /mcp endpoint to your assistant.\n\n", tools.Version())
	fmt.Fprintln(&out, tools.DataLine(r.live.Bundle()))
	switch {
	case checked.IsZero():
		fmt.Fprintln(&out, "No refresh since the server started.")
	case failure != nil:
		fmt.Fprintf(&out, "Last refresh %s: FAILED, the bundle above keeps serving: %v\n", checked.UTC().Format("2006-01-02 15:04 UTC"), failure)
	default:
		fmt.Fprintf(&out, "Last refresh %s: ok.\n", checked.UTC().Format("2006-01-02 15:04 UTC"))
	}
	if r.archon != nil {
		a := r.live.Archon()
		switch {
		case archonChecked.IsZero():
			fmt.Fprintln(&out, "Archon export: no refresh since the server started.")
		case archonFailure != nil && a != nil:
			fmt.Fprintf(&out, "Archon export: %s (%d tournaments, %d decks, %d members, %d leagues); last refresh %s: FAILED, the export above keeps serving: %v\n",
				a.Date(), len(a.Tournaments), len(a.Decks), len(a.Users), len(a.Leagues), archonChecked.UTC().Format("2006-01-02 15:04 UTC"), archonFailure)
		case archonFailure != nil:
			fmt.Fprintf(&out, "Archon export: none; last refresh %s: FAILED: %v\n", archonChecked.UTC().Format("2006-01-02 15:04 UTC"), archonFailure)
		default:
			fmt.Fprintf(&out, "Archon export: %s (%d tournaments, %d decks, %d members, %d leagues); last refresh %s: ok.\n",
				a.Date(), len(a.Tournaments), len(a.Decks), len(a.Users), len(a.Leagues), archonChecked.UTC().Format("2006-01-02 15:04 UTC"))
		}
	}
	if len(warnings) > 0 {
		fmt.Fprintf(&out, "\nNeeds a person (%d):\n", len(warnings))
		for _, w := range warnings {
			fmt.Fprintf(&out, "- %s\n", w)
		}
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write([]byte(out.String()))
}

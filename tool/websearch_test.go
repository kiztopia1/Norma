package tool

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestNewWebSearchConfig(t *testing.T) {
	if _, err := NewWebSearch(WebSearchConfig{Backend: "ddgs"}); err != nil {
		t.Fatalf("ddgs backend should build: %v", err)
	}
	if _, err := NewWebSearch(WebSearchConfig{}); err != nil {
		t.Fatalf("empty backend should default to ddgs: %v", err)
	}
	if _, err := NewWebSearch(WebSearchConfig{Backend: "brave-free"}); err == nil {
		t.Fatal("brave-free without key should error")
	}
	if _, err := NewWebSearch(WebSearchConfig{Backend: "brave-free", BraveAPIKey: "k"}); err != nil {
		t.Fatalf("brave-free with key should build: %v", err)
	}
	if _, err := NewWebSearch(WebSearchConfig{Backend: "nope"}); err == nil {
		t.Fatal("unknown backend should error")
	}
	if _, err := NewWebSearch(WebSearchConfig{Backend: "keenable"}); err != nil {
		t.Fatalf("keenable backend should build without a key: %v", err)
	}
	if _, err := NewWebSearch(WebSearchConfig{Backend: "keenable", KeenableAPIKey: "k"}); err != nil {
		t.Fatalf("keenable backend with key should build: %v", err)
	}
}

func TestDDGSSearchParse(t *testing.T) {
	// Minimal fixture mimicking the html.duckduckgo.com/html/ result markup,
	// including the //duckduckgo.com/l/?uddg= redirect wrapper.
	page := `<html><body>
	<div class="result">
	  <a class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fexample.com%2Fa&rut=x">First Result</a>
	  <a class="result__snippet">First snippet text.</a>
	</div>
	<div class="result">
	  <a class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fexample.org%2Fb">Second Result</a>
	  <a class="result__snippet">Second snippet.</a>
	</div>
	</body></html>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil || r.Form.Get("q") == "" {
			t.Errorf("expected form q param, got err=%v form=%v", err, r.Form)
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(page))
	}))
	defer srv.Close()

	p := &ddgsProvider{client: srv.Client(), endpoint: srv.URL}
	res, err := p.Search(context.Background(), "test query", 5)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(res) != 2 {
		t.Fatalf("want 2 results, got %d: %+v", len(res), res)
	}
	if res[0].URL != "https://example.com/a" {
		t.Errorf("uddg redirect not unwrapped: %q", res[0].URL)
	}
	if res[0].Title != "First Result" || res[0].Description != "First snippet text." {
		t.Errorf("bad result[0]: %+v", res[0])
	}
	if res[0].Position != 1 || res[1].Position != 2 {
		t.Errorf("positions not 1-indexed: %d %d", res[0].Position, res[1].Position)
	}

	// limit is honored.
	res, _ = p.Search(context.Background(), "test", 1)
	if len(res) != 1 {
		t.Errorf("limit=1 should yield 1 result, got %d", len(res))
	}
}

func TestBraveSearchParse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("X-Subscription-Token"); got != "secret-key" {
			t.Errorf("missing/incorrect auth header: %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"web":{"results":[
			{"title":"T1","url":"https://a.example","description":"D1"},
			{"title":"T2","url":"https://b.example","description":"D2"}
		]}}`))
	}))
	defer srv.Close()

	p := &braveProvider{apiKey: "secret-key", client: srv.Client(), endpoint: srv.URL}
	res, err := p.Search(context.Background(), "q", 5)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(res) != 2 || res[0].Title != "T1" || res[1].URL != "https://b.example" {
		t.Fatalf("bad parse: %+v", res)
	}
	if res[0].Position != 1 {
		t.Errorf("position not 1-indexed: %d", res[0].Position)
	}
}

func TestBraveHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	p := &braveProvider{apiKey: "k", client: srv.Client(), endpoint: srv.URL}
	if _, err := p.Search(context.Background(), "q", 5); err == nil {
		t.Fatal("expected error on HTTP 401")
	}
}

func TestKeenableSearchParse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("want POST, got %s", r.Method)
		}
		if got := r.Header.Get("X-Keenable-Title"); got != "Norma" {
			t.Errorf("missing/incorrect title header: %q", got)
		}
		if got := r.Header.Get("X-API-Key"); got != "" {
			t.Errorf("keyless call should not send X-API-Key, got %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"query":"q","mode":"pro","results":[
			{"title":"T1","url":"https://a.example","snippet":"S1"},
			{"title":"No URL","snippet":"dropped"},
			{"title":"T2","url":"https://b.example","snippet":"S2"}
		]}`))
	}))
	defer srv.Close()

	p := &keenableProvider{title: "Norma", client: srv.Client(), endpoint: srv.URL}
	res, err := p.Search(context.Background(), "q", 5)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(res) != 2 || res[0].Title != "T1" || res[0].Description != "S1" || res[1].URL != "https://b.example" {
		t.Fatalf("bad parse: %+v", res)
	}
	if res[0].Position != 1 || res[1].Position != 2 {
		t.Errorf("positions not 1-indexed: %d %d", res[0].Position, res[1].Position)
	}

	res, _ = p.Search(context.Background(), "q", 1)
	if len(res) != 1 {
		t.Errorf("limit=1 should yield 1 result, got %d", len(res))
	}
}

func TestKeenableKeyedAuth(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("X-API-Key"); got != "secret-key" {
			t.Errorf("missing/incorrect auth header: %q", got)
		}
		if got := r.Header.Get("X-Keenable-Title"); got != "ARTEX" {
			t.Errorf("title should still be sent on the keyed path: %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[{"title":"T","url":"https://a.example","snippet":"S"}]}`))
	}))
	defer srv.Close()

	p := &keenableProvider{apiKey: "secret-key", title: "ARTEX", client: srv.Client(), endpoint: srv.URL}
	res, err := p.Search(context.Background(), "q", 5)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(res) != 1 || res[0].Title != "T" {
		t.Fatalf("bad parse: %+v", res)
	}
}

func TestKeenableHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	p := &keenableProvider{apiKey: "k", title: "Norma", client: srv.Client(), endpoint: srv.URL}
	if _, err := p.Search(context.Background(), "q", 5); err == nil {
		t.Fatal("expected error on HTTP 401")
	}
}

func TestKeenableRateLimitRetryAfter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "17")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	p := &keenableProvider{title: "Norma", client: srv.Client(), endpoint: srv.URL}
	_, err := p.Search(context.Background(), "q", 5)
	if err == nil || !strings.Contains(err.Error(), "429") || !strings.Contains(err.Error(), "Retry-After: 17") {
		t.Fatalf("want 429 error carrying Retry-After, got %v", err)
	}
}

func TestKeenableTitleRejectsControlChars(t *testing.T) {
	for _, title := range []string{"ARTEX\r\nX-Evil: 1", "AR\nTEX", "AR\tTEX"} {
		if _, err := newSearchProvider(WebSearchConfig{Backend: "keenable", KeenableTitle: title}); err == nil {
			t.Errorf("title %q should be rejected", title)
		}
	}
	if _, err := newSearchProvider(WebSearchConfig{Backend: "keenable", KeenableTitle: "ARTEX"}); err != nil {
		t.Errorf("plain title should build: %v", err)
	}
}

func TestKeenableEndpointSelection(t *testing.T) {
	pub, err := newSearchProvider(WebSearchConfig{Backend: "keenable"})
	if err != nil {
		t.Fatalf("keyless keenable should build: %v", err)
	}
	kp, ok := pub.(*keenableProvider)
	if !ok {
		t.Fatalf("want *keenableProvider, got %T", pub)
	}
	if kp.endpoint != keenablePublicEndpoint || kp.apiKey != "" || kp.title != keenableDefaultTitle {
		t.Errorf("keyless defaults: endpoint=%q key=%q title=%q", kp.endpoint, kp.apiKey, kp.title)
	}

	keyed, err := newSearchProvider(WebSearchConfig{Backend: "keenable", KeenableAPIKey: " k ", KeenableTitle: " ARTEX "})
	if err != nil {
		t.Fatalf("keyed keenable should build: %v", err)
	}
	kp = keyed.(*keenableProvider)
	if kp.endpoint != keenableKeyedEndpoint || kp.apiKey != "k" || kp.title != "ARTEX" {
		t.Errorf("keyed config: endpoint=%q key=%q title=%q", kp.endpoint, kp.apiKey, kp.title)
	}

	// Empty backend must still default to ddgs, not keenable.
	def, err := newSearchProvider(WebSearchConfig{})
	if err != nil {
		t.Fatalf("empty backend should build: %v", err)
	}
	if def.Name() != "ddgs" {
		t.Errorf("empty backend defaulted to %q, want ddgs", def.Name())
	}
}

func TestUnwrapDDGHref(t *testing.T) {
	cases := map[string]string{
		"//duckduckgo.com/l/?uddg=https%3A%2F%2Fx.com%2Fy&rut=z": "https://x.com/y",
		"https://plain.example/path":                             "https://plain.example/path",
		"":                                                       "",
	}
	for in, want := range cases {
		if got := unwrapDDGHref(in); got != want {
			t.Errorf("unwrapDDGHref(%q) = %q, want %q", in, got, want)
		}
	}
	// Sanity: url encoding round-trips as expected.
	if _, err := url.Parse("//duckduckgo.com/l/?uddg=x"); err != nil {
		t.Fatal(err)
	}
}

func TestDeepSeekConfigValidation(t *testing.T) {
	full := WebSearchConfig{Backend: "deepseek", DeepSeekBaseURL: "https://api.deepseek.com/anthropic", DeepSeekAPIKey: "k", DeepSeekModel: "deepseek-chat"}
	if _, err := NewWebSearch(full); err != nil {
		t.Fatalf("fully configured deepseek backend should build: %v", err)
	}
	for _, tc := range []struct {
		name string
		mut  func(*WebSearchConfig)
	}{
		{"missing key", func(c *WebSearchConfig) { c.DeepSeekAPIKey = "" }},
		{"missing base url", func(c *WebSearchConfig) { c.DeepSeekBaseURL = "" }},
		{"missing model", func(c *WebSearchConfig) { c.DeepSeekModel = "" }},
	} {
		cfg := full
		tc.mut(&cfg)
		if _, err := NewWebSearch(cfg); err == nil {
			t.Fatalf("deepseek backend with %s should error", tc.name)
		}
	}
}

func TestDeepSeekMessagesURL(t *testing.T) {
	want := "https://api.deepseek.com/anthropic/v1/messages"
	for _, in := range []string{
		"https://api.deepseek.com/anthropic",
		"https://api.deepseek.com/anthropic/",
		"https://api.deepseek.com/anthropic/v1",
		"https://api.deepseek.com/anthropic/v1/messages",
	} {
		if got := deepseekMessagesURL(in); got != want {
			t.Errorf("deepseekMessagesURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseDeepSeekStream(t *testing.T) {
	// Mirrors a real DeepSeek stream: hits arrive whole inside content_block_start
	// (never as deltas), an empty title needs a host fallback, the same URL can
	// repeat across rounds, and a tool-side failure rides in the same array as
	// the hits. Unknown fields ("caller") must not break decoding.
	stream := `event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"server_tool_use","id":"call_00","name":"web_search","input":{},"caller":{"type":"direct"}}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"query\":\"x\"}"}}

event: content_block_start
data: {"type":"content_block_start","index":1,"content_block":{"type":"web_search_tool_result","tool_use_id":"call_00","content":[{"type":"web_search_result","title":"First","url":"https://a.example/1","encrypted_content":"zzz"},{"type":"web_search_result","title":"","url":"https://b.example/2"},{"type":"web_search_result","title":"Dup","url":"https://a.example/1"}]}}

event: content_block_start
data: {"type":"content_block_start","index":2,"content_block":{"type":"web_search_tool_result","tool_use_id":"call_01","content":[{"type":"web_search_tool_result_error","error_code":"max_uses_exceeded"}]}}

event: content_block_start
data: {"type":"content_block_start","index":3,"content_block":{"type":"text","text":""}}

data: [DONE]

`
	got, err := parseDeepSeekStream(strings.NewReader(stream), 10)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("want 2 results (dup dropped, error item skipped), got %d: %+v", len(got), got)
	}
	if got[0].Title != "First" || got[0].URL != "https://a.example/1" || got[0].Position != 1 {
		t.Errorf("first result wrong: %+v", got[0])
	}
	// Empty title falls back to the host so the model still has a label.
	if got[1].Title != "b.example" {
		t.Errorf("empty title should fall back to host, got %q", got[1].Title)
	}
	// DeepSeek only returns encrypted page content, so there is never a snippet.
	if got[0].Description != "" {
		t.Errorf("description should stay empty, got %q", got[0].Description)
	}
}

func TestParseDeepSeekStreamLimitAndErrors(t *testing.T) {
	hits := `{"type":"content_block_start","index":1,"content_block":{"type":"web_search_tool_result","content":[{"type":"web_search_result","title":"A","url":"https://a.example"},{"type":"web_search_result","title":"B","url":"https://b.example"},{"type":"web_search_result","title":"C","url":"https://c.example"}]}}`
	got, err := parseDeepSeekStream(strings.NewReader("data: "+hits+"\n\n"), 2)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("limit should cap results at 2, got %d", len(got))
	}

	// A failure with no usable hits must surface rather than look like "no results".
	onlyErr := `data: {"type":"content_block_start","index":1,"content_block":{"type":"web_search_tool_result","content":[{"type":"web_search_tool_result_error","error_code":"max_uses_exceeded"}]}}`
	if _, err := parseDeepSeekStream(strings.NewReader(onlyErr+"\n\n"), 5); err == nil {
		t.Fatal("a result-less stream carrying an error_code should error")
	}

	// Stream-level error frames propagate too.
	streamErr := `data: {"type":"error","error":{"type":"overloaded_error","message":"boom"}}`
	if _, err := parseDeepSeekStream(strings.NewReader(streamErr+"\n\n"), 5); err == nil {
		t.Fatal("stream error frame should error")
	}

	// An empty but well-formed stream is "no results", not a failure.
	if res, err := parseDeepSeekStream(strings.NewReader("data: [DONE]\n\n"), 5); err != nil || len(res) != 0 {
		t.Fatalf("empty stream should yield no results and no error, got %v / %v", res, err)
	}
}

// ─── search resilience: retry, chain, cache, throttle ────────────────────────

// scriptedProvider replays one outcome per call, so a test can say "fail, fail,
// hit" without standing up an HTTP server.
type scriptedProvider struct {
	name string
	out  []struct {
		results []SearchResult
		err     error
	}
	calls int
}

func (p *scriptedProvider) Name() string { return p.name }

func (p *scriptedProvider) Search(_ context.Context, _ string, _ int) ([]SearchResult, error) {
	i := p.calls
	p.calls++
	if i >= len(p.out) {
		i = len(p.out) - 1
	}
	return p.out[i].results, p.out[i].err
}

// fastSleep replaces searchSleep for one test and records the waits it was asked
// for, so retry policy can be asserted without spending seconds.
func fastSleep(t *testing.T) *[]time.Duration {
	t.Helper()
	var slept []time.Duration
	old := searchSleep
	searchSleep = func(_ context.Context, d time.Duration) error {
		slept = append(slept, d)
		return nil
	}
	t.Cleanup(func() { searchSleep = old })
	return &slept
}

const ddgsPageWithOneHit = `<html><body><div class="result">
<a class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fexample.com%2Fa">Hit</a>
<a class="result__snippet">Snippet.</a></div></body></html>`

func TestDDGSRetriesRateLimitThenSucceeds(t *testing.T) {
	fastSleep(t)
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		if hits < 3 {
			w.WriteHeader(http.StatusAccepted) // DuckDuckGo's throttle
			return
		}
		_, _ = w.Write([]byte(ddgsPageWithOneHit))
	}))
	defer srv.Close()

	p := &ddgsProvider{client: srv.Client(), endpoint: srv.URL, gate: &searchGate{}}
	res, err := p.Search(context.Background(), "q", 5)
	if err != nil {
		t.Fatalf("Search after retries: %v", err)
	}
	if len(res) != 1 || res[0].URL != "https://example.com/a" {
		t.Fatalf("want the hit from the third attempt, got %+v", res)
	}
	if hits != 3 {
		t.Errorf("want 3 attempts, got %d", hits)
	}
}

func TestDDGSRetriesForbiddenAsThrottle(t *testing.T) {
	// Past the IP's budget DuckDuckGo answers a 403 HTML error page rather than a
	// 429; that must be retried like a throttle, not failed on the first try.
	fastSleep(t)
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		if hits == 1 {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("If this persists, please email us"))
			return
		}
		_, _ = w.Write([]byte(ddgsPageWithOneHit))
	}))
	defer srv.Close()

	p := &ddgsProvider{client: srv.Client(), endpoint: srv.URL, gate: &searchGate{}}
	res, err := p.Search(context.Background(), "q", 5)
	if err != nil || len(res) != 1 {
		t.Fatalf("want a hit after the 403 retry, got %+v / %v", res, err)
	}
	if hits != 2 {
		t.Errorf("want 2 attempts, got %d", hits)
	}
}

func TestDDGSGivesUpAfterAttempts(t *testing.T) {
	slept := fastSleep(t)
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		w.Header().Set("Retry-After", "3")
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()

	p := &ddgsProvider{client: srv.Client(), endpoint: srv.URL, gate: &searchGate{}}
	_, err := p.Search(context.Background(), "q", 5)
	if err == nil || !strings.Contains(err.Error(), "rate-limiting (HTTP 202)") {
		t.Fatalf("want a rate-limit error, got %v", err)
	}
	if hits != ddgsAttempts {
		t.Errorf("want %d attempts, got %d", ddgsAttempts, hits)
	}
	// The server's Retry-After must be honored when it exceeds the default backoff.
	if len(*slept) != ddgsAttempts-1 {
		t.Fatalf("want %d waits between attempts, got %d", ddgsAttempts-1, len(*slept))
	}
	for _, d := range *slept {
		if d != 3*time.Second {
			t.Errorf("Retry-After: 3 should have produced a 3s wait, got %s", d)
		}
	}
}

func TestDDGSZeroResultsIsNotAFailure(t *testing.T) {
	// A 200 carrying DuckDuckGo's error page parses to zero results. It is
	// retried, and if it persists the search is reported as empty, not broken.
	fastSleep(t)
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		_, _ = w.Write([]byte("<html><body>If this persists, please email us.</body></html>"))
	}))
	defer srv.Close()

	p := &ddgsProvider{client: srv.Client(), endpoint: srv.URL, gate: &searchGate{}}
	res, err := p.Search(context.Background(), "q", 5)
	if err != nil {
		t.Fatalf("empty results should not error: %v", err)
	}
	if len(res) != 0 {
		t.Fatalf("want no results, got %+v", res)
	}
	if hits != ddgsAttempts {
		t.Errorf("an empty 200 should be retried: hits=%d", hits)
	}
}

// resetCooldown gives one test a clean process-wide cooldown table, so a failure
// recorded by an earlier test does not reorder the next one's chain.
func resetCooldown(t *testing.T) {
	t.Helper()
	old := searchCooldown
	searchCooldown = &searchCooldownProvider{for_: 3 * time.Minute, down: map[string]time.Time{}}
	t.Cleanup(func() { searchCooldown = old })
}

func TestChainFallsBackWhenPrimaryFails(t *testing.T) {
	resetCooldown(t)
	primary := &scriptedProvider{name: "ddgs", out: []struct {
		results []SearchResult
		err     error
	}{{err: errors.New("DuckDuckGo is rate-limiting (HTTP 202)")}}}
	fallback := &scriptedProvider{name: "keenable", out: []struct {
		results []SearchResult
		err     error
	}{{results: []SearchResult{{Title: "T", URL: "https://a.example", Position: 1}}}}}

	c := &chainProvider{providers: []searchProvider{primary, fallback}}
	res, served, err := c.searchNamed(context.Background(), "q", 5)
	if err != nil {
		t.Fatalf("chain should not fail while a fallback works: %v", err)
	}
	if len(res) != 1 || served != "keenable" {
		t.Fatalf("want the fallback's hit, served=keenable; got %+v served=%q", res, served)
	}
	if primary.calls != 1 || fallback.calls != 1 {
		t.Errorf("each provider should be tried once: primary=%d fallback=%d", primary.calls, fallback.calls)
	}
}

func TestChainTreatsEmptyAnswerAsMissNotError(t *testing.T) {
	resetCooldown(t)
	primary := &scriptedProvider{name: "ddgs", out: []struct {
		results []SearchResult
		err     error
	}{{}}} // answers with nothing, no error
	fallback := &scriptedProvider{name: "keenable", out: []struct {
		results []SearchResult
		err     error
	}{{results: []SearchResult{{Title: "T", URL: "https://a.example", Position: 1}}}}}

	c := &chainProvider{providers: []searchProvider{primary, fallback}}
	res, served, err := c.searchNamed(context.Background(), "q", 5)
	if err != nil || len(res) != 1 || served != "keenable" {
		t.Fatalf("an empty primary should fall through, got %+v served=%q err=%v", res, served, err)
	}
}

func TestChainEmptyEverywhereIsNoResults(t *testing.T) {
	resetCooldown(t)
	empty := func(name string) *scriptedProvider {
		return &scriptedProvider{name: name, out: []struct {
			results []SearchResult
			err     error
		}{{}}}
	}
	c := &chainProvider{providers: []searchProvider{empty("ddgs"), empty("keenable")}}
	res, _, err := c.searchNamed(context.Background(), "q", 5)
	if err != nil {
		t.Fatalf("all-empty is not an error: %v", err)
	}
	if len(res) != 0 {
		t.Fatalf("want no results, got %+v", res)
	}
}

func TestChainReportsEverySourceFailing(t *testing.T) {
	resetCooldown(t)
	boom := func(name string) *scriptedProvider {
		return &scriptedProvider{name: name, out: []struct {
			results []SearchResult
			err     error
		}{{err: errors.New("boom")}}}
	}
	c := &chainProvider{providers: []searchProvider{boom("ddgs"), boom("keenable")}}
	_, err := c.Search(context.Background(), "q", 5)
	if err == nil {
		t.Fatal("expected an error when every source failed")
	}
	if !strings.Contains(err.Error(), "ddgs: boom") || !strings.Contains(err.Error(), "keenable: boom") {
		t.Errorf("error should name every source: %v", err)
	}
}

func TestNewSearchProviderBuildsChain(t *testing.T) {
	cfg := WebSearchConfig{Backend: "ddgs", FallbackBackends: []string{"keenable"}}
	prov, err := newSearchProvider(cfg)
	if err != nil {
		t.Fatalf("chain config should build: %v", err)
	}
	c, ok := prov.(*chainProvider)
	if !ok {
		t.Fatalf("want *chainProvider, got %T", prov)
	}
	if len(c.providers) != 2 || c.providers[0].Name() != "ddgs" || c.providers[1].Name() != "keenable" {
		t.Fatalf("unexpected chain: %v", names(c.providers))
	}
	if c.Name() != "ddgs" {
		t.Errorf("chain Name must report the configured backend, got %q", c.Name())
	}

	// Unknown and keyless-missing fallbacks are skipped, never fatal (and when
	// nothing is left the primary comes back bare).
	for _, fb := range []string{"brave-free", "nope"} {
		prov, err := newSearchProvider(WebSearchConfig{Backend: "ddgs", FallbackBackends: []string{fb, "ddgs"}})
		if err != nil {
			t.Fatalf("fallback %q must not fail the build: %v", fb, err)
		}
		if prov.Name() != "ddgs" {
			t.Errorf("fallback %q: the chain should still report ddgs, got %q", fb, prov.Name())
		}
		if c, ok := prov.(*chainProvider); ok && len(c.providers) != 1 {
			t.Errorf("fallback %q should have been skipped, chain=%v", fb, names(c.providers))
		}
	}

	// No fallbacks: the primary is returned bare, so type assertions keep working.
	bare, err := newSearchProvider(WebSearchConfig{Backend: "keenable"})
	if err != nil {
		t.Fatalf("bare keenable: %v", err)
	}
	if _, ok := bare.(*keenableProvider); !ok {
		t.Fatalf("want *keenableProvider, got %T", bare)
	}
}

func names(ps []searchProvider) []string {
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		out = append(out, p.Name())
	}
	return out
}

func TestWebSearchCachesRepeatedQuery(t *testing.T) {
	webSearchCache = &searchCache{ttl: time.Minute, max: 8, items: map[string]searchCacheItem{}}
	t.Cleanup(func() {
		webSearchCache = &searchCache{ttl: 10 * time.Minute, max: 256, items: map[string]searchCacheItem{}}
	})
	prov := &scriptedProvider{name: "ddgs", out: []struct {
		results []SearchResult
		err     error
	}{{results: []SearchResult{{Title: "T", URL: "https://a.example", Position: 1}}}}}
	run := webSearchRunner(prov)
	in := json.RawMessage(`{"query":"same question","limit":3}`)

	first, err := run(context.Background(), in, nil)
	if err != nil || first.IsError {
		t.Fatalf("first search: %v / %+v", err, first)
	}
	second, err := run(context.Background(), in, nil)
	if err != nil || second.IsError {
		t.Fatalf("cached search: %v / %+v", err, second)
	}
	if prov.calls != 1 {
		t.Errorf("a repeated query should come from cache: provider calls=%d", prov.calls)
	}
	if !strings.Contains(second.Flatten(), `"cached": true`) {
		t.Errorf("cached replay should be marked in the output: %s", second.Flatten())
	}
	// A different query is a different cache entry.
	if _, _ = run(context.Background(), json.RawMessage(`{"query":"other question","limit":3}`), nil); prov.calls != 2 {
		t.Errorf("a different query must not be served from cache: provider calls=%d", prov.calls)
	}
}

func TestWebSearchOutputNamesFallbackSource(t *testing.T) {
	resetCooldown(t)
	webSearchCache = &searchCache{ttl: time.Minute, max: 8, items: map[string]searchCacheItem{}}
	primary := &scriptedProvider{name: "ddgs", out: []struct {
		results []SearchResult
		err     error
	}{{err: errors.New("throttled")}}}
	fallback := &scriptedProvider{name: "keenable", out: []struct {
		results []SearchResult
		err     error
	}{{results: []SearchResult{{Title: "T", URL: "https://a.example", Position: 1}}}}}
	run := webSearchRunner(&chainProvider{providers: []searchProvider{primary, fallback}})

	res, err := run(context.Background(), json.RawMessage(`{"query":"q"}`), nil)
	if err != nil || res.IsError {
		t.Fatalf("search: %v / %+v", err, res)
	}
	out := res.Flatten()
	if !strings.Contains(out, `"backend": "keenable"`) {
		t.Errorf("output should name the source that answered: %s", out)
	}
	if !strings.Contains(out, `"configured_backend": "ddgs"`) {
		t.Errorf("output should name the configured backend when a fallback served it: %s", out)
	}
}

func TestSearchGateSpacesRequests(t *testing.T) {
	slept := fastSleep(t)
	g := &searchGate{gap: 500 * time.Millisecond}
	for i := 0; i < 3; i++ {
		if err := g.wait(context.Background()); err != nil {
			t.Fatalf("wait: %v", err)
		}
	}
	// The first request goes straight out; the next two wait out the gap.
	if len(*slept) != 2 {
		t.Fatalf("want 2 waits for 3 requests, got %d (%v)", len(*slept), *slept)
	}
}

func TestSearchCacheEvictsAndExpires(t *testing.T) {
	c := &searchCache{ttl: 30 * time.Millisecond, max: 2, items: map[string]searchCacheItem{}}
	hit := []SearchResult{{URL: "https://a.example"}}
	c.put("a", hit, "ddgs")
	c.put("b", hit, "ddgs")
	if _, _, ok := c.get("a"); !ok {
		t.Fatal("a should be cached")
	}
	c.put("c", hit, "ddgs") // evicts the oldest entry
	if _, _, ok := c.get("a"); ok {
		t.Error("the oldest entry should have been evicted")
	}
	if _, _, ok := c.get("c"); !ok {
		t.Error("c should be cached")
	}
	time.Sleep(60 * time.Millisecond)
	if _, _, ok := c.get("c"); ok {
		t.Error("an expired entry should not be served")
	}
}

func TestParseRetryAfter(t *testing.T) {
	if got := parseRetryAfter("17"); got != 17*time.Second {
		t.Errorf("delta-seconds: got %s", got)
	}
	if got := parseRetryAfter(""); got != 0 {
		t.Errorf("empty: got %s", got)
	}
	if got := parseRetryAfter("soon"); got != 0 {
		t.Errorf("junk: got %s", got)
	}
	if got := parseRetryAfter("-5"); got != 0 {
		t.Errorf("negative: got %s", got)
	}
	past := time.Now().Add(-time.Hour).UTC().Format(http.TimeFormat)
	if got := parseRetryAfter(past); got != 0 {
		t.Errorf("a past HTTP date should be 0, got %s", got)
	}
	future := time.Now().Add(9 * time.Second).UTC().Format(http.TimeFormat)
	if got := parseRetryAfter(future); got < 7*time.Second || got > 10*time.Second {
		t.Errorf("future HTTP date: got %s", got)
	}
}

func TestDDGSRequestIsGET(t *testing.T) {
	// DuckDuckGo answers a POST from a non-browser client with HTTP 202 nearly
	// every time (measured end to end), so the provider must issue a GET with the
	// query in the URL.
	var method, rawQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, rawQuery = r.Method, r.URL.RawQuery
		_, _ = w.Write([]byte(ddgsPageWithOneHit))
	}))
	defer srv.Close()

	p := &ddgsProvider{client: srv.Client(), endpoint: srv.URL, gate: &searchGate{}}
	if _, err := p.Search(context.Background(), "cve 2026", 3); err != nil {
		t.Fatalf("Search: %v", err)
	}
	if method != http.MethodGet {
		t.Errorf("ddgs must use GET, got %s", method)
	}
	if !strings.Contains(rawQuery, "q=cve+2026") {
		t.Errorf("the query must ride the URL, got %q", rawQuery)
	}
	if !strings.Contains(rawQuery, "kl=wt-wt") {
		t.Errorf("the region hint should still be sent, got %q", rawQuery)
	}
}

func TestChainSkipsACoolingDownSource(t *testing.T) {
	resetCooldown(t)
	primary := &scriptedProvider{name: "ddgs", out: []struct {
		results []SearchResult
		err     error
	}{{err: errors.New("DuckDuckGo is rate-limiting (HTTP 202)")}}}
	fallback := &scriptedProvider{name: "keenable", out: []struct {
		results []SearchResult
		err     error
	}{{results: []SearchResult{{Title: "T", URL: "https://a.example", Position: 1}}}}}
	c := &chainProvider{providers: []searchProvider{primary, fallback}}

	// First search: the primary is tried and fails, the fallback answers.
	if res, served, err := c.searchNamed(context.Background(), "q1", 5); err != nil || len(res) != 1 || served != "keenable" {
		t.Fatalf("first search: %+v served=%q err=%v", res, served, err)
	}
	if primary.calls != 1 {
		t.Fatalf("the primary should have been tried once, got %d", primary.calls)
	}

	// Second search: the primary is cooling down, so it is asked last — the
	// fallback answers without touching it again.
	if res, served, err := c.searchNamed(context.Background(), "q2", 5); err != nil || len(res) != 1 || served != "keenable" {
		t.Fatalf("second search: %+v served=%q err=%v", res, served, err)
	}
	if primary.calls != 1 {
		t.Errorf("a cooling-down primary must not be re-asked: calls=%d", primary.calls)
	}

	// The cooldown is not a ban: once it lapses the primary is tried first again.
	searchCooldown.mu.Lock()
	searchCooldown.down["ddgs"] = time.Now().Add(-time.Second)
	searchCooldown.mu.Unlock()
	if _, _, err := c.searchNamed(context.Background(), "q3", 5); err != nil {
		t.Fatalf("third search: %v", err)
	}
	if primary.calls != 2 {
		t.Errorf("the primary should be retried after the cooldown: calls=%d", primary.calls)
	}
}

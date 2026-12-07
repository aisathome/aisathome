// SPDX-License-Identifier: Apache-2.0
package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	host      = "aisathome.org"
	firefox   = "Mozilla/5.0 (X11; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0"
	chrome    = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/141.0.0.0 Safari/537.36"
	googlebot = "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)"
)

var day1 = time.Date(2026, 10, 19, 10, 0, 0, 0, time.UTC)

type req struct {
	at                          time.Time
	ip, ua, uri, ref, host, how string
	status                      int
}

// line renders a request as Caddy's JSON access log does.
func line(r req) []byte {
	if r.host == "" {
		r.host = host
	}
	if r.how == "" {
		r.how = "GET"
	}
	if r.status == 0 {
		r.status = 200
	}
	if r.at.IsZero() {
		r.at = day1
	}
	h := map[string][]string{"Accept": {"text/html"}, "Cookie": {"REDACTED"}}
	if r.ua != "" {
		h["User-Agent"] = []string{r.ua}
	}
	if r.ref != "" {
		h["Referer"] = []string{r.ref}
	}
	b, _ := json.Marshal(map[string]any{
		"level": "info", "ts": float64(r.at.UnixNano()) / 1e9, "logger": "http.log.access.log0", "msg": "handled request",
		"request": map[string]any{"remote_ip": r.ip, "remote_port": "51234", "client_ip": r.ip, "proto": "HTTP/2.0",
			"method": r.how, "host": r.host, "uri": r.uri, "headers": h},
		"status": r.status, "size": 1234, "resp_headers": map[string][]string{"Content-Type": {"text/html"}},
	})
	return b
}

func newAgg() *Aggregator {
	return NewAggregator(host, &Stats{}, &State{})
}

func TestNoIPUserAgentOrHashInOutput(t *testing.T) {
	a := newAgg()
	ips := []string{"203.0.113.77", "2001:db8::4711", "198.51.100.23"}
	uas := []string{firefox, chrome, "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) Mobile/15E148 UniqueMarker42"}
	for i, ip := range ips {
		a.Add(line(req{ip: ip, ua: uas[i], uri: "/docs/?utm_source=secretquery&q=x", ref: "https://news.ycombinator.com/item?id=4711"}))
	}
	a.Add(line(req{ip: "192.0.2.9", ua: googlebot, uri: "/"}))
	a.Finish(day1)
	out, _ := json.Marshal(a.Stats)
	s := string(out)
	for _, bad := range append(append(ips, uas...), "192.0.2.9", "Googlebot/2.1", "UniqueMarker42", "secretquery",
		"utm_source", "item?id", "REDACTED", "51234", hex.EncodeToString(a.State.Salt)) {
		if strings.Contains(s, bad) {
			t.Errorf("the output contains %q: %s", bad, s)
		}
	}
	for h := range a.seen {
		if strings.Contains(s, h) {
			t.Errorf("the output contains a visitor hash")
		}
	}
	d := a.Stats.Days["2026-10-19"]
	if d.PageViews != 3 || d.Visitors != 3 || d.Pages["/docs/"] != 3 || d.Referrers["news.ycombinator.com"] != 3 {
		t.Errorf("counts: %+v", d)
	}
}

func TestSaltRotatesEachUTCDayAndVisitsCannotBeLinked(t *testing.T) {
	a := newAgg()
	same := req{ip: "203.0.113.5", ua: firefox, uri: "/"}
	same.at = day1
	a.Add(line(same))
	same.uri = "/node/"
	a.Add(line(same)) // same visitor, same day: one visitor
	a.Add(line(req{ip: "203.0.113.6", ua: firefox, uri: "/"}))
	salt1 := append([]byte(nil), a.State.Salt...)
	hash1 := visitorHash(salt1, same.ip, same.ua)
	if len(salt1) != 32 || a.State.Day != "2026-10-19" {
		t.Fatalf("salt %d bytes for %q", len(salt1), a.State.Day)
	}

	// The next UTC day: a new salt, the old one and its hashes are gone.
	same.at = time.Date(2026, 10, 20, 0, 0, 1, 0, time.UTC)
	a.Add(line(same))
	if bytes.Equal(a.State.Salt, salt1) || a.State.Day != "2026-10-20" {
		t.Fatal("the salt did not change with the day")
	}
	if a.seen[hash1] || len(a.seen) != 1 {
		t.Fatalf("yesterday's hashes are still kept: %d", len(a.seen))
	}
	if visitorHash(a.State.Salt, same.ip, same.ua) == hash1 {
		t.Fatal("the same visitor has the same hash on two days")
	}
	// A late line for the previous day still counts as a view, but not as a visitor (no salt).
	a.Add(line(req{at: day1.Add(13 * time.Hour), ip: "203.0.113.7", ua: chrome, uri: "/"}))
	if d1, d2 := a.Stats.Days["2026-10-19"], a.Stats.Days["2026-10-20"]; d1.Visitors != 2 || d1.PageViews != 4 || d2.Visitors != 1 {
		t.Errorf("visitors day 1 %d (views %d), day 2 %d", d1.Visitors, d1.PageViews, d2.Visitors)
	}

	// Without any traffic, the end of the day still destroys the salt.
	salt2 := append([]byte(nil), a.State.Salt...)
	a.Finish(time.Date(2026, 10, 21, 0, 0, 30, 0, time.UTC))
	if bytes.Equal(a.State.Salt, salt2) || a.State.Day != "2026-10-21" || len(a.State.Seen) != 0 {
		t.Fatalf("the salt survived the end of the day: day %s, %d hashes", a.State.Day, len(a.State.Seen))
	}
	// Within a day, Finish keeps the salt and hands the hashes to the next run.
	a.Add(line(req{at: time.Date(2026, 10, 21, 8, 0, 0, 0, time.UTC), ip: "203.0.113.5", ua: firefox, uri: "/"}))
	salt3 := append([]byte(nil), a.State.Salt...)
	a.Finish(time.Date(2026, 10, 21, 8, 1, 0, 0, time.UTC))
	if !bytes.Equal(a.State.Salt, salt3) || len(a.State.Seen) != 1 {
		t.Fatal("Finish within the same day changed the salt or lost the hashes")
	}
}

func TestBotsAndOwnTestsAreCountedSeparately(t *testing.T) {
	a := newAgg()
	for _, ua := range []string{googlebot, "Mozilla/5.0 (compatible; bingbot/2.0)", "curl/8.5.0",
		"python-requests/2.32", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 HeadlessChrome/141.0.0.0 Safari/537.36",
		"Mozilla/5.0 (compatible; SomeNewCrawler/1.0)", "", "Feedly/1.0", "facebookexternalhit/1.1"} {
		a.Add(line(req{ip: "192.0.2.1", ua: ua, uri: "/"}))
	}
	a.Add(line(req{ip: "192.0.2.2", ua: chrome + " aisathome-test", uri: "/devlog/"}))
	a.Add(line(req{ip: "192.0.2.2", ua: "aisathome-smoke", uri: "/"}))
	a.Add(line(req{ip: "192.0.2.3", ua: firefox, uri: "/"}))
	d := a.Stats.Days["2026-10-19"]
	if d.PageViews != 1 || d.Visitors != 1 || d.Pages["/"] != 1 || d.Pages["/devlog/"] != 0 {
		t.Errorf("humans: %+v", d)
	}
	if d.Tests != 2 {
		t.Errorf("tests %d, want 2", d.Tests)
	}
	want := map[string]int{"Googlebot": 1, "bingbot": 1, "curl": 1, "python": 1, "HeadlessChrome": 1, "other": 2,
		"no user agent": 1, "facebookexternalhit": 1}
	if fmt.Sprint(d.Bots) != fmt.Sprint(want) {
		t.Errorf("bots %v, want %v", d.Bots, want)
	}
}

func TestInstallScriptFetchesAreCountedWhateverTheClient(t *testing.T) {
	a := newAgg()
	curl := "curl/8.5.0"
	a.Add(line(req{ip: "203.0.113.5", ua: curl, uri: "/node.sh"}))
	a.Add(line(req{ip: "203.0.113.5", ua: curl, uri: "/node.sh"}))                     // the same client again: one install
	a.Add(line(req{ip: "203.0.113.5", ua: firefox, uri: "/node.sh?x=1"}))              // reading it first: another client
	a.Add(line(req{ip: "203.0.113.6", ua: "Wget/1.21.4", uri: "/node.sh"}))            // another address
	a.Add(line(req{ip: "203.0.113.7", ua: "", uri: "/node.sh"}))                       // no user agent
	a.Add(line(req{ip: "203.0.113.8", ua: googlebot, uri: "/node.sh"}))                // counted, under its name
	a.Add(line(req{ip: "203.0.113.9", ua: curl, uri: "/node.sh", how: "HEAD"}))        // not a fetch of the script
	a.Add(line(req{ip: "203.0.113.9", ua: curl, uri: "/node.sh", status: 304}))        // nor this
	a.Add(line(req{ip: "203.0.113.9", ua: curl + " aisathome-test", uri: "/node.sh"})) // our tests
	a.Add(line(req{ip: "203.0.113.9", ua: curl, uri: "/node.sh", host: "api.aisathome.org"}))
	a.Add(line(req{ip: "203.0.113.5", ua: firefox, uri: "/node/"})) // the same person as a visitor too
	d := a.Stats.Days["2026-10-19"]
	if d.Installs != 5 {
		t.Errorf("installs %d, want 5", d.Installs)
	}
	want := map[string]int{"curl": 2, "browser": 1, "Wget": 1, "no user agent": 1, "Googlebot": 1}
	if fmt.Sprint(d.InstallFetches) != fmt.Sprint(want) {
		t.Errorf("install fetches %v, want %v", d.InstallFetches, want)
	}
	if d.Tests != 1 || d.Visitors != 1 || d.PageViews != 1 || d.Pages["/node.sh"] != 0 {
		t.Errorf("tests %d, visitors %d, views %d, pages %v", d.Tests, d.Visitors, d.PageViews, d.Pages)
	}
	if fmt.Sprint(d.Bots) != fmt.Sprint(map[string]int{"curl": 2}) { // the HEAD and the 304
		t.Errorf("bots %v", d.Bots)
	}
	// The next day the same client counts again; yesterday's hashes are gone.
	a.Add(line(req{at: day1.Add(24 * time.Hour), ip: "203.0.113.5", ua: curl, uri: "/node.sh"}))
	if d2 := a.Stats.Days["2026-10-20"]; d2.Installs != 1 || len(a.seen) != 1 {
		t.Errorf("day 2: installs %d, %d hashes kept", d2.Installs, len(a.seen))
	}
	out, _ := json.Marshal(a.Stats)
	for _, bad := range []string{"203.0.113", "curl/8", "Wget/1"} {
		if strings.Contains(string(out), bad) {
			t.Errorf("the output contains %q: %s", bad, out)
		}
	}
}

func TestAIAssistantsFetchingForAPersonAreNamedApartFromCrawlers(t *testing.T) {
	for ua, want := range map[string]string{
		"Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko; compatible; OAI-SearchBot/1.3; +https://openai.com/searchbot)":            "OAI-SearchBot",
		"Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko); compatible; ChatGPT-User/1.0; +https://openai.com/bot":                   "ChatGPT-User",
		"Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko; compatible; GPTBot/1.2; +https://openai.com/gptbot)":                      "GPTBot",
		"Mozilla/5.0 (compatible; OpenAI-something/1.0)":                                                                              "OpenAI (other)",
		"Claude-SearchBot/1.0 (+Claude-SearchBot@anthropic.com)":                                                                      "Claude-SearchBot",
		"Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko; compatible; Claude-User/1.0; +Claude-User@anthropic.com)":                 "Claude-User",
		"Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko; compatible; ClaudeBot/1.0; +claudebot@anthropic.com)":                     "ClaudeBot",
		"Mozilla/5.0 (compatible; anthropic-ai)":                                                                                      "Anthropic (other)",
		"Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko; compatible; Perplexity-User/1.0; +https://perplexity.ai/perplexity-user)": "Perplexity-User",
		"Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko; compatible; PerplexityBot/1.0; +https://perplexity.ai/perplexitybot)":     "PerplexityBot",
	} {
		if kind, name := classify(ua); kind != kindBot || name != want {
			t.Errorf("classify(%q) = %d %q, want %q", ua, kind, name, want)
		}
	}
	for _, n := range aiUserAgents {
		if !slices.ContainsFunc(botNames, func(b struct{ name, match string }) bool { return b.name == n }) {
			t.Errorf("%q is not a bot name", n)
		}
	}
}

func TestBotFetchesOfTheCrawlerFilesAreCountedByPath(t *testing.T) {
	a := newAgg()
	gpt := "Mozilla/5.0 (compatible; GPTBot/1.2; +https://openai.com/gptbot)"
	a.Add(line(req{ip: "192.0.2.1", ua: gpt, uri: "/llms.txt"}))
	a.Add(line(req{ip: "192.0.2.1", ua: gpt, uri: "/llms.txt?x"}))
	a.Add(line(req{ip: "192.0.2.1", ua: gpt, uri: "/robots.txt", status: 304}))
	a.Add(line(req{ip: "192.0.2.2", ua: googlebot, uri: "/sitemap-index.xml"}))
	a.Add(line(req{ip: "192.0.2.2", ua: googlebot, uri: "/sitemap.xml", status: 301})) // only the files that exist
	a.Add(line(req{ip: "192.0.2.2", ua: googlebot, uri: "/"}))                         // a page: bots only
	a.Add(line(req{ip: "192.0.2.3", ua: firefox, uri: "/llms.txt"}))                   // a person: not counted here
	d := a.Stats.Days["2026-10-19"]
	want := map[string]map[string]int{"/llms.txt": {"GPTBot": 2}, "/robots.txt": {"GPTBot": 1}, "/sitemap-index.xml": {"Googlebot": 1}}
	if fmt.Sprint(d.BotFiles) != fmt.Sprint(want) {
		t.Errorf("bot files %v, want %v", d.BotFiles, want)
	}
	if d.Bots["GPTBot"] != 3 || d.Bots["Googlebot"] != 3 || d.PageViews != 0 {
		t.Errorf("bots %v, views %d", d.Bots, d.PageViews)
	}
}

func TestUTMSourceCountsAsTheReferrerWhenThereIsNone(t *testing.T) {
	a := newAgg()
	a.Add(line(req{ip: "203.0.113.1", ua: firefox, uri: "/node/?utm_source=chatgpt.com"}))
	a.Add(line(req{ip: "203.0.113.2", ua: firefox, uri: "/node/?utm_source=www.Perplexity.ai&utm_medium=x"}))
	a.Add(line(req{ip: "203.0.113.3", ua: firefox, uri: "/node/?utm_source=chatgpt.com", ref: "https://www.reddit.com/r/x/"})) // the Referer wins
	a.Add(line(req{ip: "203.0.113.4", ua: firefox, uri: "/node/?utm_source=chatgpt.com", ref: "https://aisathome.org/"}))      // ours: a click on our own page
	for _, v := range []string{"newsletter", "aisathome.org", "192.0.2.1", "evil.example/x", "a@b.example", "chatgpt.com%2Fx",
		"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef.example", // a token as a label: never kept
		"5f2b9c41d0e8a7b3.example", strings.Repeat("a", 64) + ".example", "x_y.example"} {
		a.Add(line(req{ip: "203.0.113.9", ua: firefox, uri: "/?utm_source=" + v}))
	}
	d := a.Stats.Days["2026-10-19"]
	want := map[string]int{"chatgpt.com": 1, "perplexity.ai": 1, "reddit.com": 1}
	if fmt.Sprint(d.Referrers) != fmt.Sprint(want) {
		t.Errorf("referrers %v, want %v", d.Referrers, want)
	}
	if fmt.Sprint(d.PageReferrers) != fmt.Sprint(map[string]map[string]int{"/node/": want}) {
		t.Errorf("page referrers %v", d.PageReferrers)
	}
}

func TestReferrerIsReducedToItsDomain(t *testing.T) {
	for ref, want := range map[string]string{
		"https://www.reddit.com/r/gridcoin/comments/abc/title/?share_id=x": "reddit.com",
		"https://old.reddit.com/r/gridcoin/":                               "old.reddit.com",
		"https://NEWS.ycombinator.com:443/item?id=1":                       "news.ycombinator.com",
		"android-app://com.reddit.frontpage/":                              "com.reddit.frontpage",
		"https://aisathome.org/docs/":                                      "", // ourselves
		"https://chat.aisathome.org/":                                      "",
		"https://user:pass@example.com/x":                                  "example.com",
		"https://192.0.2.1/":                                               "", // not a domain: could be an address
		"https://[2001:db8::1]/":                                           "",
		"https://localhost/":                                               "",
		"not a url":                                                        "",
		"":                                                                 "",
	} {
		if got := referrerDomain(ref, host); got != want {
			t.Errorf("referrerDomain(%q) = %q, want %q", ref, got, want)
		}
	}
	if got := referrerDomain("https://aisathome.org/", "staging.aisathome.org"); got != "" {
		t.Errorf("prod referring to staging counted as %q", got)
	}
}

func TestPathNormalisation(t *testing.T) {
	for uri, want := range map[string]string{
		"/":                            "/",
		"/index.html":                  "/",
		"/docs/?q=1&utm_source=x":      "/docs/",
		"/docs/index.html?x":           "/docs/",
		"//node//install/":             "/node/install/",
		"/devlog/../about/":            "/about/",
		"/about/privacy/#cookies":      "/about/privacy/",
		"/caf%C3%A9/":                  "/café/",
		"/404.html":                    "/404.html",
		"/devlog/rss.xml?format=x":     "/devlog/rss.xml",
		"/x%00y/":                      "",
		"/bad%zz/":                     "",
		"relative":                     "",
		"/" + strings.Repeat("a", 300): "",
	} {
		got, ok := normalizePath(uri)
		if (want == "") == ok || got != want {
			t.Errorf("normalizePath(%q) = %q, %v; want %q", uri, got, ok, want)
		}
	}
}

func TestOnlySitePagesCount(t *testing.T) {
	a := newAgg()
	for _, r := range []req{
		{uri: "/v1/stats"}, {uri: "/account"}, {uri: "/account/keys"}, {uri: "/stats/user.gz"}, {uri: "/__login"},
		{uri: "/_astro/x.css"}, {uri: "/favicon.svg"}, {uri: "/pagefind/pagefind.js"},
		{uri: "/", host: "api.aisathome.org"}, {uri: "/", host: "chat.aisathome.org"}, {uri: "/", host: "evil.example"},
		{uri: "/", how: "POST"}, {uri: "/", how: "HEAD"}, {uri: "/docs", status: 308}, {uri: "/", status: 500},
	} {
		r.ip, r.ua = "203.0.113.1", firefox
		a.Add(line(r))
	}
	a.Add(line(req{ip: "203.0.113.1", ua: firefox, uri: "/nope/?x=<script>", status: 404}))
	a.Add(line(req{ip: "203.0.113.1", ua: firefox, uri: "/devlog/rss.xml"}))
	a.Add(line(req{ip: "203.0.113.1", ua: firefox, uri: "/docs/", status: 304, host: "aisathome.org:443"}))
	a.Add([]byte("not json"))
	a.Add([]byte(`{"ts":1}`))
	d := a.Stats.Days["2026-10-19"]
	if d == nil || d.PageViews != 1 || d.Pages["/docs/"] != 1 || d.NotFound != 1 || d.Feed != 1 || len(d.Pages) != 1 {
		t.Fatalf("counts: %+v", d)
	}
}

func TestCapsKeepTheFileSmall(t *testing.T) {
	a := newAgg()
	for i := range maxReferrers + 50 {
		a.Add(line(req{ip: "203.0.113.1", ua: firefox, uri: "/", ref: fmt.Sprintf("https://spam%d.example/", i)}))
	}
	d := a.Stats.Days["2026-10-19"]
	if len(d.Referrers) != maxReferrers+1 || d.Referrers[other] != 50 {
		t.Errorf("%d referrers, %d other", len(d.Referrers), d.Referrers[other])
	}
}

func TestReferringDomainsPerPage(t *testing.T) {
	a := newAgg()
	tc := "/science/tauceti/"
	for i, ref := range []string{"https://www.reddit.com/r/gridcoin/comments/abc/?share=x", "https://old.reddit.com/r/x/",
		"https://www.reddit.com/", "https://news.ycombinator.com/item?id=1"} {
		uri := tc
		if i == 0 {
			uri = tc + "index.html?utm_source=secretquery"
		}
		a.Add(line(req{ip: "203.0.113.1", ua: firefox, uri: uri, ref: ref}))
	}
	a.Add(line(req{ip: "203.0.113.2", ua: chrome, uri: "/devlog/", ref: "https://reddit.com/"}))
	a.Add(line(req{ip: "203.0.113.3", ua: chrome, uri: tc})) // no referrer: a view, not a referred one
	// Not counted per page: our own domains, bots, our tests, a 404, a non-page, other hosts.
	a.Add(line(req{ip: "203.0.113.4", ua: firefox, uri: tc, ref: "https://aisathome.org/"}))
	a.Add(line(req{ip: "203.0.113.4", ua: firefox, uri: tc, ref: "https://chat.aisathome.org/c/1"}))
	a.Add(line(req{ip: "192.0.2.1", ua: googlebot, uri: tc, ref: "https://bot.example/"}))
	a.Add(line(req{ip: "192.0.2.1", ua: "Mozilla/5.0 (compatible; SomeNewCrawler/1.0)", uri: tc, ref: "https://crawler.example/"}))
	a.Add(line(req{ip: "192.0.2.2", ua: chrome + " aisathome-test", uri: tc, ref: "https://test.example/"}))
	a.Add(line(req{ip: "203.0.113.5", ua: firefox, uri: "/nope/", ref: "https://missing.example/", status: 404}))
	a.Add(line(req{ip: "203.0.113.5", ua: firefox, uri: "/favicon.svg", ref: "https://asset.example/"}))
	a.Add(line(req{ip: "203.0.113.5", ua: firefox, uri: tc, ref: "https://other-host.example/", host: "chat.aisathome.org"}))
	a.Finish(day1)

	d := a.Stats.Days["2026-10-19"]
	want := map[string]map[string]int{
		tc:         {"reddit.com": 2, "old.reddit.com": 1, "news.ycombinator.com": 1},
		"/devlog/": {"reddit.com": 1},
	}
	if fmt.Sprint(d.PageReferrers) != fmt.Sprint(want) {
		t.Errorf("page_referrers %v, want %v", d.PageReferrers, want)
	}
	if d.Pages[tc] != 7 || d.NotFound != 1 || d.Referrers["reddit.com"] != 3 {
		t.Errorf("the site-wide counts changed: %+v", d)
	}
	out, _ := json.Marshal(a.Stats.Days)
	for _, bad := range []string{"aisathome.org", "secretquery", "comments", "item?id", "bot.example",
		"crawler.example", "test.example", "missing.example", "asset.example", "other-host.example"} {
		if strings.Contains(string(out), bad) {
			t.Errorf("the output contains %q: %s", bad, out)
		}
	}
	if !strings.Contains(string(out), `"page_referrers":{"/devlog/":{"reddit.com":1}`) {
		t.Errorf("JSON field: %s", out)
	}
}

// 404s are kept by path (people only, no query, nothing that does not print, cut short), exact
// while the day runs up to a cap and the top maxNotFoundPaths once it is over.
func TestNotFoundPaths(t *testing.T) {
	a := newAgg()
	long := "/" + strings.Repeat("é", maxNotFoundPathLen) // two bytes a letter: the cut must not split one
	for _, r := range []req{
		{uri: "/old-page/?ref=secretquery"}, {uri: "/old-page/index.html"}, {uri: "/wp-login.php"},
		{uri: "/x%c2%9b31m%e2%80%aey/"}, {uri: long}, {uri: "/bad%ff/"},
		{uri: "/v1/missing", status: 404}, // not the site: not counted at all
	} {
		r.ip, r.ua, r.status = "203.0.113.1", firefox, 404
		a.Add(line(r))
	}
	a.Add(line(req{ip: "192.0.2.1", ua: googlebot, uri: "/bot-only/", status: 404}))
	a.Add(line(req{ip: "192.0.2.2", ua: chrome + " aisathome-test", uri: "/test-only/", status: 404}))
	d := a.Stats.Days["2026-10-19"]
	cut := "/" + strings.Repeat("é", (maxNotFoundPathLen-len("…")-1)/2) + "…"
	if len(cut) > maxNotFoundPathLen {
		t.Fatalf("the test's cut path is %d bytes", len(cut))
	}
	want := map[string]int{"/old-page/": 2, "/wp-login.php": 1, "/x?31m?y/": 1, cut: 1, "/bad?/": 1}
	if fmt.Sprint(d.NotFoundPaths) != fmt.Sprint(want) || d.NotFound != 6 {
		t.Fatalf("not_found %d, paths %v, want %v", d.NotFound, d.NotFoundPaths, want)
	}
	out, _ := json.Marshal(a.Stats.Days)
	for _, bad := range []string{"secretquery", "bot-only", "test-only", "203.0.113.1", "Firefox"} {
		if strings.Contains(string(out), bad) {
			t.Errorf("the output contains %q: %s", bad, out)
		}
	}

	// Who someone is, or a secret, never stays in a path; slugs and dates do.
	for in, want := range map[string]string{
		"/u/jane.doe@example.com/":                         "/u/{email}/",
		"/u/jane.doe%40example.com/x":                      "/u/{email}/x",
		"/203.0.113.9/":                                    "/{ip}/",
		"/2001:db8::1":                                     "/{ip}",
		"/reset/eyJhbGciOiJIUzI1NiJ9.e30.abc":              "/reset/{token}",
		"/r/550e8400-e29b-41d4-a716-446655440000/":         "/r/{token}/",
		"/k/deadbeefdeadbeefdeadbeef":                      "/k/{token}",
		"/call/0701234567":                                 "/call/{number}",
		"/devlog/2026-12-07-release-notes/":                "/devlog/2026-12-07-release-notes/",
		"/science/the-collatz-conjecture-for-small-cases/": "/science/the-collatz-conjecture-for-small-cases/",
		"/science/n116/":                                   "/science/n116/",
	} {
		if p, ok := normalizePath(in); !ok || shortPath(p) != want {
			t.Errorf("shortPath(%q) = %q, want %q", in, shortPath(p), want)
		}
	}

	// A bot-sized burst of one-off paths: capped while the day runs, the top kept after it.
	b := newAgg()
	for i := range maxNotFoundPathsToday + 30 {
		b.Add(line(req{ip: "203.0.113.1", ua: firefox, uri: fmt.Sprintf("/probe%03d", i), status: 404}))
	}
	for range 3 {
		b.Add(line(req{ip: "203.0.113.1", ua: firefox, uri: "/probe199", status: 404}))
	}
	b.Finish(day1)
	m := b.Stats.Days["2026-10-19"].NotFoundPaths
	if len(m) != maxNotFoundPathsToday+1 || m[other] != 30 || m["/probe199"] != 4 {
		t.Fatalf("today: %d paths, (other) %d, /probe199 %d", len(m), m[other], m["/probe199"])
	}
	b.Backlog = true // lines still wait: a past day keeps its full counts
	b.Finish(time.Date(2026, 10, 20, 0, 0, 30, 0, time.UTC))
	if m = b.Stats.Days["2026-10-19"].NotFoundPaths; len(m) != maxNotFoundPathsToday+1 {
		t.Fatalf("cut with a backlog: %d paths", len(m))
	}
	b.Backlog = false
	b.Finish(time.Date(2026, 10, 20, 0, 1, 30, 0, time.UTC))
	m = b.Stats.Days["2026-10-19"].NotFoundPaths
	total := 0
	for _, v := range m {
		total += v
	}
	if len(m) != maxNotFoundPaths+1 || total != maxNotFoundPathsToday+33 || m["/probe199"] != 4 {
		t.Errorf("after the day: %d paths, %d requests, /probe199 %d", len(m), total, m["/probe199"])
	}
}

// Driven run by run (Finish after every minute, as the timer does): the top 20 of a past day
// come from the whole day's counts, not from whoever was ahead when a run ended.
func TestPageReferrersKeepTheDaysBiggestRunByRun(t *testing.T) {
	a := newAgg()
	tc := "/science/tauceti/"
	at := day1
	view := func(ref string) {
		a.Add(line(req{at: at, ip: "203.0.113.1", ua: firefox, uri: tc, ref: ref}))
	}
	for i := range maxPageReferrers { // 20 domains with 2 views each, early
		view(fmt.Sprintf("https://early%02d.example/", i))
		view(fmt.Sprintf("https://early%02d.example/", i))
	}
	a.Finish(at)
	for range 100 { // then reddit.com, one view a minute
		at = at.Add(time.Minute)
		view("https://www.reddit.com/r/gridcoin/")
		a.Finish(at)
	}
	m := a.Stats.Days["2026-10-19"].PageReferrers[tc]
	if m["reddit.com"] != 100 || len(m) != maxPageReferrers+1 {
		t.Fatalf("during the day: reddit.com %d, %d domains: %v", m["reddit.com"], len(m), m)
	}
	a.Finish(time.Date(2026, 10, 20, 0, 1, 0, 0, time.UTC)) // the day is over
	m = a.Stats.Days["2026-10-19"].PageReferrers[tc]
	if m["reddit.com"] != 100 || len(m) != maxPageReferrers+1 || m[other] != 2 || m["early00.example"] != 2 || m["early19.example"] != 0 {
		t.Errorf("after the day: %v", m)
	}
}

func TestPageReferrersAreCapped(t *testing.T) {
	a := newAgg()
	tc := "/science/tauceti/"
	// More one-off spam domains than the day's cap, then real traffic from known sites.
	for i := range maxPageReferrersToday + 50 {
		a.Add(line(req{ip: "198.51.100.1", ua: firefox, uri: tc, ref: fmt.Sprintf("https://spam%03d.example/", i)}))
	}
	a.Finish(day1)
	m := a.Stats.Days["2026-10-19"].PageReferrers[tc]
	if len(m) != maxPageReferrersToday+1 || m[other] != 50 {
		t.Fatalf("today: %d domains, (other) %d", len(m), m[other])
	}
	for i := range 4 {
		a.Add(line(req{ip: "203.0.113.1", ua: firefox, uri: tc, ref: "https://spam000.example/"}))
		a.Add(line(req{ip: "203.0.113.2", ua: chrome, uri: tc, ref: fmt.Sprintf("https://new%d.example/", i)}))
	}
	a.Finish(day1.Add(time.Minute))
	if m := a.Stats.Days["2026-10-19"].PageReferrers[tc]; len(m) != maxPageReferrersToday+1 || m["spam000.example"] != 5 || m[other] != 54 {
		t.Fatalf("today, full: %d domains, spam000 %d, (other) %d", len(m), m["spam000.example"], m[other])
	}
	a.Finish(time.Date(2026, 10, 20, 0, 0, 30, 0, time.UTC))
	m = a.Stats.Days["2026-10-19"].PageReferrers[tc]
	total := 0
	for _, v := range m {
		total += v
	}
	if len(m) != maxPageReferrers+1 || total != maxPageReferrersToday+50+8 || m["spam000.example"] != 5 {
		t.Errorf("after the day: %d domains, %d views: %v", len(m), total, m)
	}
	// A page with few domains is left as it is.
	keep := map[string]int{"a.example": 1, other: 4}
	keepTop(keep, 1)
	if len(keep) != 2 || keep[other] != 4 {
		t.Errorf("keepTop changed a small map: %v", keep)
	}
}

func TestPageReferrersFollowThePathCap(t *testing.T) {
	a := newAgg()
	for i := range maxPaths + 3 {
		a.Add(line(req{ip: "203.0.113.1", ua: firefox, uri: fmt.Sprintf("/p%d/", i), ref: "https://reddit.com/"}))
	}
	d := a.Stats.Days["2026-10-19"]
	if len(d.PageReferrers) != maxPaths+1 || d.PageReferrers[other]["reddit.com"] != 3 {
		t.Errorf("%d pages with referrers, (other) %v", len(d.PageReferrers), d.PageReferrers[other])
	}
}

// Run end to end on a file: new lines are counted once, read lines are freed, a partial line
// waits, the salt stays in the state directory and never reaches the output.
func TestRunReadsFreesAndContinues(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux only")
	}
	dir := t.TempDir()
	logPath, stateDir, out := filepath.Join(dir, "access.log"), filepath.Join(dir, "state"), filepath.Join(dir, "stats.json")
	os.MkdirAll(stateDir, 0o700)
	appendLog := func(b ...[]byte) {
		f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range b {
			f.Write(x)
		}
		f.Close()
	}
	read := func() Stats {
		var s Stats
		b, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(b, &s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	nl := []byte{'\n'}
	appendLog(line(req{ip: "203.0.113.50", ua: firefox, uri: "/"}), nl,
		line(req{ip: "203.0.113.51", ua: chrome, uri: "/node/"}), nl)
	partial := line(req{ip: "203.0.113.52", ua: firefox, uri: "/about/"})
	appendLog(partial[:40])

	if err := Run(host, logPath, stateDir, out, day1.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if d := read().Days["2026-10-19"]; d.PageViews != 2 || d.Visitors != 2 {
		t.Fatalf("first run: %+v", d)
	}
	raw, _ := os.ReadFile(logPath)
	if bytes.Contains(raw, []byte("203.0.113.5")) || bytes.Contains(raw, []byte("Firefox")) {
		t.Fatal("the read lines are still in the log file")
	}
	if !bytes.HasSuffix(raw, partial[:40]) {
		t.Fatal("the partial line was lost")
	}

	appendLog(partial[40:], nl, line(req{ip: "203.0.113.50", ua: firefox, uri: "/docs/"}), nl)
	if err := Run(host, logPath, stateDir, out, day1.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	s := read()
	if d := s.Days["2026-10-19"]; d.PageViews != 4 || d.Visitors != 3 || d.Pages["/about/"] != 1 {
		t.Fatalf("second run: %+v", d)
	}
	var st State
	b, _ := os.ReadFile(filepath.Join(stateDir, "state.json"))
	json.Unmarshal(b, &st)
	if len(st.Salt) != 32 || len(st.Seen) != 3 {
		t.Fatalf("state: salt %d bytes, %d hashes", len(st.Salt), len(st.Seen))
	}
	if fi, _ := os.Stat(filepath.Join(stateDir, "state.json")); fi.Mode().Perm() != 0o600 {
		t.Errorf("state file mode %v", fi.Mode().Perm())
	}
	outRaw, _ := os.ReadFile(out)
	for _, bad := range []string{"203.0.113", "Firefox", "Chrome", hex.EncodeToString(st.Salt), st.Seen[0]} {
		if bytes.Contains(outRaw, []byte(bad)) {
			t.Errorf("the output contains %q", bad)
		}
	}
	raw, _ = os.ReadFile(logPath)
	if len(bytes.Trim(raw, "\x00")) != 0 {
		t.Fatalf("log not fully freed: %q", bytes.Trim(raw, "\x00"))
	}

	// The log is replaced (tmpfs remounted after a reboot): read from its start.
	os.Remove(logPath)
	appendLog(line(req{ip: "203.0.113.60", ua: firefox, uri: "/"}), nl)
	if err := Run(host, logPath, stateDir, out, day1.Add(3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if d := read().Days["2026-10-19"]; d.PageViews != 5 {
		t.Fatalf("after a new log file: %+v", d)
	}
	// No log file at all is fine (nothing served yet).
	os.Remove(logPath)
	if err := Run(host, logPath, stateDir, out, day1.Add(4*time.Minute)); err != nil {
		t.Fatal(err)
	}
}

func TestReport(t *testing.T) {
	s := &Stats{Host: host, Updated: day1, Days: map[string]*Day{
		"2026-10-18": {PageViews: 3, Visitors: 2, Pages: map[string]int{"/": 2, "/devlog/": 1},
			Bots:     map[string]int{"Googlebot": 4, "ChatGPT-User": 2, "Claude-User": 1, "GPTBot": 3},
			BotFiles: map[string]map[string]int{"/llms.txt": {"GPTBot": 3}, "/robots.txt": {"Googlebot": 1}}},
		"2026-10-19": {PageViews: 5, Visitors: 4, Pages: map[string]int{"/": 5}, Referrers: map[string]int{"reddit.com": 2}, Tests: 7,
			PageReferrers: map[string]map[string]int{"/": {"reddit.com": 2}}, Installs: 3, InstallFetches: map[string]int{"curl": 4, "browser": 1},
			NotFound: 6, NotFoundPaths: map[string]int{"/wp-login.php": 5, "/old-page/": 1}},
	}}
	s.Days["2026-10-18"].NotFound, s.Days["2026-10-18"].NotFoundPaths = 4, map[string]int{"/old-page/": 2} // 2 from before paths
	var b bytes.Buffer
	Report(&b, s, 2, 10, day1)
	got := b.String()
	for _, want := range []string{"2026-10-18       3         2", "2026-10-19       5         4", "total            8         6",
		"       7  /", "       2  reddit.com", "       4  Googlebot", "Referring domains by page", "       2  /  reddit.com 2",
		"    7         3\n", "Node install script fetches", "       4  curl", "       1  browser",
		"     10        3      0         0\n", "Bot fetches of /llms.txt", "       3  /llms.txt  GPTBot 3", "       1  /robots.txt  Googlebot 1",
		"Top 404s", "       5  /wp-login.php\n       3  /old-page/\n", "(2 of the 10 404s have no path"} {
		if !strings.Contains(got, want) {
			t.Errorf("report lacks %q:\n%s", want, got)
		}
	}
}

func TestReportPage(t *testing.T) {
	tc := "/science/tauceti/"
	s := &Stats{Host: host, Updated: day1, Days: map[string]*Day{
		"2026-10-17": {Pages: map[string]int{tc: 50}, PageReferrers: map[string]map[string]int{tc: {"old.example": 50}}},
		"2026-10-18": {Pages: map[string]int{tc: 4}, PageReferrers: map[string]map[string]int{tc: {"reddit.com": 3}}},
		"2026-10-19": {Pages: map[string]int{tc: 6, "/": 9}, PageReferrers: map[string]map[string]int{
			tc: {"reddit.com": 2, "news.ycombinator.com": 1, "a.example": 1, "b.example": 1}, "/": {"elsewhere.example": 9}}},
	}}
	var b bytes.Buffer
	ReportPage(&b, s, "/science/tauceti/index.html", 2, 10, day1)
	got := b.String()
	for _, want := range []string{"Referring domains for " + tc, "2026-10-18       4         3  reddit.com 3",
		"2026-10-19       6         5  reddit.com 2, a.example 1, b.example 1, +1 more", "total           10         8",
		"       5  reddit.com", "       1  news.ycombinator.com"} {
		if !strings.Contains(got, want) {
			t.Errorf("page report lacks %q:\n%s", want, got)
		}
	}
	for _, bad := range []string{"old.example", "elsewhere.example"} {
		if strings.Contains(got, bad) {
			t.Errorf("page report shows %q (another day or page):\n%s", bad, got)
		}
	}
}

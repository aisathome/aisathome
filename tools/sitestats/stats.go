// SPDX-License-Identifier: Apache-2.0
package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Stats is the output file: daily aggregates only.
type Stats struct {
	Host    string          `json:"host"`
	Updated time.Time       `json:"updated"`
	Days    map[string]*Day `json:"days"` // UTC day, "2006-01-02"
}

// Day holds one UTC day's counts. See doc.go for what each counts.
type Day struct {
	PageViews int            `json:"page_views"`
	Visitors  int            `json:"visitors"`
	Pages     map[string]int `json:"pages,omitempty"`
	Referrers map[string]int `json:"referrers,omitempty"`
	Feed      int            `json:"feed,omitempty"`
	NotFound  int            `json:"not_found,omitempty"`
	// The same 404s by path (shortPath): exact while the day runs up to maxNotFoundPathsToday
	// paths, the top maxNotFoundPaths once it is over.
	NotFoundPaths map[string]int `json:"not_found_paths,omitempty"`
	Bots          map[string]int `json:"bots,omitempty"`
	Tests         int            `json:"tests,omitempty"`

	// Fetches of the node install script: unique per day (the visitor estimate's method), and
	// all fetches by client (a bot name from botNames, or "browser").
	Installs       int            `json:"installs,omitempty"`
	InstallFetches map[string]int `json:"install_fetches,omitempty"`

	// Bot fetches of the files written for crawlers (botFiles): path -> bot name -> requests.
	BotFiles map[string]map[string]int `json:"bot_files,omitempty"`

	// Page path (a key of Pages) -> referring domain -> page views.
	PageReferrers map[string]map[string]int `json:"page_referrers,omitempty"`
}

// State lives on the tmpfs only: where the log was read up to, and the current day's salt
// and visitor hashes (deleted when the UTC day ends).
type State struct {
	Inode  uint64   `json:"inode"`
	Offset int64    `json:"offset"`
	Day    string   `json:"day,omitempty"`
	Salt   []byte   `json:"salt,omitempty"`
	Seen   []string `json:"seen,omitempty"`
}

// Caps per day, so odd traffic cannot grow the file: the rest is counted under "(other)".
const (
	maxPaths     = 500
	maxReferrers = 300
	other        = "(other)"
	feedPath     = "/devlog/rss.xml"
)

// The node install entry points the site serves itself: `curl -fsSL https://aisathome.org/node.sh | sh`.
// (The Windows installer and the Linux bundle are downloaded from GitHub, not from here.)
var installPaths = []string{"/node.sh"}

// Files written for crawlers and AI tools; bot requests for them are also counted by path.
var botFiles = []string{"/llms.txt", "/robots.txt", "/sitemap-index.xml", "/sitemap-0.xml"}

// AI assistants that fetch a page because a person asked them something just then (not
// crawlers): the closest thing to a visit from an AI answer. Names from botNames.
var aiUserAgents = []string{"ChatGPT-User", "Claude-User", "Perplexity-User"}

// Referring domains per page: while the UTC day runs, exact counts for up to
// maxPageReferrersToday domains per page (new ones beyond go under "(other)"), so the day's
// biggest referrers are known from the whole day's counts. Once the day is over, only the
// maxPageReferrers domains with the most views keep their names; the rest are added together
// under "(other)".
const (
	maxPageReferrers      = 20
	maxPageReferrersToday = 100
)

// 404s by path, kept as the referring domains per page are: exact counts for up to
// maxNotFoundPathsToday paths while the UTC day runs, the maxNotFoundPaths most requested
// once it is over (the rest under "(other)"). A path is cut to maxNotFoundPathLen bytes.
const (
	maxNotFoundPaths      = 50
	maxNotFoundPathsToday = 200
	maxNotFoundPathLen    = 100
)

// Paths on the website host that are not the static site (served by the gateway, or the
// staging password gate), and asset directories that are not pages.
var notSite = []string{"/v1/", "/account", "/stats/", "/__login", "/_astro/", "/pagefind/"}

// Our own automated tests mark their user agent; they are only counted.
var testMarkers = []string{"aisathome-test", "aisathome-smoke"}

// Known bots by name: the first match names the bot (case-insensitive substring).
var botNames = []struct{ name, match string }{
	{"Googlebot", "googlebot"}, {"Google (other)", "google"}, {"bingbot", "bingbot"},
	{"Applebot", "applebot"}, {"DuckDuckBot", "duckduckbot"}, {"YandexBot", "yandex"},
	{"Baiduspider", "baiduspider"}, {"OAI-SearchBot", "oai-searchbot"}, {"ChatGPT-User", "chatgpt-user"},
	{"GPTBot", "gptbot"}, {"OpenAI (other)", "openai"}, {"Claude-SearchBot", "claude-searchbot"},
	{"Claude-User", "claude-user"}, {"ClaudeBot", "claudebot"}, {"Anthropic (other)", "anthropic"},
	{"Perplexity-User", "perplexity-user"}, {"PerplexityBot", "perplexity"},
	{"CCBot", "ccbot"}, {"AhrefsBot", "ahrefs"}, {"SemrushBot", "semrush"}, {"PetalBot", "petalbot"},
	{"MJ12bot", "mj12bot"}, {"DotBot", "dotbot"}, {"Bytespider", "bytespider"},
	{"facebookexternalhit", "facebookexternalhit"}, {"Twitterbot", "twitterbot"},
	{"Discordbot", "discordbot"}, {"Slackbot", "slackbot"}, {"TelegramBot", "telegrambot"},
	{"redditbot", "redditbot"}, {"HeadlessChrome", "headlesschrome"}, {"curl", "curl/"},
	{"Wget", "wget"}, {"python", "python"}, {"Go-http-client", "go-http-client"},
}

// Anything else that says it is automated.
var botGeneric = regexp.MustCompile(`(?i)bot\b|bot/|crawl|spider|slurp|scan|fetch|monitor|preview|` +
	`http-?client|java/|okhttp|libwww|axios|node-fetch|scrapy|headless|lighthouse|uptime|feed|rss|` +
	`zgrab|masscan|nuclei|httpx|wordpress`)

// Caddy's JSON access log line (the fields used here).
type logLine struct {
	TS      float64 `json:"ts"`
	Status  int     `json:"status"`
	Request struct {
		ClientIP string              `json:"client_ip"`
		RemoteIP string              `json:"remote_ip"`
		Method   string              `json:"method"`
		Host     string              `json:"host"`
		URI      string              `json:"uri"`
		Headers  map[string][]string `json:"headers"`
	} `json:"request"`
}

// ip is the client's address as Caddy saw it.
func (l *logLine) ip() string {
	if l.Request.ClientIP != "" {
		return l.Request.ClientIP
	}
	return l.Request.RemoteIP
}

func (l *logLine) header(name string) string {
	if v := l.Request.Headers[name]; len(v) > 0 {
		return v[0]
	}
	return ""
}

// Aggregator adds log lines to the daily counts.
type Aggregator struct {
	Host  string // the website's host name; lines for other hosts are ignored
	Stats *Stats
	State *State
	Rand  io.Reader // the salt's source (crypto/rand)
	// Backlog: this run left log lines unread (the read cap), so a past day may still get
	// lines and keeps its full counts until a run catches up.
	Backlog bool
	seen    map[string]bool
}

// NewAggregator continues from the saved stats and state.
func NewAggregator(host string, stats *Stats, state *State) *Aggregator {
	if stats.Days == nil {
		stats.Days = map[string]*Day{}
	}
	stats.Host = host
	a := &Aggregator{Host: strings.ToLower(host), Stats: stats, State: state, Rand: rand.Reader, seen: map[string]bool{}}
	for _, h := range state.Seen {
		a.seen[h] = true
	}
	return a
}

func (a *Aggregator) day(d string) *Day {
	if a.Stats.Days[d] == nil {
		a.Stats.Days[d] = &Day{}
	}
	return a.Stats.Days[d]
}

// Add counts one access-log line; lines that are not JSON or not for the site are skipped.
func (a *Aggregator) Add(raw []byte) {
	var l logLine
	if json.Unmarshal(raw, &l) != nil || l.TS <= 0 {
		return
	}
	if host := strings.ToLower(stripPort(l.Request.Host)); host != a.Host {
		return
	}
	p, ok := normalizePath(l.Request.URI)
	if !ok || excluded(p) {
		return
	}
	day := time.Unix(int64(l.TS), 0).UTC().Format(time.DateOnly)
	d := a.day(day)
	ua := l.header("User-Agent")
	kind, name := classify(ua)
	if kind == kindTest {
		d.Tests++
		return
	}
	if slices.Contains(installPaths, p) && l.Request.Method == "GET" && l.Status == 200 {
		a.addInstall(d, day, kind, name, l.ip(), ua)
		return
	}
	switch kind {
	case kindBot:
		if d.Bots == nil {
			d.Bots = map[string]int{}
		}
		d.Bots[name]++
		if slices.Contains(botFiles, p) && l.Request.Method == "GET" && (l.Status == 200 || l.Status == 304) {
			if d.BotFiles == nil {
				d.BotFiles = map[string]map[string]int{}
			}
			d.BotFiles[p], _ = bump(d.BotFiles[p], name, len(botNames)+2)
		}
		return
	}
	if l.Status == 404 {
		d.NotFound++
		d.NotFoundPaths, _ = bump(d.NotFoundPaths, shortPath(p), maxNotFoundPathsToday)
		return
	}
	if l.Request.Method != "GET" || (l.Status != 200 && l.Status != 304) {
		return
	}
	if p == feedPath {
		d.Feed++
		return
	}
	if !isPage(p) {
		return
	}
	d.PageViews++
	var page string
	d.Pages, page = bump(d.Pages, p, maxPaths)
	ref := referrerDomain(l.header("Referer"), a.Host)
	if l.header("Referer") == "" {
		ref = utmSource(l.Request.URI, a.Host)
	}
	if ref != "" {
		d.Referrers, _ = bump(d.Referrers, ref, maxReferrers)
		d.addPageReferrer(page, ref)
	}
	if a.useDay(day) {
		h := visitorHash(a.State.Salt, l.ip(), ua)
		if !a.seen[h] {
			a.seen[h] = true
			d.Visitors++
		}
	}
}

// addInstall counts a fetch of the install script, whatever the client: curl and wget are
// what the one-liner uses, so they are not bots here. The client goes into the per-client
// counts (a fixed name, never the user agent), and SHA-256(salt + "install" + IP + user agent)
// into the day's set, which is deleted with the visitors' hashes at the end of the UTC day.
func (a *Aggregator) addInstall(d *Day, day string, kind int, name, ip, ua string) {
	if kind == kindHuman {
		name = "browser"
	}
	d.InstallFetches, _ = bump(d.InstallFetches, name, len(botNames)+3)
	if a.useDay(day) {
		h := installHash(a.State.Salt, ip, ua)
		if !a.seen[h] {
			a.seen[h] = true
			d.Installs++
		}
	}
}

// useDay makes sure the salt is the one for day; false for an earlier day, whose salt is
// already gone (its page views still count, its visitors cannot).
func (a *Aggregator) useDay(day string) bool {
	if day == a.State.Day && len(a.State.Salt) > 0 {
		return true
	}
	if day < a.State.Day {
		return false
	}
	a.newDay(day)
	return true
}

func (a *Aggregator) newDay(day string) {
	salt := make([]byte, 32)
	if _, err := io.ReadFull(a.Rand, salt); err != nil {
		panic("no randomness for the salt: " + err.Error())
	}
	a.State.Day, a.State.Salt, a.seen = day, salt, map[string]bool{}
}

// Finish ends a run: when the UTC day has changed, the old salt and hashes are destroyed even
// without new traffic, and (once no log lines wait) the past days' referring domains per page
// and 404 paths are cut to their tops. It also copies the hashes back into the state.
func (a *Aggregator) Finish(now time.Time) {
	today := now.UTC().Format(time.DateOnly)
	if a.State.Day < today {
		a.newDay(today)
	}
	for key, d := range a.Stats.Days {
		if key >= today || a.Backlog {
			continue // still counting
		}
		for _, m := range d.PageReferrers {
			keepTop(m, maxPageReferrers)
		}
		keepTop(d.NotFoundPaths, maxNotFoundPaths)
	}
	a.State.Seen = a.State.Seen[:0]
	for h := range a.seen {
		a.State.Seen = append(a.State.Seen, h)
	}
	a.Stats.Updated = now.UTC().Truncate(time.Second)
}

// visitorHash is SHA-256(salt + IP + user agent), truncated to 16 bytes for the day's set.
func visitorHash(salt []byte, ip, ua string) string {
	h := sha256.New()
	h.Write(salt)
	h.Write([]byte(ip))
	h.Write([]byte{0})
	h.Write([]byte(ua))
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// installHash is visitorHash with "install" in front of the address (an address never starts
// with a zero byte), so a person who reads the site and fetches the script is in both counts.
func installHash(salt []byte, ip, ua string) string {
	return visitorHash(salt, "\x00install\x00"+ip, ua)
}

const (
	kindHuman = iota
	kindBot
	kindTest
)

func classify(ua string) (kind int, name string) {
	low := strings.ToLower(ua)
	for _, m := range testMarkers {
		if strings.Contains(low, m) {
			return kindTest, ""
		}
	}
	if strings.TrimSpace(ua) == "" {
		return kindBot, "no user agent"
	}
	for _, b := range botNames {
		if strings.Contains(low, b.match) {
			return kindBot, b.name
		}
	}
	if botGeneric.MatchString(ua) || !strings.HasPrefix(ua, "Mozilla/") {
		return kindBot, "other"
	}
	return kindHuman, ""
}

// normalizePath reduces a request URI to its path: no query or fragment, decoded, cleaned,
// "index.html" folded into its directory. False for anything odd.
func normalizePath(uri string) (string, bool) {
	if i := strings.IndexAny(uri, "?#"); i >= 0 {
		uri = uri[:i]
	}
	p, err := url.PathUnescape(uri)
	if err != nil || !strings.HasPrefix(p, "/") || len(p) > 256 {
		return "", false
	}
	for _, r := range p {
		if r < 0x20 || r == 0x7f {
			return "", false
		}
	}
	dir := strings.HasSuffix(p, "/")
	p = path.Clean(p)
	if dir && p != "/" {
		p += "/"
	}
	if strings.HasSuffix(p, "/index.html") {
		p = strings.TrimSuffix(p, "index.html")
	}
	return p, true
}

// shortPath is a 404's path as stored and printed: a path segment that holds an email address,
// an IP address, a long number or a token-like string is replaced by a placeholder (redact), the
// rest is valid UTF-8 with anything that does not print (a terminal control, a direction mark)
// as "?", and the whole is at most maxNotFoundPathLen bytes ("…" at the end when cut). The path
// has no query string already (normalizePath).
func shortPath(p string) string {
	segs := strings.Split(p, "/")
	for i, seg := range segs {
		segs[i] = redact(seg)
	}
	p = strings.Map(func(r rune) rune {
		if r == utf8.RuneError || !unicode.IsPrint(r) {
			return '?'
		}
		return r
	}, strings.ToValidUTF8(strings.Join(segs, "/"), "?"))
	if len(p) <= maxNotFoundPathLen {
		return p
	}
	const ellipsis = "…"
	cut := maxNotFoundPathLen - len(ellipsis)
	for cut > 0 && !utf8.RuneStart(p[cut]) {
		cut--
	}
	return p[:cut] + ellipsis
}

var uuidRe = regexp.MustCompile(`(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)

// redact replaces a path segment that may say who someone is or hold a secret: "{email}" for one
// with an "@", "{ip}" for an IP address, "{token}" for a UUID or a word (between - _ . ~ +) of 16
// or more characters mixing letters and digits, or of 16 or more hex digits, and "{number}" for
// a word of 7 or more digits (a phone or account number). Page slugs and dates are left alone.
func redact(seg string) string {
	switch {
	case strings.Contains(seg, "@"):
		return "{email}"
	case net.ParseIP(seg) != nil:
		return "{ip}"
	case uuidRe.MatchString(seg):
		return "{token}"
	}
	for _, w := range strings.FieldsFunc(seg, func(r rune) bool { return strings.ContainsRune("-_.~+", r) }) {
		digits, letters, hex := 0, 0, 0
		for _, r := range w {
			switch {
			case r >= '0' && r <= '9':
				digits++
				hex++
			case r >= 'a' && r <= 'f', r >= 'A' && r <= 'F':
				letters++
				hex++
			case unicode.IsLetter(r):
				letters++
			}
		}
		n := utf8.RuneCountInString(w)
		switch {
		case n >= 16 && (hex == n || digits > 0 && letters > 0):
			return "{token}"
		case n >= 7 && digits == n:
			return "{number}"
		}
	}
	return seg
}

func excluded(p string) bool {
	for _, x := range notSite {
		if strings.HasPrefix(p, x) {
			return true
		}
	}
	return false
}

func isPage(p string) bool { return strings.HasSuffix(p, "/") || strings.HasSuffix(p, ".html") }

var domainRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)

// referrerDomain reduces a Referer header to the referring site's domain ("www." dropped);
// empty for none, our own domains, or anything that is not a domain name.
func referrerDomain(ref, own string) string {
	if ref == "" {
		return ""
	}
	u, err := url.Parse(ref)
	if err != nil {
		return ""
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	host = strings.TrimPrefix(host, "www.")
	tld := host[strings.LastIndexByte(host, '.')+1:]
	if len(host) > 253 || !domainRe.MatchString(host) || strings.Trim(tld, "0123456789") == "" { // an IPv4 address

		return ""
	}
	if host == own || strings.HasSuffix(host, "."+own) || strings.HasSuffix(own, "."+host) {
		return ""
	}
	return host
}

// utmSource is the domain a link names in its utm_source tag (ChatGPT adds
// ?utm_source=chatgpt.com to the links in its answers), reduced as a Referer is; empty when the
// value is not a domain name ("newsletter") or is ours.
func utmSource(uri, own string) string {
	i := strings.IndexByte(uri, '?')
	if i < 0 {
		return ""
	}
	q, _ := url.ParseQuery(uri[i+1:])
	v := q.Get("utm_source")
	if v == "" || strings.ContainsAny(v, "/:@?#\\ ") || !plainDomain(v) {
		return ""
	}
	return referrerDomain("https://"+v+"/", own)
}

// plainDomain: v reads as a site's domain name, not a tracking token dressed as one: at most 253
// characters, labels of 1-63 letters, digits and hyphens, and no label that is a long run of hex
// digits (an id or a hash), so only a domain such as chatgpt.com is ever kept.
func plainDomain(v string) bool {
	if len(v) > 253 {
		return false
	}
	for _, l := range strings.Split(strings.TrimSuffix(v, "."), ".") {
		if l == "" || len(l) > 63 {
			return false
		}
		hex := len(l) >= 16
		for _, c := range l {
			switch {
			case c >= '0' && c <= '9':
			case c >= 'a' && c <= 'f', c >= 'A' && c <= 'F':
			case c >= 'g' && c <= 'z', c >= 'G' && c <= 'Z', c == '-':
				hex = false
			default:
				return false
			}
		}
		if hex {
			return false
		}
	}
	return true
}

func stripPort(h string) string {
	if i := strings.LastIndexByte(h, ':'); i >= 0 && !strings.Contains(h[i:], "]") {
		return h[:i]
	}
	return h
}

// bump counts k, or "(other)" once m holds limit keys; it returns the key it counted.
func bump(m map[string]int, k string, limit int) (map[string]int, string) {
	if m == nil {
		m = map[string]int{}
	}
	if _, ok := m[k]; !ok && len(m) >= limit {
		k = other
	}
	m[k]++
	return m, k
}

// addPageReferrer counts a page view from domain ref under page (a key of d.Pages).
func (d *Day) addPageReferrer(page, ref string) {
	if d.PageReferrers == nil {
		d.PageReferrers = map[string]map[string]int{}
	}
	d.PageReferrers[page], _ = bump(d.PageReferrers[page], ref, maxPageReferrersToday)
}

// keepTop keeps the n domains with the most views (ties: alphabetical) and adds the rest
// together under "(other)".
func keepTop(m map[string]int, n int) {
	if _, ok := m[other]; len(m) <= n || (ok && len(m) <= n+1) {
		return
	}
	kept := 0
	for _, k := range topKeys(m) {
		if k == other {
			continue
		}
		if kept < n {
			kept++
			continue
		}
		m[other] += m[k]
		delete(m, k)
	}
}

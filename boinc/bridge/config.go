// The bridge's configuration file.
//
// SPDX-License-Identifier: Apache-2.0
package bridge

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/aisathome/aisathome/node/setup"
	"github.com/aisathome/aisathome/protocol"
)

// Config is the bridge's JSON configuration. Paths in it are as the bridge sees them (in its
// container: the project directory mounted where BOINC's tools expect it).
type Config struct {
	// Gateway is the gateway's base URL ("https://api.example.org").
	Gateway string `json:"gateway"`
	// Connector is the connector's id at the gateway ("boinc").
	Connector string `json:"connector"`
	// KeyFile holds the connector key (one line). Only the bridge reads it.
	KeyFile string `json:"key_file"`
	// PilotGateway is legacy, for app versions before 1.04: the node WebSocket a pilot connects to
	// ("wss://api.example.org/v1/node/connect"), repeated on every work unit's command line. From
	// 1.04 on the gateway is in the app version's signed job.xml (job-staging.xml for a staging
	// app), the pilot refuses a work unit's gateway that differs, and this stays unset: a work unit
	// comes from the project's server, which signs nothing.
	PilotGateway string `json:"pilot_gateway,omitempty"`

	// ProjectDir is the BOINC project's directory (bin/, templates/, download/, config.xml).
	ProjectDir string `json:"project_dir"`
	// App is the BOINC app of the pilots (default "pilot"), without Tiers.
	App string `json:"app,omitempty"`
	// Batch tags the bridge's work units (create_work --batch) and is how it tells them from
	// other work units in the same project: a test work unit made by hand, or a second bridge
	// that serves another gateway. 1 or more; never shared by two bridges.
	Batch int `json:"batch"`
	// WUTemplate and ResultTemplate, relative to ProjectDir (default templates/pilot_in and
	// templates/pilot_out).
	WUTemplate     string `json:"wu_template,omitempty"`
	ResultTemplate string `json:"result_template,omitempty"`
	// DraftWUTemplate, relative to ProjectDir (default templates/pilot_draft_in): the input template of
	// the work units of a tier with its own drafter (Tier.Draft), whose files are the model, the drafter
	// and the credential, with a disk bound that covers both models.
	DraftWUTemplate string `json:"draft_wu_template,omitempty"`
	// Model is the pilot's model, a remote sticky file (create_work --remote_file), without Tiers.
	Model RemoteFile `json:"model"`
	// Tiers, if set, replaces App and Model: one entry per pilot tier of the gateway's connector
	// (its pilot_tiers), each with its own BOINC app (whose plan classes admit only the cards that
	// hold the tier's model) and model. The bridge creates each tier's pilots in its app, so a work
	// unit's model always fits the hosts BOINC may send it to.
	Tiers []Tier `json:"tiers,omitempty"`
	// TargetHost, if set, assigns every work unit to this BOINC host (create_work --target_host;
	// the project needs enable_assignment). For a bridge that feeds one test host; it wins over a
	// chat pilot's target host.
	TargetHost int64 `json:"target_host,omitempty"`
	// DeadlineHours: the deadline a new pilot gets at the gateway, after which its credential is
	// refused (default 60). An unsent work unit whose pilot has less than MinRunwayHours left is
	// cancelled, so with the defaults a credential waits unsent for at most 6 hours.
	DeadlineHours int `json:"deadline_hours,omitempty"`
	// MinRunwayHours: at least the work unit's delay_bound plus a pilot's run (default 54: 48 h
	// and 4 h, plus 2).
	MinRunwayHours int `json:"min_runway_hours,omitempty"`
	// UnconnectedMinutes: a pilot that BOINC sent this long ago to a host that ran a task of its app
	// before, and that has never connected to the gateway, is cancelled (cancel_jobs) and reported, so
	// it no longer holds one of the connector's pilots for the work unit's two days (default 120).
	UnconnectedMinutes int `json:"unconnected_minutes,omitempty"`
	// FirstUnconnectedMinutes: the same for a host that never ran a task of the pilot's app, whose
	// client downloads the model (13-14 GB) first (default 360, at least UnconnectedMinutes). The
	// clock runs from the send, and the download and the client's own queue count: a volunteer's
	// line of about 15 Mbit/s takes 2 hours for the model, and at 120 minutes such hosts lost their
	// first pilot while still downloading it, then ran the next one at once.
	FirstUnconnectedMinutes int `json:"first_unconnected_minutes,omitempty"`

	// CreditDir is where the bridge writes each pilot's final credit for the validator (default
	// ProjectDir/credit).
	CreditDir string `json:"credit_dir,omitempty"`
	// ZeroCredit writes 0 for every pilot: a bridge whose pilots serve a test gateway grants no
	// BOINC credit.
	ZeroCredit bool `json:"zero_credit,omitempty"`
	// Validator, if set, is the app's validator (boinc/validator), relative to ProjectDir
	// ("bin/pilot_validator"): the bridge runs it on each work unit right after writing its credit
	// file. It must not also run as a daemon for the app: a daemon cannot wait for the file.
	Validator string `json:"validator,omitempty"`
	// MaxGrantedCredit caps one result's credit in the validator (--max_granted_credit); needed
	// with Validator and GrantUnreported. The gateway caps a pilot's credit too (max_credit_per_pilot).
	MaxGrantedCredit float64 `json:"max_granted_credit,omitempty"`
	// GrantUnreported, if set, is the pilot app's grant program (boinc/validator,
	// pilot_grant_unreported), relative to ProjectDir ("bin/pilot_grant_unreported"): the bridge runs
	// it on a result its host never reported (no reply by the deadline, or the client detached) or
	// reported as failed (a client error) once the gateway's credit for that pilot is final, more
	// than 0 and not withheld, and the pilot was bound to the result's host and user. Without it such
	// a result earns nothing in BOINC.
	GrantUnreported string `json:"grant_unreported,omitempty"`

	// WebURL is the project's web root on its own web server, for the stock RPCs
	// ("http://apache/project/"). The account RPCs take their parameters in the query string, so
	// the web server should keep them out of its access log.
	WebURL string `json:"web_url"`
	// InviteCodeFile holds the project's invitation code for account creation by RPC, if it has
	// one (INVITE_CODES_RPC).
	InviteCodeFile string `json:"invite_code_file,omitempty"`
	// PasswordSecretFile holds a secret of at least 32 characters (one line) that the passwords of
	// users made without one are derived from, so that "Show my BOINC password" outlives a new
	// connector key. Without it they are derived from the connector key. Set once and never
	// changed: a user made with it can show their password only while it stays the same.
	PasswordSecretFile string `json:"password_secret_file,omitempty"`

	// DBDSNFile holds a Go MySQL driver DSN ("user:password@tcp(host:3306)/dbname") for the
	// project's database, best a user that may only SELECT. Without it, the bridge reads
	// db_host, db_name, db_user and db_passwd from ProjectDir/config.xml.
	DBDSNFile string `json:"db_dsn_file,omitempty"`

	// PollSeconds: how often people's requests, binds and ends are looked at (default 10).
	// DemandSeconds: how often demand and credit are (default 60).
	PollSeconds   int `json:"poll_seconds,omitempty"`
	DemandSeconds int `json:"demand_seconds,omitempty"`

	// HostReport: every HostReportMinutes (default 5) the bridge counts the BOINC hosts that contacted the
	// scheduler in the last HostWindowMinutes (default 15), by what they could run, and posts the counts to
	// the gateway (hosts.go). It reads host (rpc_time, os_name, serialnum, misc), app_version and platform,
	// so the database user needs SELECT on them; off by default.
	HostReport        bool `json:"host_report,omitempty"`
	HostReportMinutes int  `json:"host_report_minutes,omitempty"`
	HostWindowMinutes int  `json:"host_window_minutes,omitempty"`
	// PlanClassSpec, relative to ProjectDir (default plan_class_spec.xml): the plan classes' thresholds the
	// host report compares with.
	PlanClassSpec string `json:"plan_class_spec,omitempty"`
}

// Tier is one pilot tier: its name at the gateway, its BOINC app and its model.
type Tier struct {
	Name  string     `json:"name"`
	App   string     `json:"app"`
	Model RemoteFile `json:"model"`
	// NodeTier is the node's engine tier for the model (the pilot's --tier, node/setup/tiers.json's
	// name: "standard", "big", "muse-std" ...); default Name. The work unit's command line names it, so
	// the pilot runs the model with its own tier's context and model name whatever the app version's
	// job.xml says.
	NodeTier string `json:"node_tier,omitempty"`
	// Draft is the tier's own draft model, set exactly when the node's tier has one (tiers.json's
	// draft: url, size, md5; muse-big's DFlash drafter): a second remote sticky file of the tier's work
	// units, after the model (open name drafter.gguf, which job.xml hands the pilot as --drafter).
	// Their input template is DraftWUTemplate.
	Draft *RemoteFile `json:"draft,omitempty"`
}

// nodeTier is the pilot's --tier for t ("" without tiers: job.xml's).
func (t Tier) nodeTier() string {
	if t.NodeTier != "" {
		return t.NodeTier
	}
	return t.Name
}

// RemoteFile is a file clients download from its own URL, with BOINC's size and MD5.
type RemoteFile struct {
	URL    string `json:"url"`
	NBytes int64  `json:"nbytes"`
	MD5    string `json:"md5"`
}

var (
	md5Re     = regexp.MustCompile(`^[0-9a-f]{32}$`)
	appNameRe = regexp.MustCompile(`^[A-Za-z0-9_]{1,64}$`)
)

// LoadConfig reads and checks a configuration file.
func LoadConfig(path string) (Config, error) {
	var c Config
	b, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	if err := c.check(); err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

func (c *Config) check() error {
	var errs []error
	bad := func(f string, a ...any) { errs = append(errs, fmt.Errorf(f, a...)) }
	if u, err := url.Parse(c.Gateway); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.RawQuery != "" {
		bad("gateway: the gateway's base URL, https://host")
	}
	c.Gateway = strings.TrimRight(c.Gateway, "/")
	if !protocol.ValidConnectorID(c.Connector) {
		bad("connector: the connector's id at the gateway")
	}
	if c.KeyFile == "" {
		bad("key_file: the file with the connector key")
	}
	if c.PilotGateway != "" {
		if u, err := url.Parse(c.PilotGateway); err != nil || (u.Scheme != "wss" && u.Scheme != "ws") || u.Host == "" ||
			u.Path != "/v1/node/connect" || u.RawQuery != "" {
			bad("pilot_gateway: wss://host/v1/node/connect (legacy: only for app versions before 1.04)")
		}
	}
	if !filepath.IsAbs(c.ProjectDir) {
		bad("project_dir: the BOINC project's directory, an absolute path")
	}
	if len(c.Tiers) > 0 {
		if c.App != "" || c.Model != (RemoteFile{}) {
			bad("tiers: replaces app and model; set either tiers or app and model")
		}
		names, apps := map[string]bool{}, map[string]bool{}
		for i, t := range c.Tiers {
			if !protocol.ValidTierName(t.Name) {
				bad("tiers[%d].name: the tier's name at the gateway (lower-case letters, digits, '_' and '-')", i)
			}
			if !appNameRe.MatchString(t.App) {
				bad("tiers[%d].app: a BOINC app name", i)
			}
			if t.NodeTier != "" && !protocol.ValidTierName(t.NodeTier) { // the node's tiers have the same form
				bad("tiers[%d].node_tier: the node's tier (node/setup/tiers.json's name)", i)
			}
			// BOINC's database compares app names without case: Pilot and pilot are one app.
			if names[t.Name] || apps[strings.ToLower(t.App)] {
				bad("tiers[%d]: every tier has its own name and app", i)
			}
			names[t.Name], apps[strings.ToLower(t.App)] = true, true
			checkModel(fmt.Sprintf("tiers[%d] (%s).model", i, t.Name), t.Model, bad)
			if t.Draft != nil {
				checkModel(fmt.Sprintf("tiers[%d] (%s).draft", i, t.Name), *t.Draft, bad)
			}
			checkDraft(i, t, bad)
		}
	} else {
		if c.App == "" {
			c.App = "pilot"
		}
		if !appNameRe.MatchString(c.App) {
			bad("app: a BOINC app name")
		}
		checkModel("model", c.Model, bad)
	}
	if c.Batch < 1 {
		bad("batch: 1 or more, this bridge's own")
	}
	if c.WUTemplate == "" {
		c.WUTemplate = "templates/pilot_in"
	}
	if c.ResultTemplate == "" {
		c.ResultTemplate = "templates/pilot_out"
	}
	if c.DraftWUTemplate == "" {
		c.DraftWUTemplate = "templates/pilot_draft_in"
	}
	if (c.Validator != "" || c.GrantUnreported != "") && c.MaxGrantedCredit <= 0 {
		bad("max_granted_credit: needed with validator and grant_unreported, more than 0")
	}
	for _, t := range []string{c.WUTemplate, c.ResultTemplate, c.DraftWUTemplate, c.Validator, c.GrantUnreported} {
		if t == "" {
			continue
		}
		if filepath.IsAbs(t) || strings.HasPrefix(filepath.Clean(t), "..") || strings.HasPrefix(t, "-") {
			bad("templates, validator and grant_unreported: paths relative to project_dir")
		}
	}
	if c.TargetHost < 0 {
		bad("target_host: a BOINC host id")
	}
	if c.DeadlineHours == 0 {
		c.DeadlineHours = 60
	}
	if c.MinRunwayHours == 0 {
		c.MinRunwayHours = 54
	}
	if c.DeadlineHours < 1 || c.MinRunwayHours < 1 || c.MinRunwayHours >= c.DeadlineHours {
		bad("deadline_hours must be more than min_runway_hours")
	}
	if c.UnconnectedMinutes == 0 {
		c.UnconnectedMinutes = 120
	}
	if c.UnconnectedMinutes < 10 {
		bad("unconnected_minutes: at least 10 (a host may take minutes to download the model)")
	}
	// The default never refuses a configuration that loaded before first_unconnected_minutes existed,
	// even one whose unconnected_minutes is longer than the deadline.
	if c.FirstUnconnectedMinutes == 0 {
		c.FirstUnconnectedMinutes = max(c.UnconnectedMinutes, min(360, c.DeadlineHours*60))
	}
	if c.FirstUnconnectedMinutes < c.UnconnectedMinutes {
		bad("first_unconnected_minutes: at least unconnected_minutes (a first task also downloads the model)")
	}
	if c.FirstUnconnectedMinutes > max(c.DeadlineHours*60, c.UnconnectedMinutes) { // also keeps the duration from overflowing
		bad("first_unconnected_minutes: at most deadline_hours (the pilot's credential is refused then)")
	}
	if c.CreditDir == "" && filepath.IsAbs(c.ProjectDir) {
		c.CreditDir = filepath.Join(c.ProjectDir, "credit")
	}
	if !filepath.IsAbs(c.CreditDir) {
		bad("credit_dir: an absolute path")
	}
	if u, err := url.Parse(c.WebURL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.RawQuery != "" {
		bad("web_url: the project's web root, http://host/project/")
	}
	if !strings.HasSuffix(c.WebURL, "/") {
		c.WebURL += "/"
	}
	if c.PollSeconds == 0 {
		c.PollSeconds = 10
	}
	if c.DemandSeconds == 0 {
		c.DemandSeconds = 60
	}
	if c.PollSeconds < 1 || c.DemandSeconds < c.PollSeconds {
		bad("poll_seconds 1 or more, demand_seconds at least poll_seconds")
	}
	if c.HostReportMinutes == 0 {
		c.HostReportMinutes = 5
	}
	if c.HostWindowMinutes == 0 {
		c.HostWindowMinutes = 15
	}
	if c.PlanClassSpec == "" {
		c.PlanClassSpec = "plan_class_spec.xml"
	}
	if c.HostReportMinutes < 1 || c.HostWindowMinutes < 1 || c.HostWindowMinutes > 24*60 {
		bad("host_report_minutes 1 or more, host_window_minutes 1 to 1440")
	}
	if filepath.IsAbs(c.PlanClassSpec) || strings.HasPrefix(filepath.Clean(c.PlanClassSpec), "..") {
		bad("plan_class_spec: a path relative to project_dir")
	}
	return errors.Join(errs...)
}

func checkModel(field string, m RemoteFile, bad func(string, ...any)) {
	if u, err := url.Parse(m.URL); err != nil || u.Scheme != "https" || u.Host == "" {
		bad("%s.url: https", field)
	}
	switch {
	case m.MD5 == "":
		// BOINC's remote files need an MD5 (create_work --remote_file); a tier without one cannot be served.
		bad("%s.md5: missing; BOINC needs each remote file's MD5 (node/setup/tiers.json's md5 for this file)", field)
	case m.NBytes <= 0 || !md5Re.MatchString(m.MD5):
		bad("%s: nbytes and md5 (32 lower-case hex digits)", field)
	}
}

// checkDraft holds tier i's draft to the node's tier (node/setup/tiers.json, embedded): a node tier with
// its own drafter needs the tier's draft, the same file, since the pilot refuses such a tier's work unit
// without it; one without a drafter takes none. A node tier this code does not know is not checked.
func checkDraft(i int, t Tier, bad func(string, ...any)) {
	nt, ok := nodeTier(t.nodeTier())
	if !ok {
		return
	}
	switch {
	case nt.Draft == nil && t.Draft != nil:
		bad("tiers[%d] (%s).draft: the node's tier %s has no drafter (node/setup/tiers.json)", i, t.Name, nt.Name)
	case nt.Draft != nil && t.Draft == nil:
		bad("tiers[%d] (%s).draft: missing; the node's tier %s speculates with its own drafter, "+
			"a second file of its work units (url, nbytes and md5 from node/setup/tiers.json's draft)", i, t.Name, nt.Name)
	case nt.Draft != nil && (t.Draft.URL != nt.Draft.Model.URL || t.Draft.NBytes != nt.Draft.Model.Size):
		bad("tiers[%d] (%s).draft: url and nbytes must be node/setup/tiers.json's draft of tier %s", i, t.Name, nt.Name)
	}
}

// nodeTier is the node's tier called name, of any family (tier names are unique across families).
func nodeTier(name string) (setup.Tier, bool) {
	for _, t := range setup.AllTiers {
		if t.Name == name {
			return t, true
		}
	}
	return setup.Tier{}, false
}

// wuTemplate is the input template of tier t's work units.
func (c *Config) wuTemplate(t Tier) string {
	if t.Draft != nil {
		return c.DraftWUTemplate
	}
	return c.WUTemplate
}

// tiers is the bridge's tiers: Tiers, or without them one unnamed tier of App and Model (a
// gateway connector without pilot_tiers).
func (c *Config) tiers() []Tier {
	if len(c.Tiers) > 0 {
		return c.Tiers
	}
	return []Tier{{App: c.App, Model: c.Model}}
}

// tierOfApp is the tier whose BOINC app is app.
func (c *Config) tierOfApp(app string) (Tier, bool) {
	for _, t := range c.tiers() {
		if t.App == app {
			return t, true
		}
	}
	return Tier{}, false
}

// Apps is the BOINC apps of the bridge's tiers.
func (c *Config) Apps() []string {
	var out []string
	for _, t := range c.tiers() {
		out = append(out, t.App)
	}
	return out
}

// unconnected is how long after BOINC sent j the bridge waits for its pilot to connect.
func (c *Config) unconnected(j Job) time.Duration {
	if !j.RanBefore {
		return time.Duration(c.FirstUnconnectedMinutes) * time.Minute
	}
	return time.Duration(c.UnconnectedMinutes) * time.Minute
}
func (c *Config) poll() time.Duration   { return time.Duration(c.PollSeconds) * time.Second }
func (c *Config) demand() time.Duration { return time.Duration(c.DemandSeconds) * time.Second }

// ReadSecret reads a one-line secret file.
func ReadSecret(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	s := strings.TrimSpace(string(b))
	if s == "" || strings.ContainsAny(s, "\r\n") {
		return "", fmt.Errorf("%s: one line expected", path)
	}
	return s, nil
}

// dbSettings are the database settings in the project's config.xml (what BOINC's own programs
// use).
type dbSettings struct{ Host, Name, User, Passwd string }

func projectDB(projectDir string) (dbSettings, error) {
	var d dbSettings
	b, err := os.ReadFile(filepath.Join(projectDir, "config.xml"))
	if err != nil {
		return d, err
	}
	get := func(tag string) string {
		m := regexp.MustCompile(`<` + tag + `>\s*([^<]*?)\s*</` + tag + `>`).FindSubmatch(b)
		if m == nil {
			return ""
		}
		return xmlUnescape(string(m[1]))
	}
	d = dbSettings{Host: get("db_host"), Name: get("db_name"), User: get("db_user"), Passwd: get("db_passwd")}
	if d.Name == "" || d.User == "" {
		return d, errors.New("config.xml: no db_name or db_user")
	}
	if d.Host == "" {
		d.Host = "localhost"
	}
	if !strings.Contains(d.Host, ":") {
		d.Host += ":3306"
	}
	return d, nil
}

// assignmentEnabled reports whether the project's config.xml turns on assigned work
// (<enable_assignment/>, or a non-zero integer in <enable_assignment>), as BOINC's parse_bool reads it.
// Without it the scheduler never sends a work unit made with --target_host.
func assignmentEnabled(projectDir string) (bool, error) {
	b, err := os.ReadFile(filepath.Join(projectDir, "config.xml"))
	if err != nil {
		return false, err
	}
	if regexp.MustCompile(`<enable_assignment\s*/>`).Match(b) {
		return true, nil
	}
	m := regexp.MustCompile(`<enable_assignment>\s*([^<]*?)\s*</enable_assignment>`).FindSubmatch(b)
	if m == nil {
		return false, nil
	}
	n, err := strconv.ParseInt(string(m[1]), 0, 64)
	return err == nil && n != 0, nil
}

func xmlUnescape(s string) string {
	return strings.NewReplacer("&lt;", "<", "&gt;", ">", "&quot;", `"`, "&apos;", "'", "&amp;", "&").Replace(s)
}

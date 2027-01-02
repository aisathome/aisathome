// SPDX-License-Identifier: Apache-2.0
package main

import (
	"cmp"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/aisathome/aisathome/gateway"
)

const accountsUsage = `usage: aisathome-gateway accounts [-config gateway.json | -file accounts.json] <command>

  list                 accounts, their state, number of keys, weighted tokens used today (UTC)
                       and username, then their use over all time (requests, tokens, the day
                       of the last request); the account limit and sign-up state, and the
                       limits that apply to each account (tokens/day, requests/min, concurrent).
                       USED TODAY is the account page's "Today" number, from the budget
                       state the gateway saves every 5 s (needs -config with state_dir).
                       REQUESTS, TOKENS (prompt + completion, unweighted) and LAST USED (UTC)
                       are summed from the usage log, as far back as it goes (needs -config
                       with usage_log and accounts.session_secret, which names accounts in the
                       log; "-" when there is no log). A request retried on another node
                       counts again; records from before a change of session_secret are not
                       found. It reads the whole log, so it takes a moment on a big one
  limit <n>            let at most n accounts be active; waiting accounts get in automatically
  close | open         stop or allow new sign-ups (existing accounts keep working)
  add <id>             create an active account (e.g. gh:12345) without a sign-in, for tests
  signup <id>          sign up like a first sign-in (test:<name> ids only): active if there is
                       room, otherwise on the waitlist; for end-to-end tests of the queue
  activate <id>        let one account in now (also beyond the limit)
  waitlist <id>        move an account back to the waitlist
  ban <id> ["<rule>"]  close an account and delete its keys and node tokens (it cannot sign
                       up again); its connected nodes are dropped within seconds. With the rule
                       it broke (one line, e.g. "the terms of use, 4.2: keeping prompts"), each
                       of its connector users (BOINC) with a real address gets one email with
                       that rule and the appeal route (30 days, contact@aisathome.org), where the
                       connector's ban_notices is on. An account linked to a connector needs the
                       rule. Holds never send it; a ban sends it at most once
  username-clear <id>  remove an account's public username (offensive or impersonating);
                       it leaves the leaderboard and exports at their next regeneration
  contacts [id]        the addresses of accounts that asked to be emailed about important
                       changes and outages (opt-in on the sign-in or account page), with the
                       consent time and where the address came from; for writing by hand
  contact-clear <id>   delete an account's contact address (the user asked to stop)
  notice               show the notice on the account pages and in the chat
  notice set "<text>"  set it: one line of plain text, at most 300 characters; it replaces
                       the last one and shows again to people who dismissed that
  notice clear         remove it

  nodes                node tokens of all accounts, held nodes, held connector hosts and users,
                       and the node settings
  nodes close | open   stop or allow new node tokens (existing nodes keep working)
  nodes limit <n>      at most n node tokens over all accounts (default 25)
  nodes per-account <n> | default
                       at most n node tokens per account (default 10)
  nodes anon close | open
                       stop or allow new nodes without an account (science only, registered by
                       the installer with no sign-in; existing ones keep working)
  nodes anon limit <n> | default
                       at most n nodes without an account (default 25), apart from the limit above
  node-revoke <node>   delete a node token (e.g. n-1a2b3c4d, or a node without an account's
                       a-1a2b3c4d); the node is dropped
  node-clear <node>    let a node that a guard (or the model check) held serve again; for a
                       pilot, also lift the hold on the connector host (and user) it made
  node-test <node> on | off [--reason "<text>"]
                       mark a node as one of the project's own test or development nodes, or
                       clear the mark: a test node's answers earn no credit (none in the
                       ledger, the leaderboard, the totals or the BOINC exports), whatever
                       build it runs; it is routed and checked as any node. An account's
                       node (n-…); nodes lists the marks
  host-clear <connector> host|user <id>
                       lift a connector's hold on a host or user (BOINC's host or user id): a
                       held pilot holds the machine it ran on for the connector's hold_hours,
                       so that its next pilots do not serve either
  guard-log [node]     the guards' recent stops, holds, observed stops (guard_hold observe) and
                       flags (at most 200, of the past 14 days) with what matched: a piece of the
                       node's answer, secrets redacted; as of the gateway's last save (every 5 s;
                       needs -config with state_dir)
  model-check [node]   the model check's result per node (pass, suspect, fail, unknown), with each
                       node's latest checks (KL, confident flips, the secret prompts' ids), and the
                       capacity probe's per node or pilot host (pass, fail, slow, pending: prompt
                       size, prefill time), as of the gateway's last save (every 5 s; needs
                       -config with state_dir)
  replay-check [node]  the replay checks of science answers: per model what was replayed and its
                       cost (kept, sent, compared, positions, KL per replay, reference time),
                       and per node its result, with a node's latest replays (request ids,
                       never text), as of the gateway's last save (needs -config with state_dir)
  node-checks [days] [node]
                       answer checks and signals per node over the last days (default 7)
                       from the usage log (needs -config with usage_log): answers, failed
                       checks by rule, credit voided, output tok/s, answers cut at
                       max_tokens, bad tool calls, discarded answers, degenerate texts
  host-classes [days] [-cells] [-hosts FILE] [-science-db FILE]
                       the same answer checks (default 7 days) and the model check's results
                       by host class: kind, model name and its file, backend, OS, card memory,
                       card and engine, all as reported (never checked; for reading only), with
                       hosts, nodes, accounts, failed checks by rule, model-check verdicts, KL
                       and flips, output tok/s (median, 10th percentile, slowest), and the
                       ladder's inputs, observe only: the largest account's share, accounts
                       established 30 days back (needs 31 days or more), the median duty
                       cycle, answers to prompts over 80,000 tokens, rung 1 at 2 accounts with answers; -cells
                       groups by kind, model, file, backend and OS only; -hosts reads the
                       operator's host file (OS, card, plan class per node or connector host,
                       one JSON object a line); pilots are read from state_dir's science.db
                       (or -science-db, e.g. a daily copy), opened read-only (needs -config
                       with usage_log and state_dir)
  node-failures [days] [node]
                       how attempts ended per node and model (the tier) over the last UTC days
                       (default 7), as of the gateway's last save (needs -config with
                       state_dir): answers, cut at max_tokens or at the context, context
                       exceeded, tool calls the engine could not parse, bad tool calls, other
                       failures by category, and requests refused before any node; counts only
  rules [days] [-rates 150,200,250]
                       every answer check and the model check: its mode and limits as the
                       config loads them, and over the last days (default 7) the answers
                       checked and flagged, with distinct nodes and accounts; the speed
                       rule's what-if at other rates (default 150,200,250 tok/s), the share
                       inside the burst and the highest rate an answer needed; the model
                       check's coverage (needs -config with usage_log; state_dir for the
                       model check's results). Shows, changes nothing
  credit-adjust        the credit corrections: applied (as of the gateway's last save) and
                       pending (needs -config with state_dir)
  credit-adjust <node> <credit> "<reason>"
                       correct a node's credit and its owner's by a signed amount (negative
                       takes credit back) after a mistake, e.g. a counting bug; applied by the
                       gateway within seconds, kept in the ledger and listed with its reason on
                       the public leaderboard; it changes totals, not today's credit or the
                       recent average
  routing own-only | any
                       emergency switch: send every request only to its sender's own nodes
                       (no stranger's node serves anything, science neither), or back

  chat-on-pilots <id> on | off
                       what an account's machines serve, its nodes and its connector pilots
                       (BOINC) alike: on = science, chat and API, once it has accepted the
                       operator terms; off = science only (the connector's pilots_chat_enabled
                       and no_chat_users still apply to pilots)
  link <id> <connector> <user>
                       link an account to a connector's user (a BOINC user id), so that user's
                       pilots serve as that account's nodes; a user links to one account only
  unlink <id> <connector> <user>
                       remove such a link

Ids look like gh:12345 (GitHub's numeric user id), google:<sub> (Google's account
identifier, digits), em:<32 hex digits> (email sign-in: random, not derived from the
address; "add" does not take em: ids, since only a sign-in can attach an address to one) or
cx:<32 hex digits> (unclaimed: made by a connector's pilot for a user with no account yet).
The running gateway picks up changes within seconds.`

// accountsNeed is what a subcommand needs before it runs.
type accountsNeed int

const (
	// needStore is the accounts store. It is opened before the command's arguments are checked, and
	// opening it writes the accounts file.
	needStore accountsNeed = iota
	// needStateDir is a config with a state_dir. The command reads the gateway's state only: it needs
	// no accounts file, nor the right to write it.
	needStateDir
	// needUsageLog is a config with a usage_log, and no accounts file either.
	needUsageLog
)

// accountsCommand is one `accounts <command>`.
type accountsCommand struct {
	name    string
	args    func(a []string) error // the argument check, which prints the usage when it fails; nil: run checks them
	needs   accountsNeed
	missing string // the error when the config has no state_dir or usage_log (needStateDir, needUsageLog)
	run     func(c *accountsCall) error
}

// accountsCall is what a subcommand runs with.
type accountsCall struct {
	a     []string // the command and its arguments
	out   io.Writer
	usage func()
	cfg   *gateway.Config       // nil with -file alone
	store *gateway.AccountStore // nil unless the command needs the store
}

// accountsCommands are the subcommands, in the order of the usage text.
var accountsCommands = []accountsCommand{
	{name: "list", run: accountsList},
	{name: "limit", args: exactArgs(1), run: accountsLimit},
	{name: "close", args: exactArgs(0), run: accountsSignups},
	{name: "open", args: exactArgs(0), run: accountsSignups},
	{name: "add", args: exactArgs(1), run: accountsAdd},
	{name: "signup", args: exactArgs(1), run: accountsSignup},
	{name: "activate", args: exactArgs(1), run: accountsStatus},
	{name: "waitlist", args: exactArgs(1), run: accountsStatus},
	{name: "ban", args: banArgs, run: accountsBan},
	{name: "username-clear", args: exactArgs(1), run: accountsUsernameClear},
	{name: "contacts", args: atMostOneArg("contacts takes at most one account id"), run: accountsContacts},
	{name: "contact-clear", args: exactArgs(1), run: accountsContactClear},
	{name: "notice", run: accountsNotice},
	{name: "nodes", run: accountsNodes},
	{name: "node-revoke", args: exactArgs(1), run: accountsNodeRevoke},
	{name: "node-clear", args: exactArgs(1), run: accountsNodeClear},
	{name: "node-test", args: nodeTestArgs, run: accountsNodeTest},
	{name: "host-clear", args: exactArgs(3), run: accountsHostClear},
	{name: "guard-log", args: atMostOneArg("guard-log takes at most one argument, a node"), needs: needStateDir,
		missing: "guard-log needs -config with a state_dir: the gateway keeps the log there", run: accountsGuardLog},
	{name: "model-check", args: atMostOneArg("model-check takes at most one argument, a node"), needs: needStateDir,
		missing: "model-check needs -config with a state_dir: the gateway keeps its results there", run: accountsModelCheck},
	{name: "replay-check", args: atMostOneArg("replay-check takes at most one argument, a node"), needs: needStateDir,
		missing: "replay-check needs -config with a state_dir: the gateway keeps its results there", run: accountsReplayCheck},
	{name: "node-checks", needs: needUsageLog, missing: "node-checks needs -config with a usage_log", run: accountsNodeChecks},
	{name: "host-classes", needs: needUsageLog, missing: "host-classes needs -config with a usage_log and a state_dir", run: accountsHostClasses},
	{name: "node-failures", needs: needStateDir,
		missing: "node-failures needs -config with a state_dir: the gateway keeps its failure counts there", run: accountsNodeFailures},
	{name: "rules", needs: needUsageLog, missing: "rules needs -config with a usage_log (and a state_dir for the model check)", run: accountsRules},
	{name: "credit-adjust", needs: needStateDir,
		missing: "credit-adjust needs -config with a state_dir: the gateway keeps its ledger there", run: accountsCreditAdjust},
	{name: "routing", args: exactArgs(1), run: accountsRouting},
	{name: "chat-on-pilots", args: exactArgs(2), run: accountsChatOnPilots},
	{name: "link", args: exactArgs(3), run: accountsLink},
	{name: "unlink", args: exactArgs(3), run: accountsLink},
}

// findAccountsCommand is the subcommand of that name, nil if there is none.
func findAccountsCommand(name string) *accountsCommand {
	for i := range accountsCommands {
		if accountsCommands[i].name == name {
			return &accountsCommands[i]
		}
	}
	return nil
}

func runAccounts(args []string, out, msg io.Writer) error {
	fs := flag.NewFlagSet("accounts", flag.ContinueOnError)
	fs.SetOutput(msg)
	cfgPath := fs.String("config", "gateway.json", "gateway config with an accounts section")
	file := fs.String("file", "", "accounts file (overrides accounts.file in -config)")
	fs.Usage = func() { fmt.Fprintln(msg, accountsUsage) }
	if err := fs.Parse(args); err != nil {
		return err
	}
	configSet := false
	fs.Visit(func(f *flag.Flag) { configSet = configSet || f.Name == "config" })
	var cfg *gateway.Config // nil with -file alone: list then shows no limits or use
	if *file == "" || configSet {
		c, err := loadConfig(*cfgPath)
		if err != nil {
			return err
		}
		cfg = &c
	}
	c := &accountsCall{a: fs.Args(), out: out, usage: fs.Usage, cfg: cfg}
	var cmd *accountsCommand
	if len(c.a) > 0 {
		cmd = findAccountsCommand(c.a[0])
	}
	// The store is opened first, also with no command or an unknown one. The commands that read the
	// gateway's state only run without it: they need no accounts file, nor the right to write it
	// (opening the store writes it).
	if cmd == nil || cmd.needs == needStore {
		store, err := openAccountStore(*file, *cfgPath, cfg)
		if err != nil {
			return err
		}
		c.store = store
	}
	if len(c.a) == 0 {
		fs.Usage()
		return errors.New("no command")
	}
	if cmd == nil {
		fs.Usage()
		return fmt.Errorf("unknown command %q", c.a[0])
	}
	return cmd.call(c)
}

// openAccountStore opens the accounts file at path, or the config's when path is empty.
func openAccountStore(path, cfgPath string, cfg *gateway.Config) (*gateway.AccountStore, error) {
	if path == "" {
		if cfg.Accounts == nil || cfg.Accounts.File == "" {
			return nil, fmt.Errorf("%s has no accounts.file; pass -file", cfgPath)
		}
		path = cfg.Accounts.File
	}
	return gateway.OpenAccountStore(path)
}

// call checks the arguments, then what the command needs of the config, and runs it.
func (cmd *accountsCommand) call(c *accountsCall) error {
	if cmd.args != nil {
		if err := cmd.args(c.a); err != nil {
			c.usage()
			return err
		}
	}
	switch cmd.needs {
	case needStateDir:
		if c.cfg == nil || c.cfg.StateDir == "" {
			return errors.New(cmd.missing)
		}
	case needUsageLog:
		if c.cfg == nil || c.cfg.UsageLog == "" {
			return errors.New(cmd.missing)
		}
	}
	return cmd.run(c)
}

// exactArgs checks that a command got n arguments.
func exactArgs(n int) func(a []string) error {
	return func(a []string) error {
		if len(a) != n+1 {
			return fmt.Errorf("%s takes %d argument(s)", a[0], n)
		}
		return nil
	}
}

// atMostOneArg checks that a command got no argument or one; msg is the error otherwise.
func atMostOneArg(msg string) func(a []string) error {
	return func(a []string) error {
		if len(a) > 2 {
			return errors.New(msg)
		}
		return nil
	}
}

// banArgs checks ban's arguments: an account id, and the rule it broke or nothing.
func banArgs(a []string) error {
	if len(a) == 3 {
		return nil
	}
	return exactArgs(1)(a)
}

// optionalArg is the argument of a command that takes at most one, "" without it.
func optionalArg(a []string) string {
	if len(a) == 2 {
		return a[1]
	}
	return ""
}

func accountsList(c *accountsCall) error {
	return listAccounts(c.out, c.store, c.cfg, time.Now())
}

func accountsLimit(c *accountsCall) error {
	n, err := strconv.Atoi(c.a[1])
	if err != nil || n < 0 {
		return fmt.Errorf("limit must be a number ≥ 0")
	}
	return c.store.SetMaxActive(n)
}

// accountsSignups is close and open.
func accountsSignups(c *accountsCall) error {
	return c.store.SetClosed(c.a[0] == "close")
}

func accountsAdd(c *accountsCall) error {
	id := c.a[1]
	if !strings.HasPrefix(id, "gh:") && !strings.HasPrefix(id, "google:") && !strings.HasPrefix(id, "test:") {
		return fmt.Errorf("an id looks like gh:12345, google:<sub> or test:<name>")
	}
	return c.store.AddAccount(id, time.Now())
}

func accountsSignup(c *accountsCall) error {
	if !strings.HasPrefix(c.a[1], "test:") {
		return fmt.Errorf("signup takes test:<name> ids only; real accounts sign in themselves")
	}
	acct, err := c.store.SignIn(c.a[1], time.Now())
	if err != nil {
		return err
	}
	fmt.Fprintln(c.out, acct.Status)
	return nil
}

// accountsStatus is activate and waitlist.
func accountsStatus(c *accountsCall) error {
	status := map[string]string{"activate": gateway.StatusActive, "waitlist": gateway.StatusWaitlisted}[c.a[0]]
	return c.store.SetStatus(c.a[1], status)
}

func accountsBan(c *accountsCall) error {
	a, store := c.a, c.store
	if len(a) == 3 {
		if err := store.BanAccount(a[1], a[2], time.Now()); err != nil {
			return err
		}
		acct, _, _ := store.Get(a[1])
		n := 0
		if acct.Ban != nil {
			n = len(acct.Ban.Notices)
		}
		fmt.Fprintf(c.out, "banned; %d connector user(s) to tell by email, once, where the connector's ban_notices is on\n", n)
		return nil
	}
	if err := store.BanAccount(a[1], "", time.Now()); errors.Is(err, gateway.ErrBanNeedsRule) {
		return fmt.Errorf("%w: ban %s \"<rule>\"", err, a[1])
	} else if err != nil {
		return err
	}
	return nil
}

func accountsUsernameClear(c *accountsCall) error {
	return c.store.ClearUsername(c.a[1])
}

func accountsContacts(c *accountsCall) error {
	return listContacts(c.out, c.store, optionalArg(c.a))
}

func accountsContactClear(c *accountsCall) error {
	return c.store.ClearContact(c.a[1])
}

func accountsNotice(c *accountsCall) error {
	a, store := c.a, c.store
	switch {
	case len(a) == 1:
		n := store.Settings().Notice
		if n == nil {
			fmt.Fprintln(c.out, "no notice")
			return nil
		}
		fmt.Fprintf(c.out, "%s (set %s)\n", n.Text, n.Set.Format("2006-01-02 15:04 UTC"))
		return nil
	case len(a) == 3 && a[1] == "set":
		return store.SetNotice(a[2], time.Now())
	case len(a) == 2 && a[1] == "clear":
		return store.ClearNotice()
	}
	c.usage()
	return errors.New(`notice takes set "<text>" (one argument: quote it) or clear`)
}

func accountsNodes(c *accountsCall) error {
	a, store := c.a, c.store
	if len(a) == 1 || a[1] == "list" {
		return listNodes(c.out, store, time.Now())
	}
	switch a[1] {
	case "close", "open":
		if len(a) != 2 {
			return errors.New("nodes close|open takes no argument")
		}
		return store.SetNodesClosed(a[1] == "close")
	case "limit":
		if len(a) != 3 {
			return errors.New("nodes limit takes one argument")
		}
		n, err := strconv.Atoi(a[2])
		if err != nil || n < 1 {
			return fmt.Errorf("the node limit must be a number ≥ 1 (use nodes close for none)")
		}
		return store.SetMaxNodes(n)
	case "per-account":
		if len(a) != 3 {
			return errors.New("nodes per-account takes one argument")
		}
		n, err := countOrDefault(a[2], "the per-account node limit must be a number ≥ 1, or default")
		if err != nil {
			return err
		}
		return store.SetMaxNodesPerAccount(n)
	case "anon":
		return accountsNodesAnon(c)
	}
	c.usage()
	return fmt.Errorf("unknown nodes command %q", a[1])
}

// accountsNodesAnon is nodes anon: the nodes without an account.
func accountsNodesAnon(c *accountsCall) error {
	a, store := c.a, c.store
	switch {
	case len(a) == 3 && (a[2] == "close" || a[2] == "open"):
		return store.SetAnonClosed(a[2] == "close")
	case len(a) == 4 && a[2] == "limit":
		n, err := countOrDefault(a[3], "the limit on nodes without an account must be a number ≥ 1, or default (nodes anon close for none)")
		if err != nil {
			return err
		}
		return store.SetMaxAnonNodes(n)
	}
	return errors.New("nodes anon takes close, open, or limit <n>|default")
}

// countOrDefault reads a limit of 1 or more, or "default": 0, the gateway's default, which may
// change with a release. msg is the error for anything else.
func countOrDefault(s, msg string) (int, error) {
	if s == "default" {
		return 0, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return 0, errors.New(msg)
	}
	return n, nil
}

func accountsNodeRevoke(c *accountsCall) error {
	return c.store.RevokeNode("", c.a[1])
}

func accountsNodeClear(c *accountsCall) error {
	return c.store.ClearNode(c.a[1])
}

// nodeTestArgs checks node-test's arguments: a node, on or off, and with on an optional --reason "<text>".
func nodeTestArgs(a []string) error {
	ok := len(a) == 3 && (a[2] == "on" || a[2] == "off")
	if len(a) == 5 {
		ok = a[2] == "on" && (a[3] == "--reason" || a[3] == "-reason")
	}
	if !ok {
		return errors.New(`node-test takes <node> on|off, and with on optionally --reason "<text>"`)
	}
	return nil
}

func accountsNodeTest(c *accountsCall) error {
	node, on, reason := c.a[1], c.a[2] == "on", ""
	if len(c.a) == 5 {
		reason = c.a[4]
	}
	changed, err := c.store.SetTestNode(node, on, reason, time.Now())
	if err != nil {
		return err
	}
	switch {
	case !changed:
		fmt.Fprintf(c.out, "%s is a test node already; nothing changed\n", node)
	case on:
		fmt.Fprintf(c.out, "%s is a test node: the running gateway grants its answers no credit within seconds\n", node)
	default:
		fmt.Fprintf(c.out, "%s is no longer a test node: the running gateway credits its answers again within seconds\n", node)
	}
	return nil
}

func accountsHostClear(c *accountsCall) error {
	return c.store.ClearHostHold(c.a[1], c.a[2], c.a[3])
}

func accountsGuardLog(c *accountsCall) error {
	es, err := gateway.ReadGuardLog(c.cfg.StateDir, time.Now())
	if err != nil {
		return err
	}
	return printGuardLog(c.out, es, optionalArg(c.a))
}

func accountsModelCheck(c *accountsCall) error {
	st, err := gateway.ReadModelCheckState(c.cfg.StateDir)
	if errors.Is(err, os.ErrNotExist) {
		return errors.New("no model check results: model_check is off, or the gateway has not saved any yet")
	} else if err != nil {
		return err
	}
	return printModelCheck(c.out, st, optionalArg(c.a), time.Now())
}

func accountsReplayCheck(c *accountsCall) error {
	st, err := gateway.ReadReplayState(c.cfg.StateDir)
	if errors.Is(err, os.ErrNotExist) {
		return errors.New("no replay check results: model_check.replay is off, or the gateway has not saved any yet")
	} else if err != nil {
		return err
	}
	return printReplayCheck(c.out, st, optionalArg(c.a), time.Now())
}

func accountsNodeChecks(c *accountsCall) error {
	return nodeChecks(c.out, c.cfg.UsageLog, c.a[1:], time.Now())
}

func accountsHostClasses(c *accountsCall) error {
	if c.cfg.StateDir == "" {
		return errors.New("host-classes needs -config with a usage_log and a state_dir")
	}
	return hostClasses(c.out, c.cfg, c.a[1:], time.Now())
}

func accountsNodeFailures(c *accountsCall) error {
	return nodeFailures(c.out, c.cfg.StateDir, c.a[1:], time.Now())
}

func accountsCreditAdjust(c *accountsCall) error {
	return creditAdjust(c.out, c.cfg.StateDir, c.a[1:], time.Now())
}

func accountsRouting(c *accountsCall) error {
	if c.a[1] != gateway.RoutingOwnOnly && c.a[1] != "any" {
		return fmt.Errorf("routing is %s or any", gateway.RoutingOwnOnly)
	}
	routing := "" // any
	if c.a[1] == gateway.RoutingOwnOnly {
		routing = gateway.RoutingOwnOnly
	}
	return c.store.SetRouting(routing)
}

func accountsChatOnPilots(c *accountsCall) error {
	if c.a[2] != "on" && c.a[2] != "off" {
		return errors.New("chat-on-pilots takes on or off")
	}
	serve := gateway.ServeScience // what the account's machines serve, its nodes and pilots alike
	if c.a[2] == "on" {
		serve = gateway.ServeChat
	}
	return c.store.SetServe(c.a[1], serve)
}

// accountsLink is link and unlink.
func accountsLink(c *accountsCall) error {
	a := c.a
	if a[0] == "unlink" {
		return c.store.Unlink(a[1], a[2], a[3])
	}
	return c.store.Link(a[1], a[2], a[3], time.Now())
}

// listContacts prints the opted-in addresses (of one account with only), oldest consent first.
func listContacts(out io.Writer, store *gateway.AccountStore, only string) error {
	var rows []gateway.Account
	for _, x := range store.Accounts() {
		if x.ContactEmail != "" && x.Status != gateway.StatusBanned && (only == "" || x.ID == only) {
			rows = append(rows, x)
		}
	}
	if only != "" && len(rows) == 0 {
		if _, _, ok := store.Get(only); !ok {
			return fmt.Errorf("no account %s", only)
		}
		return fmt.Errorf("%s has no contact address", only)
	}
	sort.SliceStable(rows, func(i, j int) bool { return consentTime(rows[i]).Before(consentTime(rows[j])) })
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ACCOUNT\tSTATE\tEMAIL\tFROM\tCONSENT (UTC)")
	for _, x := range rows {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", x.ID, x.Status, x.ContactEmail, x.ContactSource, consentTime(x).Format("2006-01-02 15:04"))
	}
	tw.Flush()
	if only == "" {
		fmt.Fprintf(out, "\n%d address(es). Write from contact@aisathome.org with the addresses in Bcc, and only about important changes and outages.\n", len(rows))
	}
	return nil
}

func consentTime(a gateway.Account) time.Time {
	if a.ContactConsentAt == nil {
		return time.Time{}
	}
	return *a.ContactConsentAt
}

// holdLine is a hold's rule, time and, when recorded, the guard's reason (fixed words, no content).
func holdLine(q gateway.NodeHold) string {
	s := q.Rule + " " + q.At.Format("2006-01-02 15:04")
	if q.Reason != "" {
		s += " (" + q.Reason + ")"
	}
	return s
}

// evidenceLines are a hold's or event's evidence, indented under its row: where and the host, then
// the fragment quoted (Go syntax: anything unprintable shows as an escape).
func evidenceLines(e *gateway.GuardEvidence, req string) string {
	var head []string
	if req != "" {
		head = append(head, "request "+req)
	}
	if e != nil && e.Where != "" {
		head = append(head, e.Where)
	}
	if e != nil && e.Host != "" {
		head = append(head, "host "+e.Host)
	}
	s := "    " + strings.Join(head, ", ") + "\n"
	if e == nil || e.Fragment == "" {
		return s + "    (nothing kept: older than 14 days, or held before evidence was kept)\n"
	}
	return s + "    " + strconv.Quote(e.Fragment) + "\n"
}

// printGuardLog prints the guard events, of one node if node is set, oldest first.
func printGuardLog(out io.Writer, es []gateway.GuardEvent, node string) error {
	n := 0
	for _, e := range es {
		if node != "" && e.Node != node {
			continue
		}
		n++
		fmt.Fprintf(out, "%s  %s  %s  %s", e.At.UTC().Format("2006-01-02 15:04:05"), e.Node, e.Action, e.Rule)
		if e.Reason != "" {
			fmt.Fprintf(out, " (%s)", e.Reason)
		}
		fmt.Fprintln(out)
		fmt.Fprint(out, evidenceLines(&e.GuardEvidence, e.Req))
	}
	fmt.Fprintf(out, "\n%d guard event(s) of the past 14 days (UTC); what matched is a piece of the node's answer, secrets redacted\n", n)
	return nil
}

// checkMode says whether a check (the model check, the replay checks) only observes or withholds.
func checkMode(observingSince time.Time, withhold bool, now time.Time) string {
	if from := observingSince.Add(gateway.ModelCheckObserveFirst); withhold && now.Before(from) {
		return "observe-only, withholding from " + from.UTC().Format("2006-01-02 15:04") + " UTC"
	} else if withhold {
		return "withholding (a failing node is held)"
	}
	return "observe-only"
}

// lastCheck is the verdict and time of the latest of a node's checks, "-" without any.
func lastCheck(checks []gateway.ModelCheckResult) string {
	if len(checks) == 0 {
		return "-"
	}
	c := checks[len(checks)-1]
	return c.Verdict + " " + c.At.UTC().Format("01-02 15:04")
}

// printModelCheck prints the model check's result per node (a BOINC host's pilots share their host's,
// "host:<connector>/<host>"), failing nodes first; with node set, that node's (or its host's) checks one
// per line.
func printModelCheck(out io.Writer, st *gateway.ModelCheckState, node string, now time.Time) error {
	th := st.Thresholds
	fmt.Fprintf(out, "model check: %s, observing since %s UTC; limits KL %.4f per check of %d prompts, %d confident flips over the window",
		checkMode(st.ObservingSince, st.Withhold, now), st.ObservingSince.UTC().Format("2006-01-02 15:04"), th.MaxCheckKL, th.GroupSize, th.MaxFlips)
	if st.NoAnswerFail > 0 {
		fmt.Fprintf(out, ", %d probe prompts left unanswered by the node (BY NODE) with no passed check in its window", st.NoAnswerFail)
	}
	fmt.Fprint(out, "\n\n")
	ids := make([]string, 0, len(st.Nodes))
	for id := range st.Nodes {
		if node == "" {
			ids = append(ids, id)
		}
	}
	key := ""
	if node != "" {
		if st.Nodes[node] != nil { // a record's key as the list prints it
			key = node
		} else {
			key, _ = st.Record(node)
		}
		if key != "" {
			ids = append(ids, key)
		}
	}
	if node != "" && len(ids) == 0 {
		return fmt.Errorf("no model check results for node %s", node)
	}
	rank := map[string]int{gateway.MCFail: 0, gateway.MCSuspect: 1, gateway.MCPass: 2, gateway.MCUnknown: 3}
	res := map[string]string{}
	for _, id := range ids {
		res[id], _, _, _ = st.Result(st.Nodes[id])
	}
	sort.Slice(ids, func(i, j int) bool {
		if rank[res[ids[i]]] != rank[res[ids[j]]] {
			return rank[res[ids[i]]] < rank[res[ids[j]]]
		}
		return ids[i] < ids[j]
	})
	tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "NODE\tOPERATOR\tMODEL\tRESULT\tCHECKS\tLARGEST KL\tFLIPS\tNO ANSWER\tBY NODE\tLAST CHECK")
	for _, id := range ids {
		n := st.Nodes[id]
		r, worst, flips, _ := st.Result(n)
		if !n.HeldAt.IsZero() {
			r += " (held)"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d pass, %d fail\t%.4f\t%d\t%d\t%d\t%s\n", id, n.Operator, n.Model, r, n.Pass, n.Fail, worst, flips, n.Dropped, n.UnansweredInWindow(), lastCheck(n.Checks))
	}
	tw.Flush()
	if node != "" {
		fmt.Fprintf(out, "\nlatest checks of %s, oldest first:\n", key)
		for _, c := range st.Nodes[key].Checks {
			fmt.Fprintf(out, "%s  %s  KL %.4f  flips %d  positions %d  diverged %d  prompts %s", c.At.UTC().Format("2006-01-02 15:04:05"),
				c.Verdict, c.KL, c.Flips, c.Positions, c.Diverged, strings.Join(c.Prompts, ","))
			if len(c.Reasons) > 0 {
				fmt.Fprintf(out, "  (%s)", strings.Join(c.Reasons, "; "))
			}
			fmt.Fprintln(out)
		}
		if na := st.Nodes[key].NoAnswers; len(na) > 0 {
			fmt.Fprintf(out, "\nlatest probe prompts %s left unanswered by its own doing, oldest first:\n", key)
			for _, a := range na {
				fmt.Fprintf(out, "%s  %s\n", a.At.UTC().Format("2006-01-02 15:04:05"), a.Why)
			}
		}
	}
	printCapacity(out, st, node)
	return nil
}

// printCapacity prints the capacity probe's records (all, or node's one with its attempts); nothing
// while there are none.
func printCapacity(out io.Writer, st *gateway.ModelCheckState, node string) {
	keys := make([]string, 0, len(st.Capacity))
	_, s := st.Record(node)
	for k, r := range st.Capacity {
		if node == "" || (s != nil && s.CapacityKey == k) || r.Node == node {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return
	}
	sort.Strings(keys)
	fmt.Fprintln(out, "\ncapacity probe (a pilot's per BOINC host, agent and model):")
	tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "NODE OR HOST\tAGENT\tMODEL\tRESULT\tJUDGED\tNO ANSWER\tPROMPT TOKENS\tPREFILL\tLAST NODE")
	for _, k := range keys {
		r := st.Capacity[k]
		where, res := r.Node, r.Result()
		if r.Host != "" {
			where = r.Host
		}
		if !r.Final() {
			res += " (open)"
		}
		prompt, prefill := "-", "-"
		if n := len(r.Attempts); n > 0 {
			a := r.Attempts[n-1]
			prompt = fmt.Sprintf("%d/%d", a.PromptTokens, r.Ctx)
			if !a.Counted {
				prompt += "~"
			}
			prefill = fmt.Sprintf("%.1fs %.0f tok/s", float64(a.PrefillMs)/1000, a.PrefillTPS)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%d\t%s\t%s\t%s\n", where, cmp.Or(r.Agent, "-"), r.Model, res, len(r.Attempts), r.Dropped, prompt, prefill, r.Node)
	}
	tw.Flush()
	if node == "" {
		return
	}
	for _, k := range keys {
		for _, a := range st.Capacity[k].Attempts {
			fmt.Fprintf(out, "%s  %s  node %s  prompt %d tokens (node counted %d)  needle at %.0f%%  prefill %d ms", a.At.UTC().Format("2006-01-02 15:04:05"),
				a.Verdict, a.Node, a.PromptTokens, a.NodePromptTokens, 100*a.NeedleDepth, a.PrefillMs)
			if a.Reason != "" {
				fmt.Fprintf(out, "  (%s)", a.Reason)
			}
			fmt.Fprintln(out)
		}
	}
}

// printReplayCheck prints the replay checks' numbers per model and result per node (one node's latest
// replays and groups with node).
func printReplayCheck(out io.Writer, st *gateway.ReplayState, node string, now time.Time) error {
	th := st.Thresholds
	fmt.Fprintf(out, "replay checks: %s, source %s, observing since %s UTC; limits KL %.4f per group of %d replays, %d confident flips over the window\n\n",
		checkMode(st.ObservingSince, st.Withhold, now), st.Source, st.ObservingSince.UTC().Format("2006-01-02 15:04"), th.MaxCheckKL, th.GroupSize, th.MaxFlips)
	printReplayModels(out, st)
	ids := make([]string, 0, len(st.Nodes))
	for id := range st.Nodes {
		if node == "" || id == node {
			ids = append(ids, id)
		}
	}
	if node != "" && len(ids) == 0 {
		return fmt.Errorf("no replay check results for node %s", node)
	}
	sort.Strings(ids)
	fmt.Fprintln(out)
	tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "NODE\tOPERATOR\tMODEL\tRESULT\tGROUPS\tREPLAYS\tLARGEST KL\tFLIPS\tLAST GROUP")
	for _, id := range ids {
		n := st.Nodes[id]
		r, worst, flips := n.Status(th)
		if !n.HeldAt.IsZero() {
			r += " (held)"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d pass, %d fail\t%d\t%.4f\t%d\t%s\n", id, n.Operator, n.Model, r, n.Pass, n.Fail, n.Replays, worst, flips, lastCheck(n.Checks))
	}
	tw.Flush()
	if node != "" {
		printReplayNode(out, node, st.Nodes[node])
	}
	return nil
}

// printReplayModels prints what was replayed per model, and its cost.
func printReplayModels(out io.Writer, st *gateway.ReplayState) {
	models := make([]string, 0, len(st.Models))
	for m := range st.Models {
		models = append(models, m)
	}
	sort.Strings(models)
	tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "MODEL\tKEPT\tNOT KEPT\tSENT\tCOMPARED\tUNANSWERED\tNO REFERENCE\tPOSITIONS\tKL MEDIAN\tKL 99%\tKL MAX\tFLIPS\tFAILED GROUPS\tREFERENCE TIME\tCREDIT")
	for _, m := range models {
		s := st.Models[m]
		fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%s\t%s\t%.4f\t%d\t%d\t%s\t%.1f\n", m, s.Kept, s.Skipped+s.NoProbs, s.Sent, s.Compared,
			s.Unanswered, s.NoReference, s.Positions, gateway.ReplayKLQuantile(s, 0.5), gateway.ReplayKLQuantile(s, 0.99), s.KLMax, s.Flips,
			s.FailedGroup, (time.Duration(s.ReferenceMs) * time.Millisecond).Round(time.Second), s.Credit)
	}
	tw.Flush()
}

// printReplayNode prints one node's latest replays and judged groups.
func printReplayNode(out io.Writer, node string, n *gateway.ReplayNode) {
	fmt.Fprintf(out, "\nlatest replays of %s, oldest first:\n", node)
	for _, o := range n.Recent {
		kl := 0.0
		if o.Positions > 0 {
			kl = o.KLSum / float64(o.Positions)
		}
		fmt.Fprintf(out, "%s  request %s  reference %s  positions %d  KL %.4f  diverged at %d  flip %v\n", o.At.UTC().Format("2006-01-02 15:04:05"),
			o.Req, o.Reference, o.Positions, kl, o.Diverge, o.Flip)
	}
	fmt.Fprintf(out, "\nlatest groups of %s, oldest first:\n", node)
	for _, c := range n.Checks {
		fmt.Fprintf(out, "%s  %s  KL %.4f  flips %d  positions %d", c.At.UTC().Format("2006-01-02 15:04:05"), c.Verdict, c.KL, c.Flips, c.Positions)
		if len(c.Reasons) > 0 {
			fmt.Fprintf(out, "  (%s)", strings.Join(c.Reasons, "; "))
		}
		fmt.Fprintln(out)
	}
}

// listNodes prints every account's node tokens, the held nodes, what their guard matched and the
// node settings.
func listNodes(out io.Writer, store *gateway.AccountStore, now time.Time) error {
	holds, settings := store.NodeHolds(), store.Settings()
	total, anon := printNodeTokens(out, store.Accounts(), holds)
	if len(holds) > 0 {
		fmt.Fprintln(out, "\nWhat the guards matched (a piece of the node's answer, secrets redacted, kept 14 days):")
		for _, q := range holds {
			fmt.Fprintf(out, "  %s  %s\n", q.Node, q.Rule)
			fmt.Fprint(out, evidenceLines(q.CurrentEvidence(now), q.Req))
		}
	}
	if hh := store.HostHolds(now); len(hh) > 0 {
		printHostHolds(out, hh)
	}
	printTestNodes(out, store.Accounts())
	state, routing := "open", "any"
	if settings.NodesClosed {
		state = "closed"
	}
	if settings.OwnOnly() { // also "trusted-only", its name before 2026-11-20
		routing = gateway.RoutingOwnOnly
	}
	perAccount := strconv.Itoa(settings.MaxNodesPerAccountOrDefault())
	if settings.MaxNodesPerAccount == 0 {
		perAccount += " (default)"
	}
	anonState := "open"
	if settings.AnonClosed || settings.NodesClosed {
		anonState = "closed"
	}
	fmt.Fprintf(out, "\n%d of %d nodes without an account (science only, ids a-…); new ones are %s\n", anon, settings.MaxAnonNodesOrDefault(), anonState)
	// The summary stays the last line: the browser tests (and scripts) read it there.
	fmt.Fprintf(out, "%d of %d node tokens; up to %s per account; new nodes are %s; routing %s\n", total,
		settings.MaxNodesOrDefault(), perAccount, state, routing)
	return nil
}

// printNodeTokens prints the table of node tokens and held nodes. It returns the number of tokens of
// accounts, and of nodes without an account.
func printNodeTokens(out io.Writer, accounts []gateway.Account, holds []gateway.NodeHold) (total, anon int) {
	held := map[string]gateway.NodeHold{}
	for _, p := range holds {
		held[p.Node] = p
	}
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "NODE\tACCOUNT\tNAME\tCREATED\tHELD")
	for _, a := range accounts {
		for _, n := range a.Nodes {
			if strings.HasPrefix(a.ID, "ax:") {
				anon++
			} else {
				total++
			}
			p := "-"
			if q, ok := held[n.ID]; ok {
				p = holdLine(q)
				delete(held, n.ID)
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", n.ID, a.ID, n.Name, n.Created.Format("2006-01-02"), p)
		}
	}
	for _, q := range holds { // held nodes of config tokens, or of revoked tokens
		if _, ok := held[q.Node]; ok {
			fmt.Fprintf(tw, "%s\t%s\t\t\t%s\n", q.Node, q.Operator, holdLine(q))
		}
	}
	tw.Flush()
	return total, anon
}

// printTestNodes prints the nodes marked as test nodes (node-test); nothing while there are none.
func printTestNodes(out io.Writer, accounts []gateway.Account) {
	var tw *tabwriter.Writer
	for _, a := range accounts {
		for _, n := range a.Nodes {
			if n.Test == nil {
				continue
			}
			if tw == nil {
				fmt.Fprintln(out, "\nTest nodes (their answers earn no credit; node-test <node> off clears the mark):")
				tw = tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
				fmt.Fprintln(tw, "NODE\tACCOUNT\tSINCE (UTC)\tREASON")
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", n.ID, a.ID, n.Test.At.UTC().Format("2006-01-02 15:04"), cmp.Or(n.Test.Reason, "-"))
		}
	}
	if tw != nil {
		tw.Flush()
	}
}

// printHostHolds prints the held connector hosts and users.
func printHostHolds(out io.Writer, hh []gateway.HostHold) {
	fmt.Fprintln(out, "\nHeld connector hosts and users (a pilot bound to one ends at once, its credit withheld;"+
		" host-clear, or node-clear <pilot>, lifts it):")
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "CONNECTOR\tKIND\tID\tRULE\tPILOT\tSINCE (UTC)\tUNTIL (UTC)")
	for _, h := range hh {
		until := "cleared"
		if h.Until != nil {
			until = h.Until.UTC().Format("2006-01-02 15:04")
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", h.Connector, h.Kind, h.ID, h.Rule, h.Pilot,
			h.At.UTC().Format("2006-01-02 15:04"), until)
	}
	tw.Flush()
}

// listAccounts prints the accounts, the sign-up state and, with a config, the per-account
// limits, each account's use today and its use over all time.
func listAccounts(out io.Writer, store *gateway.AccountStore, cfg *gateway.Config, now time.Time) error {
	accounts, settings := store.Accounts(), store.Settings()
	ids := make([]string, len(accounts))
	for i, x := range accounts {
		ids[i] = x.ID
	}
	var used map[string]int64 // nil: unknown, the column is left out
	if cfg != nil && cfg.StateDir != "" {
		var err error
		if used, err = gateway.AccountsUsedToday(cfg.StateDir, ids, now); err != nil {
			return fmt.Errorf("reading today's use: %w", err)
		}
	}
	totals, totalsNote, err := readTotals(cfg, ids)
	if err != nil {
		return err
	}
	active := printAccounts(out, accounts, used, totals, cfg != nil)
	state := "open"
	if settings.Closed {
		state = "closed"
	}
	fmt.Fprintln(out)
	if cfg != nil && cfg.Accounts != nil {
		fmt.Fprintln(out, limitsLine(cfg.Accounts.Limits))
	}
	switch {
	case used != nil:
		fmt.Fprintf(out, "USED TODAY: weighted tokens since 00:00 UTC, chat and API together (the account page's \"Today\"),\n"+
			"  as of the gateway's last save of %s (every 5 s)\n", filepath.Join(cfg.StateDir, gateway.BudgetsFile))
	case cfg != nil:
		fmt.Fprintln(out, "today's use is not shown: the config has no state_dir, so it lives only in the gateway's memory")
	}
	if totalsNote != "" {
		fmt.Fprintln(out, totalsNote)
	}
	// The summary stays the last line: the browser tests (and scripts) read it there.
	fmt.Fprintf(out, "%d of %d active, %d accounts in total; sign-up is %s\n", active, settings.MaxActive, len(accounts), state)
	return nil
}

// printAccounts prints the table of accounts and returns how many are active. USED TODAY is left out
// when used is nil, and the usage log's columns without a config (withTotals false).
func printAccounts(out io.Writer, accounts []gateway.Account, used map[string]int64, totals map[string]gateway.AccountTotals, withTotals bool) (active int) {
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	head := []string{"ID", "STATE", "KEYS"}
	if used != nil {
		head = append(head, "USED TODAY")
	}
	head = append(head, "CREATED", "USERNAME")
	if withTotals { // without a config the usage log is unknown: the columns are left out
		head = append(head, "REQUESTS", "TOKENS", "LAST USED")
	}
	fmt.Fprintln(tw, strings.Join(head, "\t"))
	for _, x := range accounts {
		if x.Status == gateway.StatusActive {
			active++
		}
		row := []string{x.ID, x.Status, strconv.Itoa(len(x.Keys))}
		if used != nil {
			row = append(row, thousands(used[x.ID]))
		}
		row = append(row, x.Created.Format("2006-01-02"), strconv.Quote(x.Username))
		if withTotals {
			row = append(row, totalsColumns(totals, x.ID)...)
		}
		fmt.Fprintln(tw, strings.Join(row, "\t"))
	}
	tw.Flush()
	return active
}

// readTotals sums each account's use over all time from the usage log of cfg. A nil map means
// unknown (the columns show "-"); the note says where the numbers come from, or why they are
// unknown. Without a config there is neither.
func readTotals(cfg *gateway.Config, ids []string) (map[string]gateway.AccountTotals, string, error) {
	const unknown = "REQUESTS, TOKENS, LAST USED are unknown (-): "
	switch {
	case cfg == nil:
		return nil, "", nil
	case cfg.UsageLog == "":
		return nil, unknown + "the config has no usage_log", nil
	case cfg.Accounts == nil || cfg.Accounts.SessionSecret == "":
		return nil, unknown + "the config has no accounts.session_secret, which names accounts in the usage log", nil
	}
	lf, err := os.Open(cfg.UsageLog)
	if errors.Is(err, os.ErrNotExist) {
		return nil, unknown + "there is no usage log at " + cfg.UsageLog + " (usage_log in the config)", nil
	} else if err != nil {
		return nil, "", fmt.Errorf("reading the usage log: %w", err)
	}
	defer lf.Close()
	totals, malformed, err := gateway.ReadAccountTotals(lf, cfg.Accounts.SessionSecret, ids)
	if err != nil {
		return nil, "", fmt.Errorf("reading the usage log %s: %w", cfg.UsageLog, err)
	}
	note := "REQUESTS, TOKENS, LAST USED: all time, as far back as the usage log " + cfg.UsageLog + " goes (usage_log);\n" +
		"  requests answered or attempted by a node (a retry on another node counts again), prompt + completion\n" +
		"  tokens as logged (unweighted), and the UTC day of the last one"
	if malformed > 0 {
		note += fmt.Sprintf("; %d malformed line(s) in the log skipped", malformed)
	}
	return totals, note, nil
}

// totalsColumns are an account's REQUESTS, TOKENS and LAST USED: "-" when unknown (totals nil),
// and LAST USED "-" for an account the log has no record of.
func totalsColumns(totals map[string]gateway.AccountTotals, id string) []string {
	if totals == nil {
		return []string{"-", "-", "-"}
	}
	t, last := totals[id], "-"
	if !t.Last.IsZero() {
		last = t.Last.UTC().Format("2006-01-02")
	}
	return []string{thousands(t.Requests), thousands(t.Tokens), last}
}

// limitsLine states the limits every account has, each on its own (0 = unlimited).
func limitsLine(l gateway.UserLimits) string {
	n := func(v int, unit string) string {
		if v <= 0 {
			return "unlimited " + unit
		}
		return thousands(int64(v)) + " " + unit
	}
	return "limits per account, each account separately: " + n(l.TokensPerDay, "tokens/day (weighted)") + ", " +
		n(l.RPM, "requests/min") + ", " + n(l.MaxConcurrent, "concurrent") + "; the day resets 00:00 UTC"
}

// thousands formats n with commas: 5000000 → 5,000,000.
func thousands(n int64) string {
	s := strconv.FormatInt(n, 10)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	if neg {
		s = "-" + s
	}
	return s
}

// creditAdjust lists the credit corrections, or asks for one (node, signed credit, reason).
func creditAdjust(out io.Writer, stateDir string, a []string, now time.Time) error {
	switch len(a) {
	case 0:
	case 3:
		credit, err := strconv.ParseFloat(a[1], 64)
		if err != nil {
			return fmt.Errorf("credit %q: not a number", a[1])
		}
		c, err := gateway.AddCreditCorrection(stateDir, a[0], credit, a[2], now)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "requested %s: %s %+.3f credit (%s); the gateway applies it within seconds\n", c.ID, c.Node, c.Credit, c.Reason)
	default:
		return errors.New(`credit-adjust takes no arguments, or <node> <credit> "<reason>"`)
	}
	applied, pending, err := gateway.ReadCreditCorrections(stateDir)
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tSTATE\tTIME (UTC)\tNODE\tCREDIT\tREASON")
	row := func(c gateway.CreditCorrection, state string, at time.Time) {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%+.3f\t%s\n", c.ID, state, at.UTC().Format("2006-01-02 15:04"), c.Node, c.Credit, c.Reason)
	}
	for _, c := range applied {
		row(c, "applied", c.Applied)
	}
	for _, c := range pending {
		row(c, "pending", c.Time)
	}
	if len(applied)+len(pending) == 0 {
		fmt.Fprintln(tw, "(none)")
	}
	return tw.Flush()
}

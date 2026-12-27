// SPDX-License-Identifier: Apache-2.0
package setup

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aisathome/aisathome/protocol"
)

// The engine's settings that are the same for every tier: install.sh's defaults (set_engine and
// the variables it reads). drift_test.go compares the whole command with install.sh's.
const (
	EngineHost = "127.0.0.1" // llama-server listens on loopback only
	EnginePort = 8000
	// EngineSlots is the requests one node serves at a time (install.sh's SLOTS default).
	EngineSlots = 1
	// ReasoningBudget is the thinking budget in tokens (-1 = unlimited). Unlimited thinking ran
	// for 8 minutes and filled the context; after the budget the model is told to answer.
	ReasoningBudget        = 8192
	ReasoningBudgetMessage = "(Thinking budget reached; answering now.)"
	// CacheRAMMaxMiB caps llama-server's host-RAM prompt cache (--cache-ram; its own default is
	// 8192, 0 = off): see CacheRAMFor.
	CacheRAMMaxMiB = 16384
	// CacheRAMUnknownMiB is the cache when the machine's RAM cannot be read.
	CacheRAMUnknownMiB = 2048
)

// CacheRAMFor is the prompt cache for a machine with totalMiB of RAM (install.sh's
// cache_ram_for): half the RAM, at most CacheRAMMaxMiB; CacheRAMUnknownMiB when totalMiB is 0
// (not known). One cached agent conversation of the hybrid model is 1-1.5 GiB at 19-44k tokens,
// and an entry larger than the cache is dropped, so 2048 held one conversation; 16384 raised
// the cache hits after a switch between two conversations from 29% to 88% and peaked at
// 9.3 GiB (measured, 2026-11-12). It is a ceiling that fills on a busy node, so it takes at
// most half the RAM: volunteers may run BOINC CPU work beside the node.
func CacheRAMFor(totalMiB int) int {
	if totalMiB <= 0 {
		return CacheRAMUnknownMiB
	}
	return min(totalMiB/2, CacheRAMMaxMiB)
}

// EngineRoles are the roles the default family's model entry announces (the Linux installer's
// node.json, written by config preflight); each tier's are its Roles.
var EngineRoles = []string{"deep", "agent"}

// EngineSettings is one llama-server command: the tier's settings plus where the program and
// the model file are. The zero value is not usable; start from Tier.Engine.
type EngineSettings struct {
	Exe                    string   // llama-server (llama-server.exe on Windows)
	Model                  string   // the GGUF file
	Alias                  string   // the model name it answers under (--alias)
	Roles                  []string // the roles its model entry announces (nil: EngineRoles)
	Host                   string
	Port                   int
	Slots                  int    // parallel requests (-np)
	CtxPerSlot             int    // context per request (--kv-unified-per-slot)
	KV                     string // KV cache type (-ctk, -ctv)
	ReasoningBudget        int
	ReasoningBudgetMessage string
	CacheRAMMiB            int
	// CUDADevice pins the engine to one card (CUDA_VISIBLE_DEVICES) when the machine has
	// several (Choice.Several): the card's UUID. Empty: no pin.
	CUDADevice string
	// Device is the engine's own name for the card to run on ("Vulkan1", from --list-devices), for a
	// Vulkan engine, which also lists integrated graphics. Empty: every device the engine sees.
	Device string
	// Speculative decoding (WithSpec): the mode, its --spec-type, the draft model file and
	// --spec-draft-n-max. Spec empty: none.
	Spec, SpecType, Draft string
	DraftMax              int
	// APIKeyFile, when set, is a file holding the key llama-server requires on every request but
	// /health (--api-key-file; Authorization: Bearer <key>): the BOINC pilot's, a key of its own
	// for each run, so that other programs of the machine's users cannot use the engine or read its
	// /slots and /metrics. Empty: no key (the installer's engine).
	APIKeyFile string
	// Socket, when set, is the Unix socket llama-server listens on instead of Host:Port (its
	// --host takes a path ending in ".sock"; the BOINC pilot on Windows, where a loopback port is
	// not exclusive: llama-server sets SO_REUSEADDR, which lets a program of another account bind
	// the same port). Clients reach it through Transport; Upstream is then SocketUpstream.
	Socket string
}

// SocketUpstream is the engine's base URL when it listens on a Unix socket (EngineSettings.Socket):
// only its path matters, and Transport dials the socket whatever the host.
const SocketUpstream = "http://llama-server.sock"

// WithSpec is e with drafter d, whose model file is at draft.
func (e EngineSettings) WithSpec(d Drafter, draft string) EngineSettings {
	e.Spec, e.SpecType, e.Draft, e.DraftMax = d.Mode, d.SpecType, draft, d.DraftMax
	return e
}

// Engine is the tier's llama-server command with the program at exe and the model at model,
// with the prompt cache for this machine's RAM. A tier with its own drafter (Draft) speculates
// with it, the draft file beside the model under its own name (WithSpec replaces the path).
func (t Tier) Engine(exe, model string) EngineSettings {
	e := EngineSettings{
		Exe: exe, Model: model, Alias: t.Alias, Roles: slices.Clone(t.Roles), Host: EngineHost, Port: EnginePort,
		Slots: EngineSlots, CtxPerSlot: t.Ctx, KV: t.KV,
		ReasoningBudget: ReasoningBudget, ReasoningBudgetMessage: ReasoningBudgetMessage,
		CacheRAMMiB: CacheRAMFor(SystemRAMMiB()),
	}
	if t.Draft != nil {
		e = e.WithSpec(*t.Draft, filepath.Join(filepath.Dir(model), t.Draft.Model.File()))
	}
	return e
}

var reAlias = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// Validate checks the settings as install.sh checks its environment overrides.
func (e EngineSettings) Validate() error {
	var errs []error
	if e.Exe == "" {
		errs = append(errs, errors.New("no llama-server program"))
	}
	if e.Model == "" {
		errs = append(errs, errors.New("no model file"))
	}
	if !reAlias.MatchString(e.Alias) {
		errs = append(errs, fmt.Errorf("model name %q: use letters, digits, '.', '_' and '-'", e.Alias))
	}
	if e.Host == "" || e.Port <= 0 || e.Port > 65535 {
		errs = append(errs, fmt.Errorf("bad engine address %s:%d", e.Host, e.Port))
	}
	// sockaddr_un holds 108 bytes with the final NUL, on Windows as on Linux. llama-server splits
	// --host at commas (several addresses): a path with one would be cut.
	if e.Socket != "" && (!strings.HasSuffix(e.Socket, ".sock") || len(e.Socket) > 107 || strings.Contains(e.Socket, ",")) {
		errs = append(errs, fmt.Errorf("engine socket: a path ending in .sock, without a comma, at most 107 bytes (this one has %d)", len(e.Socket)))
	}
	if e.Slots < 1 || e.CtxPerSlot < 1 {
		errs = append(errs, fmt.Errorf("slots (%d) and context per slot (%d) must be positive", e.Slots, e.CtxPerSlot))
	}
	switch e.KV {
	case "q8_0", "q4_0", "f16":
	default:
		errs = append(errs, fmt.Errorf("KV type %q: must be q8_0, q4_0 or f16", e.KV))
	}
	if e.Spec != "" && (e.SpecType == "" || e.Draft == "" || e.DraftMax < 1) {
		errs = append(errs, fmt.Errorf("speculation %s: no draft model file, type or draft size", e.Spec))
	}
	if e.ReasoningBudget < -1 || e.CacheRAMMiB < 0 {
		errs = append(errs, fmt.Errorf("reasoning budget (%d) must be -1 or more, cache RAM (%d) 0 or more", e.ReasoningBudget, e.CacheRAMMiB))
	}
	return errors.Join(errs...)
}

// Args is llama-server's arguments (without the program), in install.sh's order. They are
// passed as separate arguments, never through a shell, so the budget message needs no quoting.
func (e EngineSettings) Args() []string {
	args := []string{
		"-m", e.Model, "--alias", e.Alias,
		"--host", e.listenHost(), "--port", strconv.Itoa(e.Port), "-ngl", "all", "-fa", "on",
		"-np", strconv.Itoa(e.Slots), "--kv-unified-per-slot", strconv.Itoa(e.CtxPerSlot),
		"--reasoning-budget", strconv.Itoa(e.ReasoningBudget),
		"--reasoning-budget-message", e.ReasoningBudgetMessage, "--no-reasoning-preserve",
		"-ctk", e.KV, "-ctv", e.KV, "--cache-prompt", "--cache-ram", strconv.Itoa(e.CacheRAMMiB), "--metrics",
	}
	if e.Spec != "" {
		args = append(args, "--spec-type", e.SpecType, "-md", e.Draft, "--spec-draft-n-max", strconv.Itoa(e.DraftMax))
	}
	if e.Device != "" {
		args = append(args, "--device", e.Device)
	}
	if e.APIKeyFile != "" {
		args = append(args, "--api-key-file", e.APIKeyFile)
	}
	return args
}

// Env is what the engine's environment adds to the agent's: no crash backtrace (on Linux, ggml
// forks a debugger for it, which can hang the process instead of ending it; the same setting
// as install.sh's unit) and the card pin, if any.
func (e EngineSettings) Env() []string {
	env := []string{"GGML_NO_BACKTRACE=1"}
	if e.CUDADevice != "" {
		env = append(env, "CUDA_VISIBLE_DEVICES="+e.CUDADevice)
	}
	return env
}

// listenHost is llama-server's --host: the socket's path when it has one (it then ignores --port,
// which must still be set), else Host.
func (e EngineSettings) listenHost() string {
	if e.Socket != "" {
		return e.Socket
	}
	return e.Host
}

// Upstream is the engine's base URL for the agent ("http://127.0.0.1:8000"; SocketUpstream with a
// socket).
func (e EngineSettings) Upstream() string {
	if e.Socket != "" {
		return SocketUpstream
	}
	return fmt.Sprintf("http://%s:%d", e.Host, e.Port)
}

// Transport is what reaches the engine: nil (http.DefaultTransport) over TCP, and with a socket a
// transport that dials only that socket, whatever host a request names.
func (e EngineSettings) Transport() http.RoundTripper {
	if e.Socket == "" {
		return nil
	}
	path := e.Socket
	var d net.Dialer
	return &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			c, err := d.DialContext(ctx, "unix", path)
			var oe *net.OpError
			if errors.As(err, &oe) {
				// Without the path, which names the volunteer's folders: dial errors reach the
				// task's public log and the gateway.
				err = &net.OpError{Op: oe.Op, Net: oe.Net, Err: oe.Err}
			}
			return c, err
		},
		MaxIdleConns: 8, IdleConnTimeout: 90 * time.Second,
	}
}

// Client is an http.Client on Transport.
func (e EngineSettings) Client() *http.Client {
	if t := e.Transport(); t != nil {
		return &http.Client{Transport: t}
	}
	return http.DefaultClient
}

// ModelInfo is the node's model entry for the gateway, as install.sh's gen_node_config writes it.
func (e EngineSettings) ModelInfo() protocol.ModelInfo {
	roles := e.Roles
	if len(roles) == 0 {
		roles = EngineRoles
	}
	return protocol.ModelInfo{Name: e.Alias, Roles: slices.Clone(roles), Slots: e.Slots, Ctx: e.CtxPerSlot}
}

// Preset is the label the local UI shows for these settings, as install.sh's AISATHOME_PRESET:
// "standard: 1 x 81920 tokens, KV q4_0", with ", speculation mtp" when it speculates.
func (e EngineSettings) Preset(tier string) string {
	p := fmt.Sprintf("%s: %d x %d tokens, KV %s", tier, e.Slots, e.CtxPerSlot, e.KV)
	if e.Spec != "" {
		p += ", speculation " + e.Spec
	}
	return p
}

// CheckPort refuses when something already listens on the engine's port: the agent would
// otherwise send the node's requests to that program, whose /health may answer as well.
//
// With a socket (Socket) it refuses when something answers on it, and otherwise removes the file a
// crashed engine left there: llama-server cannot bind a socket path that exists.
func (e EngineSettings) CheckPort() error {
	if e.Socket != "" {
		if c, err := net.DialTimeout("unix", e.Socket, time.Second); err == nil {
			c.Close()
			return errors.New("the engine's socket is already in use by another program")
		}
		if err := os.Remove(e.Socket); err != nil && !errors.Is(err, fs.ErrNotExist) {
			var pe *fs.PathError
			if errors.As(err, &pe) {
				err = pe.Err // no path: the log is public
			}
			return fmt.Errorf("the engine's socket: removing a stale one: %w", err)
		}
		return nil
	}
	addr := net.JoinHostPort(e.Host, strconv.Itoa(e.Port))
	inUse := fmt.Errorf("port %d on %s is already in use by another program (another llama-server?); the engine needs it. Close that program, then start the engine again", e.Port, e.Host)
	if c, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
		c.Close()
		return inUse
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return inUse
	}
	return ln.Close()
}

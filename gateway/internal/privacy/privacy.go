// Package privacy is what the gateway does to a request before a node sees it, and to the answer
// on its way back: it strips who asked (ForNode), replaces credentials in well-known formats with
// placeholders and restores them in answers where that is safe (Redactor, Restorer), and finds
// personal data that keeps a request on the requester's own nodes (PIIKind). It needs nothing of
// the gateway's own types; the gateway decides what to do with what it finds.
//
// SPDX-License-Identifier: Apache-2.0
package privacy

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/aisathome/aisathome/gateway/internal/guard"
	"github.com/aisathome/aisathome/protocol"
)

// ---------------------------------------------------------------- identity stripping

// nodeParams are the request fields a node may see. Everything else (user, metadata,
// session or chat ids that clients add) stays at the gateway: nodes see what to compute,
// not who asked.
var nodeParams = map[string]bool{
	"model": true, "messages": true, "stream": true, "stream_options": true,
	"max_tokens": true, "max_completion_tokens": true, "temperature": true, "top_p": true,
	"top_k": true, "min_p": true, "typical_p": true, "stop": true, "seed": true,
	"presence_penalty": true, "frequency_penalty": true, "repeat_penalty": true,
	"repeat_last_n": true, "logit_bias": true, "logprobs": true, "top_logprobs": true, "n": true,
	"tools": true, "tool_choice": true, "parallel_tool_calls": true, "response_format": true,
	"chat_template_kwargs": true, "reasoning_effort": true, "grammar": true, "json_schema": true,
	// thinking limits, checked by the gateway's checkReasoningBudget before a request is routed
	"thinking_budget_tokens": true, "reasoning_budget_tokens": true, "reasoning_budget_message": true,
}

// messageFields are the per-message fields a node may see. "name" is kept only for tool
// results, where it names the tool; on user or system messages it is often a person's name.
var messageFields = map[string]bool{
	"role": true, "content": true, "tool_calls": true, "tool_call_id": true, "reasoning_content": true,
}

// templateKwargs are the chat_template_kwargs a node may see: the template switches the
// gateway renders itself (argsOf, gateway/internal/count). Other keys change nothing in the
// rendered prompt, so they stay at the gateway like any other field a client adds.
var templateKwargs = map[string]bool{
	"enable_thinking": true, "preserve_thinking": true, "preserve_reasoning": true, "reasoning_effort": true,
}

// ForNode returns a copy of the request body with only the fields a node may see.
func ForNode(body map[string]any) map[string]any {
	out := make(map[string]any, len(body))
	for k, v := range body {
		if nodeParams[k] {
			out[k] = v
		}
	}
	if kw, ok := body["chat_template_kwargs"].(map[string]any); ok {
		clean := make(map[string]any, len(kw))
		for k, v := range kw {
			if templateKwargs[k] {
				clean[k] = v
			}
		}
		out["chat_template_kwargs"] = clean
	}
	if msgs, ok := body["messages"].([]any); ok {
		clean := make([]any, 0, len(msgs))
		for _, m := range msgs {
			mm, ok := m.(map[string]any)
			if !ok {
				continue
			}
			c := map[string]any{}
			for k, v := range mm {
				if messageFields[k] || (k == "name" && (mm["role"] == "tool" || mm["role"] == "function")) {
					c[k] = v
				}
			}
			clean = append(clean, c)
		}
		out["messages"] = clean
	}
	return out
}

// ---------------------------------------------------------------- secret redaction

// secretPatterns match credentials in well-known formats. They are replaced by placeholders
// before a request reaches a node and restored in the answer, so the node never sees them.
// Deliberately format-based (high precision): generic "password = ..." rules would also hit
// ordinary code and degrade answers.
var secretPatterns = []*regexp.Regexp{
	// PEM and OpenSSH private keys, and PGP private key blocks
	regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----.*?-----END [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----`),
	regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`),                                         // AWS access key id
	regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{36,255}|github_pat_[A-Za-z0-9_]{22,255})\b`), // GitHub
	regexp.MustCompile(`\bsk-(?:ant-|proj-)?[A-Za-z0-9_\-]{20,}`),                               // OpenAI, Anthropic and similar
	regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9\-]{10,}`),                                       // Slack
	regexp.MustCompile(`\b(?:sk|rk)_(?:live|test)_[A-Za-z0-9]{16,}\b`),                          // Stripe
	regexp.MustCompile(`\bAIza[0-9A-Za-z_\-]{35}\b`),                                            // Google API key
	regexp.MustCompile(`\bhf_[A-Za-z0-9]{30,}\b`),                                               // Hugging Face
	regexp.MustCompile(`\beyJ[A-Za-z0-9_\-]{10,}\.eyJ[A-Za-z0-9_\-]{10,}\.[A-Za-z0-9_\-]{10,}`), // JWT
	// The credentials the gateway issues (their grammar is package protocol's), each tested in the
	// gateway's TestIssuedCredentialsRedacted: API keys "ak-<secret>" (newAPIKey, KeysFile.Add),
	// and a node token from the config that runs "nt-" and its secret together; node tokens
	// "nt-<node id>.<secret>" (newNodeToken) of an account's node ("n-<8 hex>") and of a node without
	// an account ("a-<8 hex>", RegisterAnon); and pilot credentials "pc-<12 hex>.<secret>"
	// (newPilotCredential). Those with an id are matched also glued to a word.
	regexp.MustCompile(`\b(?:` + protocol.APIKeyPattern(protocol.SecretMinLen) + `|` +
		regexp.QuoteMeta(protocol.NodeTokenPrefix) + protocol.SecretPattern(protocol.SecretMinLen) + `)`),
	regexp.MustCompile(protocol.NodeTokenPattern(protocol.SecretMinLen)),
	regexp.MustCompile(protocol.PilotCredentialPattern(protocol.SecretMinLen)),
	// Developer tokens that agents meet in .env files, CI configs and shell history. Each has a
	// fixed marker and a long random part, so ordinary code does not match.
	regexp.MustCompile(`\bgl(?:pat|dt|rt|ptt|soat)-[A-Za-z0-9_\-]{20,}` + // GitLab
		`|\bnpm_[A-Za-z0-9]{36}\b` + // npm
		`|\bpypi-AgEIcHlwaS5vcmc[A-Za-z0-9_\-]{50,}` + // PyPI
		`|\bgsk_[A-Za-z0-9]{48,}\b` + // Groq
		`|\br8_[A-Za-z0-9]{37}\b` + // Replicate
		`|\bxai-[A-Za-z0-9]{70,}\b` + // xAI
		`|\bSG\.[A-Za-z0-9_\-]{22}\.[A-Za-z0-9_\-]{43}\b` + // SendGrid
		`|\bya29\.[A-Za-z0-9_\-]{30,}` + // Google OAuth access token
		`|\bwhsec_[A-Za-z0-9]{32,}\b` + // Stripe webhook secret
		`|\bdo[opr]_v1_[a-f0-9]{64}\b` + // DigitalOcean
		`|\bshp(?:at|ca|pa|ss)_[a-fA-F0-9]{32}\b` + // Shopify
		`|\bhv[sb]\.[A-Za-z0-9_\-]{24,}` + // HashiCorp Vault
		`|\blin_api_[A-Za-z0-9]{40}\b` + // Linear
		`|\bsbp_[a-f0-9]{40}\b` + // Supabase
		`|\btskey-[a-z]+-[A-Za-z0-9]{6,}-[A-Za-z0-9]{16,}` + // Tailscale
		`|\bAGE-SECRET-KEY-1[0-9A-Z]{58}\b` + // age
		`|\b\d{8,10}:AA[A-Za-z0-9_\-]{33}\b`), // Telegram bot
	// Webhook URLs: whoever has one can post as the owner.
	regexp.MustCompile(`https://hooks\.slack\.com/(?:services|workflows|triggers)/[A-Za-z0-9/_\-]{20,}` +
		`|https://(?:canary\.|ptb\.)?discord(?:app)?\.com/api/webhooks/\d+/[A-Za-z0-9_\-]{30,}`),
}

// SecretSpans returns where secretPatterns match in s, as start and end offsets: pattern by
// pattern in the order of secretPatterns, and within one pattern in the order of the text.
// Matches of different patterns may overlap.
func SecretSpans(s string) [][]int {
	var spans [][]int
	for _, p := range secretPatterns {
		spans = append(spans, p.FindAllStringIndex(s, -1)...)
	}
	return spans
}

// Redactor replaces secrets with per-request placeholders and restores them. Its mapping
// lives only in memory for one request and is never logged or sent to a node.
//
// Placeholders keep the secret's format ("sk-proj-AISX7f3a01XXXX..." for "sk-proj-AbCd..."):
// a model handles them like any other key. Obviously marked placeholders ("[[SECRET_1]]")
// made the model refuse to repeat or write them (measured 2026-10-09).
type Redactor struct {
	nonce     string
	byValue   map[string]string // secret → placeholder
	byPH      map[string]string // placeholder → secret
	maxLen    int
	overflow  bool           // more secrets than maxRedactions: the request must not be forwarded
	restoreOn bool           // KeyInfo.RestoreSecrets: put secrets back into answer text
	re        *regexp.Regexp // matches any placeholder of this request (built lazily)
}

// maxRedactions bounds the work per request (a request stuffed with fake keys would otherwise
// make every streamed chunk expensive).
const maxRedactions = 256

func NewRedactor() *Redactor {
	b := make([]byte, 2)
	rand.Read(b)
	return &Redactor{nonce: hex.EncodeToString(b), byValue: map[string]string{}, byPH: map[string]string{}}
}

func (r *Redactor) Active() bool { return len(r.byPH) > 0 }

// Overflow reports whether the request held more secrets than maxRedactions: it must not be
// forwarded.
func (r *Redactor) Overflow() bool { return r.overflow }

// SetRestore sets whether secrets are put back into answer text (KeyInfo.RestoreSecrets).
func (r *Redactor) SetRestore(on bool) { r.restoreOn = on }

// Restoring reports whether answers need rewriting at all.
func (r *Redactor) Restoring() bool { return r.restoreOn && r.Active() }

// typePrefixRe matches the fixed marker that names a secret's kind. The placeholder keeps
// only this marker, never any of the random part.
var typePrefixRe = regexp.MustCompile(`^(?:sk-(?:proj-|ant-)?|gh[pousr]_|github_pat_|AKIA|ASIA|xox[abprs]-|[sr]k_(?:live|test)_|whsec_|AIza|hf_|eyJ|` +
	regexp.QuoteMeta(protocol.APIKeyPrefix) + `|` + regexp.QuoteMeta(protocol.NodeTokenPrefix) + `|` + regexp.QuoteMeta(protocol.PilotCredentialPrefix) +
	`|gl(?:pat|dt|rt|ptt|soat)-|npm_|pypi-|gsk_|r8_|xai-|SG\.|ya29\.|do[opr]_v1_|shp(?:at|ca|pa|ss)_|hv[sb]\.|lin_api_|sbp_|tskey-|AGE-SECRET-KEY-1` +
	`|https://hooks\.slack\.com/[a-z]+/|https://(?:canary\.|ptb\.)?discord(?:app)?\.com/api/webhooks/)`)

// TypePrefix is the part of a secret that names its kind ("sk-proj-", "ghp_", "AKIA").
func TypePrefix(s string) string { return typePrefixRe.FindString(s) }

// pemArmour finds a private key block's BEGIN and END lines (as the secret pattern matches them).
var pemArmour = regexp.MustCompile(`-----(?:BEGIN|END) [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----`)

func (r *Redactor) placeholder(secret string) string {
	n := len(r.byPH) + 1
	if strings.HasPrefix(secret, "-----BEGIN") { // private key block: keep the armour, nothing between it
		// Built from the two armour lines alone: a block on one line (a JSON key file's "\n", an .env value)
		// or with key data on an armour's line must not carry any of the key into the placeholder.
		armour := pemArmour.FindAllString(secret, -1)
		sep := " "
		switch {
		case strings.Contains(secret, "\n"):
			sep = "\n"
		case strings.Contains(secret, `\n`):
			sep = `\n`
		}
		return armour[0] + sep + fmt.Sprintf("AISX%s%02dREDACTEDKEY", r.nonce, n) + sep + armour[len(armour)-1]
	}
	ph := TypePrefix(secret) + fmt.Sprintf("AISX%s%02d", r.nonce, n)
	if pad := len(secret) - len(ph); pad > 0 {
		ph += strings.Repeat("X", pad)
	}
	return ph
}

func (r *Redactor) redactText(s string) string {
	for _, p := range secretPatterns {
		s = p.ReplaceAllStringFunc(s, func(secret string) string {
			if ph, ok := r.byValue[secret]; ok {
				return ph
			}
			if _, isPH := r.byPH[secret]; isPH || strings.Contains(secret, "AISX"+r.nonce) {
				return secret // already a placeholder (matched again by a later pattern)
			}
			if len(r.byPH) >= maxRedactions {
				r.overflow = true
				return secret
			}
			ph := r.placeholder(secret)
			r.byValue[secret], r.byPH[ph] = ph, secret
			r.maxLen = max(r.maxLen, len(ph))
			return ph
		})
	}
	return s
}

// Restore policy. A malicious node can place a placeholder where the client will send it
// somewhere: a link or image the chat UI loads, a tool call, or a command written as text.
// So by default nothing is restored (KeyInfo.RestoreSecrets). For keys that opt in,
// placeholders are never restored into tool arguments, and in a text field only if the
// whole field, before and after the placeholder, shows nothing URL-, path-, command- or
// markup-like. This is a second line of defence, not a guarantee; it fails closed.
var urlish = regexp.MustCompile(`(?i)[/\\?:%<>{}\[\]` + "`" + `@]|&#|www\.|[a-z0-9-]\.[a-z]{2,}|\d\.\d|[\x{FF0E}\x{3002}\x{FF61}]` +
	`|\b(?:0x[0-9a-f]{6,}|\d{8,10})\b|\b(?:curl|wget|nc|ncat|socat|telnet|ssh|scp|ftp|fetch|iwr|irm|invoke-\w+|http\w*)\b`)

// maxHeld bounds the text held back per field while waiting to decide; beyond it the
// placeholders simply stay.
const maxHeld = 64 << 10

// tailLen is how much emitted field text is kept to detect markers that span chunks.
const tailLen = 300

// matcher returns a regexp that matches this request's placeholders.
func (r *Redactor) matcher() *regexp.Regexp {
	if r.re == nil {
		alts := make([]string, 0, len(r.byPH))
		for ph := range r.byPH {
			alts = append(alts, regexp.QuoteMeta(ph))
		}
		r.re = regexp.MustCompile(strings.Join(alts, "|"))
	}
	return r.re
}

// Restore puts secrets back into a complete text field, if the field allows it.
func (r *Redactor) Restore(s string) string { return r.restoreField(false, "", s) }

// restoreField restores the placeholders in s, the rest of a text field, unless the field
// (seen: its earlier text already had a marker; tail: the end of its earlier text) has
// anything URL-like.
func (r *Redactor) restoreField(seen bool, tail, s string) string {
	if !r.restoreOn || !r.Active() || seen || !strings.Contains(s, "AISX"+r.nonce) || urlish.MatchString(tail+s) {
		return s
	}
	return r.matcher().ReplaceAllStringFunc(s, func(ph string) string { return r.byPH[ph] })
}

// bodyTextFields are the request fields whose strings a node sees.
var bodyTextFields = []string{"messages", "tools", "tool_choice", "stop", "response_format", "grammar", "json_schema", "chat_template_kwargs",
	"reasoning_budget_message"}

// RequestText is the text of a request that the client wrote, for the guards' address check
// (guard.RequestText, over the fields a node sees).
func RequestText(body map[string]any) string { return guard.RequestText(body, bodyTextFields) }

// RedactBody replaces secrets in every string a node will see: all message fields
// (content, earlier reasoning, tool calls and results), tool definitions, stop sequences and
// response formats. It modifies body in place.
func (r *Redactor) RedactBody(body map[string]any) {
	for _, k := range bodyTextFields {
		if v, ok := body[k]; ok {
			body[k] = r.redactValue(v)
		}
	}
}

func (r *Redactor) redactValue(v any) any {
	switch x := v.(type) {
	case string:
		return r.redactText(x)
	case []any:
		for i := range x {
			x[i] = r.redactValue(x[i])
		}
	case map[string]any:
		// Keys too: a tool's JSON schema names its properties with keys, and a client can put
		// anything there (an example credential as a property name, say).
		var renamed map[string]string
		for k := range x {
			x[k] = r.redactValue(x[k])
			if rk := r.redactText(k); rk != k {
				if renamed == nil {
					renamed = map[string]string{}
				}
				renamed[k] = rk
			}
		}
		for k, rk := range renamed {
			x[rk] = x[k]
			delete(x, k)
		}
	}
	return v
}

// partialStart returns the index from which s ends in what could still become one of this
// request's placeholders (so it must be held back until the next chunk), or len(s).
func (r *Redactor) partialStart(s string) int {
	for i := max(0, len(s)-r.maxLen+1); i < len(s); i++ {
		t := s[i:]
		for ph := range r.byPH {
			if len(t) < len(ph) && strings.HasPrefix(ph, t) {
				return i
			}
		}
	}
	return len(s)
}

// Restorer restores placeholders in a stream of chat.completion.chunk objects (text fields
// only). A placeholder can be split across chunks, so text that may be the start of one is
// held back per field until it is complete or the stream ends.
type Restorer struct {
	r       *Redactor
	pending map[string]string // "choice/field" → held-back text
	seen    map[string]bool   // URL-like text has appeared in the field
	tail    map[string]string // end of the field's emitted text
}

func NewRestorer(r *Redactor) *Restorer {
	return &Restorer{r: r, pending: map[string]string{}, seen: map[string]bool{}, tail: map[string]string{}}
}

// Chunk rewrites one streamed chunk: out goes to the client, and orig is the same chunk as
// the node wrote it (placeholders, not secrets), cut to the text out releases. Text held back
// is in neither: orig is what of the node's answer reached the client (credit). Unparseable
// chunks pass through unchanged.
func (s *Restorer) Chunk(raw []byte) (out, orig []byte) {
	var c map[string]any
	if json.Unmarshal(raw, &c) != nil {
		return raw, raw
	}
	type field struct {
		delta          map[string]any
		name           string
		node, restored string
	}
	var set []field
	choices, _ := c["choices"].([]any)
	kept := choices[:0]
	for _, ch := range choices {
		cm, ok := ch.(map[string]any)
		if !ok {
			continue
		}
		// Requests ask for one answer (n=1): other indexes come from a misbehaving node, and
		// each fresh one would get its own held-back text.
		if i, isNum := cm["index"].(float64); cm["index"] != nil && (!isNum || i != 0) {
			continue
		}
		kept = append(kept, ch)
		idx := "0"
		delta, _ := cm["delta"].(map[string]any)
		final := cm["finish_reason"] != nil
		if delta == nil && final {
			delta = map[string]any{}
			cm["delta"] = delta
		}
		if delta == nil {
			continue
		}
		for _, f := range []string{"content", "reasoning_content"} {
			key := idx + "/" + f
			if v, ok := delta[f].(string); ok || (final && s.pending[key] != "") {
				if node, restored := s.take(key, v, final); restored != "" || ok {
					set = append(set, field{delta, f, node, restored})
				}
			}
		}
	}
	if c["choices"] != nil {
		c["choices"] = kept
	}
	for _, f := range set {
		f.delta[f.name] = f.restored
	}
	out, err := json.Marshal(c)
	if err != nil {
		return raw, raw
	}
	for _, f := range set {
		f.delta[f.name] = f.node
	}
	if orig, err = json.Marshal(c); err != nil {
		return raw, raw
	}
	return out, orig
}

// take appends text to the field's held-back text and returns what can be released now, as
// the node wrote it and restored. Once a placeholder appears, the rest of the field is held
// until it ends (or exceeds maxHeld): whether it may be restored depends on what follows it
// too.
func (s *Restorer) take(key, text string, final bool) (node, restored string) {
	raw := s.pending[key] + text
	if final {
		delete(s.pending, key)
		return raw, s.r.restoreField(s.seen[key], s.tail[key], raw)
	}
	cut := s.r.partialStart(raw) // hold back a possible placeholder start
	if m := s.r.matcher().FindStringIndex(raw); m != nil && m[0] < cut {
		cut = m[0]
	}
	if len(raw)-cut > maxHeld { // give up: release it all with the placeholders
		s.seen[key], cut = true, len(raw)
	}
	s.pending[key] = raw[cut:]
	out := raw[:cut]
	s.seen[key] = s.seen[key] || urlish.MatchString(s.tail[key]+out)
	if tail := s.tail[key] + out; len(tail) > tailLen {
		s.tail[key] = tail[len(tail)-tailLen:]
	} else {
		s.tail[key] = tail
	}
	return out, out // before a placeholder (or with them all kept): nothing to restore
}

// Flush returns a chunk carrying all held-back text, restored and as the node wrote it, or
// nil (for the end of a stream without a finish_reason).
func (s *Restorer) Flush() (out, orig []byte) {
	if len(s.pending) == 0 {
		return nil, nil
	}
	deltas := map[string]map[string]any{}
	nodeDeltas := map[string]map[string]any{}
	for key, rest := range s.pending {
		parts := strings.SplitN(key, "/", 2)
		d := deltas[parts[0]]
		if d == nil {
			d = map[string]any{}
			deltas[parts[0]] = d
			nodeDeltas[parts[0]] = map[string]any{}
		}
		d[parts[1]] = s.r.restoreField(s.seen[key], s.tail[key], rest)
		nodeDeltas[parts[0]][parts[1]] = rest
	}
	s.pending = map[string]string{}
	build := func(ds map[string]map[string]any) []byte {
		var choices []any
		for idx, d := range ds {
			i, _ := strconv.Atoi(idx)
			choices = append(choices, map[string]any{"index": i, "delta": d})
		}
		b, _ := json.Marshal(map[string]any{"choices": choices})
		return b
	}
	return build(deltas), build(nodeDeltas)
}

// ---------------------------------------------------------------- personal data

// piiPatterns flag requests that carry personal data; such requests go to the requester's own nodes
// only, or are refused (the gateway's routing.go). The text itself is not changed: names and
// addresses cannot be found reliably, and rewriting them would degrade answers.
var (
	emailRe = regexp.MustCompile(`\b[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}\b`)
	digitRe = regexp.MustCompile(`\b\d(?:[ \-]?\d){10,18}\b`)
	ibanRe  = regexp.MustCompile(`\b[A-Z]{2}\d{2}(?: ?[A-Z0-9]{4}){2,7}(?: ?[A-Z0-9]{1,4})?\b`)
)

// hasPII reports whether any message text contains personal data (PIIKind).
func hasPII(body map[string]any) bool { return PIIKind(body) != "" }

// The kinds PIIKind names, for the error message and the refusal log (never the value).
const (
	PIIEmail = "an email address"
	piiCard  = "a payment card number"
	piiIBAN  = "an IBAN"
	piiFnr   = "a Norwegian national identity number"
)

// PIIKind is the kind of the first personal data found in the message texts ("" = none): an
// email address, a payment card number (13 to 19 digits and Luhn), an IBAN (mod 97) or a
// Norwegian national identity number (a birth date and mod 11).
//
// Luhn passes one long number in ten, so a prove2me definition's exact rationals, or a log of
// millisecond timestamps, sent a whole agent session to trusted nodes only, and with none online
// every later request of it failed (2026-11-07). Only what cannot be a card is left out, so a
// real card is never missed (review of 21f1ddd: an issuer table and any "/" did): a number
// in a fraction of two long numbers, a decimal's digits, a negative number, and a 13-digit number
// that starts with 1 (a millisecond timestamp; no network issues 13-digit cards there).
func PIIKind(body map[string]any) string {
	kind := ""
	eachText(body, func(s string) {
		if kind != "" {
			return
		}
		if emailRe.MatchString(s) {
			kind = PIIEmail
			return
		}
		for _, loc := range digitRe.FindAllStringIndex(s, -1) {
			if inArithmetic(s, loc[0], loc[1]) {
				continue
			}
			groups := strings.FieldsFunc(s[loc[0]:loc[1]], func(r rune) bool { return r == ' ' || r == '-' })
			if k := idIn(groups); k != "" {
				kind = k
				return
			}
		}
		for _, m := range ibanRe.FindAllString(s, -1) {
			if iban(strings.ReplaceAll(m, " ", "")) {
				kind = piiIBAN
				return
			}
		}
	})
	return kind
}

// fractionOperand is the shortest run of digits on the other side of a fraction bar that makes
// a number an operand: exact rationals in mathematics are long on both sides, while a card's
// expiry date ("4111…/12/27") or a path ("/cards/4111…") is not.
const fractionOperand = 10

// inArithmetic reports whether s[i:j], a run of digits, is an operand in arithmetic: one side of
// a fraction whose other side is a long number too (spaces allowed around the bar), inside a
// decimal ("0.5623…", "3.14…"), or a negative number (a minus sign not between digits, which
// would be a separator).
func inArithmetic(s string, i, j int) bool {
	digits := func(t string) int {
		n := 0
		for n < len(t) && t[n] >= '0' && t[n] <= '9' {
			n++
		}
		return n
	}
	before, after := strings.TrimRight(s[:i], " "), strings.TrimLeft(s[j:], " ")
	if strings.HasSuffix(before, "/") {
		b := strings.TrimRight(before[:len(before)-1], " ")
		k := len(b)
		for k > 0 && b[k-1] >= '0' && b[k-1] <= '9' {
			k--
		}
		if len(b)-k >= fractionOperand {
			return true
		}
	}
	if strings.HasPrefix(after, "/") && digits(strings.TrimLeft(after[1:], " ")) >= fractionOperand {
		return true
	}
	if i > 0 && s[i-1] == '.' && i > 1 && s[i-2] >= '0' && s[i-2] <= '9' {
		return true // the digits after a decimal point
	}
	if j+1 < len(s) && s[j] == '.' && s[j+1] >= '0' && s[j+1] <= '9' {
		return true // the digits before one
	}
	if i > 0 && s[i-1] == '-' && (i == 1 || s[i-2] < '0' || s[i-2] > '9') {
		return true
	}
	return false
}

// idIn looks for a card or identity number in a run of digit groups (the run split at single
// spaces and dashes). Groups are joined only in the layouts people write these numbers in: a card
// in groups of four (the last one shorter), as Amex 4-6-5 or Diners 4-6-4; an identity number as
// 6+5. Other joins are numbers side by side, such as a directory listing's columns ("drwxr-xr-x
// 3 1000 1000 4096": links, owner, group, size), which joined pass Luhn. Each run of consecutive
// groups is tried, so a card after a short number ("page 3 4111 1111 1111 1111") still counts.
func idIn(groups []string) string {
	for i := range groups {
		for j := i + 1; j <= len(groups); j++ {
			g := groups[i:j]
			d := strings.Join(g, "")
			if strings.Trim(d, "0") == "" {
				continue // git's null hash in a diff of a new file (index 00000000000..3446d1c680f): both checks pass zeros
			}
			if cardLayout(g) && cardNumber(d) {
				return piiCard
			}
			if len(d) == 11 && (len(g) == 1 || len(g) == 2 && len(g[0]) == 6) && fodselsnummer(d) {
				return piiFnr
			}
		}
	}
	return ""
}

// cardLayout reports whether digit groups are laid out as a card number is printed: unbroken, in
// groups of four with a last group of at most four (4-4-4-4, 4-4-4-4-3), or Amex/Diners style
// (4-6-5, 4-6-4). Other groupings are not joined: a directory listing's numeric columns ("1 65534
// 65534 4109": links, owner, group, size) would pass Luhn joined, and every wider rule tried
// matched some listing (the reviews of c6321a7 and 073c340). So a card typed in unusual
// groups (8-8) is not detected, as one typed with dots or slashes between groups never was.
func cardLayout(g []string) bool {
	if len(g) == 1 {
		return true
	}
	if len(g[0]) != 4 {
		return false
	}
	if len(g) == 3 && len(g[1]) == 6 && (len(g[2]) == 5 || len(g[2]) == 4) {
		return true
	}
	for _, x := range g[1 : len(g)-1] {
		if len(x) != 4 {
			return false
		}
	}
	return len(g[len(g)-1]) <= 4
}

// cardNumber reports whether d (digits only) could be a payment card number: 13 to 19 digits
// and the Luhn check, except a number that starts with 1 and is not 15 digits long. Those are
// timestamps in milli-, micro- or nanoseconds (13, 16 and 19 digits, 2001 to 2286); the only
// cards that start with 1 are UATP's (the airlines'), which have 15 digits (review of
// 9c299ec).
func cardNumber(d string) bool {
	n := len(d)
	if n < 13 || n > 19 || !luhn(d) {
		return false
	}
	return d[0] != '1' || n == 15
}

func eachText(body map[string]any, f func(string)) {
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case string:
			f(x)
		case []any:
			for _, e := range x {
				walk(e)
			}
		case map[string]any:
			for _, e := range x {
				walk(e)
			}
		}
	}
	for _, k := range bodyTextFields {
		walk(body[k])
	}
}

func luhn(d string) bool {
	sum, alt := 0, false
	for i := len(d) - 1; i >= 0; i-- {
		n := int(d[i] - '0')
		if alt {
			if n *= 2; n > 9 {
				n -= 9
			}
		}
		sum, alt = sum+n, !alt
	}
	return sum%10 == 0
}

// fodselsnummer checks a Norwegian national identity number: a birth date (day plus 40 for a
// D-number; month plus 40 for an H-number, plus 80 for a synthetic test number) and the two
// mod-11 control digits. The control digits alone pass about one 11-digit number in 120.
func fodselsnummer(d string) bool {
	n := make([]int, 11)
	for i := range n {
		n[i] = int(d[i] - '0')
	}
	day, month := n[0]*10+n[1], n[2]*10+n[3]
	if day > 40 {
		day -= 40
	}
	if month > 80 {
		month -= 80
	} else if month > 40 {
		month -= 40
	}
	if day < 1 || day > 31 || month < 1 || month > 12 {
		return false
	}
	ctrl := func(w []int, upto int) int {
		s := 0
		for i := 0; i < upto; i++ {
			s += w[i] * n[i]
		}
		c := 11 - s%11
		if c == 11 {
			c = 0
		}
		return c
	}
	k1 := ctrl([]int{3, 7, 6, 1, 8, 9, 4, 5, 2}, 9)
	k2 := ctrl([]int{5, 4, 3, 2, 7, 6, 5, 4, 3, 2}, 10)
	return k1 != 10 && k2 != 10 && k1 == n[9] && k2 == n[10]
}

func iban(s string) bool {
	if len(s) < 15 || len(s) > 34 {
		return false
	}
	r := s[4:] + s[:4]
	mod := 0
	for _, c := range r {
		switch {
		case c >= '0' && c <= '9':
			mod = (mod*10 + int(c-'0')) % 97
		case c >= 'A' && c <= 'Z':
			v := int(c-'A') + 10
			mod = (mod*100 + v) % 97
		default:
			return false
		}
	}
	return mod == 1
}

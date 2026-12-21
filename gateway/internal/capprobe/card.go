// SPDX-License-Identifier: Apache-2.0
package capprobe

import (
	"fmt"
	"sort"
	"time"
)

// Card is the capacity probe's card on /account/ops.
type Card struct {
	Mode    string // "observe-only", or how it counts towards withholding
	Rows    []CardRow
	Failing int // final fails
	Pending int // not decided yet
}

// CardRow is one record.
type CardRow struct {
	Key, Node, Where, Model, Result, Attempt, Prompt, Prefill, Reason string
	Dropped                                                           int
	Connected, Final                                                  bool
}

// CardTemplate is the card's html/template text; its data is a *Card. mcbadge is the ops page's badge
// class for a result.
const CardTemplate = `{{with .}}<div class="card" id="capacity-probe"><div class="card-head"><h2>Capacity probe</h2><span class="badge {{if eq .Mode "observe-only"}}paused{{else}}held{{end}}" data-mode>{{.Mode}}</span></div>
<p class="mut small">Once per node and model (a pilot: per BOINC host, agent and model), at its first slot: a prompt that fills the tier's context with a code early in it, which the answer must give back. Slow: no answer within the deadline (not a fail). Prefill: the gateway's time to the first text. {{.Failing}} failing, {{.Pending}} not decided. <code>aisathome-gateway accounts model-check [node]</code> lists the attempts.</p>
{{if .Rows}}<div class="table-wrap"><table><tr><th>Node or host</th><th>Result</th><th>Last attempt</th><th class="num">Prompt</th><th class="num">Prefill</th><th class="num">No answer</th></tr>
{{range .Rows}}<tr data-cap-key="{{.Key}}"><td data-label="Node or host"><code>{{.Where}}</code>{{if not .Connected}} <span class="badge offline">offline</span>{{end}}<br><span class="mut small">{{.Node}} · {{.Model}}</span></td>
<td data-label="Result"><span class="badge {{mcbadge .Result}}" data-result>{{.Result}}{{if not .Final}} (open){{end}}</span>{{with .Reason}}<br><span class="mut small">{{.}}</span>{{end}}</td>
<td data-label="Last attempt">{{.Attempt}}</td><td data-label="Prompt" class="num">{{.Prompt}}</td><td data-label="Prefill" class="num">{{.Prefill}}</td><td data-label="No answer" class="num">{{.Dropped}}</td></tr>{{end}}</table></div>
{{else}}<p class="mut">No node probed yet.</p>{{end}}</div>{{end}}`

// NewCard builds the card: fails first, then open records, then by key. connected reports whether a
// node is connected now; ago formats a time before now.
func NewCard(recs map[string]*Record, mode string, connected func(node string) bool, ago func(time.Duration) string, now time.Time) *Card {
	c := &Card{Mode: mode}
	rank := map[string]int{Fail: 0, Slow: 1, Pending: 2, Pass: 3}
	for _, r := range recs {
		row := CardRow{Key: r.Key, Node: r.Node, Where: r.Node, Model: r.Model, Result: r.Result(), Dropped: r.Dropped,
			Connected: connected(r.Node), Final: r.Final(), Attempt: "–", Prompt: "–", Prefill: "–"}
		if r.Host != "" {
			row.Where = r.Host
			if r.Agent != "" {
				row.Where += " · " + r.Agent
			}
		}
		if n := len(r.Attempts); n > 0 {
			a := r.Attempts[n-1]
			row.Attempt = fmt.Sprintf("%s, %s (%d of %d)", a.Verdict, ago(now.Sub(a.At)), n, MaxJudged)
			row.Prompt = fmt.Sprintf("%d of %d", a.PromptTokens, r.Ctx)
			if !a.Counted {
				row.Prompt += " (estimated)"
			}
			if a.PrefillMs > 0 {
				row.Prefill = fmt.Sprintf("%.1f s, %.0f tok/s", float64(a.PrefillMs)/1000, a.PrefillTPS)
			}
			row.Reason = a.Reason
		} else if r.LastDrop != "" {
			row.Reason = "last try: " + r.LastDrop
		}
		switch {
		case r.FinalFail():
			c.Failing++
		case !r.Final():
			c.Pending++
		}
		c.Rows = append(c.Rows, row)
	}
	sort.Slice(c.Rows, func(i, j int) bool {
		a, b := c.Rows[i], c.Rows[j]
		if rank[a.Result] != rank[b.Result] {
			return rank[a.Result] < rank[b.Result]
		}
		return a.Key < b.Key
	})
	return c
}

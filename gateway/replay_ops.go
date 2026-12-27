// The replay checks on the operations page and for tools (replay.go): what they cost and what they find.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/aisathome/aisathome/node/modelcheck"
)

// opsReplay is the replay checks' card.
type opsReplay struct {
	Mode, Source, Since, Limits string
	Models                      []opsReplayModel
	Rows                        []opsMCRow
	Failing                     int
}

// opsReplayModel is one model's numbers.
type opsReplayModel struct {
	Model                                          string
	Kept, Sent, Compared, NoRef, Unanswered, Skips int
	Positions, Flips, FailedGroups                 int
	KL, KLMax, Reference, Credit                   string
}

// ReplayKLQuantile is the quantile q of a model's per-replay KL from its histogram: the upper edge of the
// bucket it falls in ("> last edge" above them all), "–" without replays.
func ReplayKLQuantile(s *ReplayStats, q float64) string {
	total := 0
	for _, n := range s.KL {
		total += n
	}
	if total == 0 {
		return "–"
	}
	want, seen := int(q*float64(total)+0.999999), 0
	for i, n := range s.KL {
		seen += n
		if seen >= want {
			if i < len(replayKLEdges) {
				return fmt.Sprintf("≤ %g", replayKLEdges[i])
			}
			break
		}
	}
	return fmt.Sprintf("> %g", replayKLEdges[len(replayKLEdges)-1])
}

// opsReplayCard builds the card: the mode, the numbers per model, the nodes (failing first).
func opsReplayCard(g *Gateway, connected map[string]bool, now time.Time) *opsReplay {
	if g.mc == nil || g.mc.replay == nil {
		return nil
	}
	rp := g.mc.replay
	st := rp.snapshot()
	th := st.Thresholds
	c := &opsReplay{Mode: "observe-only", Source: st.Source, Since: st.ObservingSince.UTC().Format("2006-01-02 15:04") + " UTC",
		Limits: fmt.Sprintf("KL %.4f per group of %d replays, %d confident flips over %d groups", th.MaxCheckKL, th.GroupSize, th.MaxFlips, mcWindow)}
	if rp.withholding() {
		c.Mode = "withholding"
	} else if st.Withhold {
		c.Mode = "observe-only (withholding from " + st.ObservingSince.Add(mcObserveFirst).UTC().Format("2006-01-02 15:04") + " UTC)"
	}
	models := make([]string, 0, len(st.Models))
	for m := range st.Models {
		models = append(models, m)
	}
	sort.Strings(models)
	for _, m := range models {
		s := st.Models[m]
		c.Models = append(c.Models, opsReplayModel{Model: m, Kept: s.Kept, Sent: s.Sent, Compared: s.Compared, NoRef: s.NoReference,
			Unanswered: s.Unanswered, Skips: s.Skipped + s.NoProbs, Positions: s.Positions, Flips: s.Flips, FailedGroups: s.FailedGroup,
			KL:    "median " + ReplayKLQuantile(s, 0.5) + ", 90% " + ReplayKLQuantile(s, 0.9) + ", 99% " + ReplayKLQuantile(s, 0.99),
			KLMax: fmt.Sprintf("%.4f", s.KLMax), Reference: (time.Duration(s.ReferenceMs) * time.Millisecond).Round(time.Second).String(),
			Credit: fmtCredit(s.Credit)})
	}
	rank := map[string]int{MCFail: 0, MCSuspect: 1, MCPass: 2, MCUnknown: 3}
	for _, s := range st.Nodes {
		res, worst, flips := s.Status(th)
		row := opsMCRow{Node: s.Node, Operator: s.Operator, Model: s.Model, Result: res,
			Checks: fmt.Sprintf("%d pass · %d fail · %d replays", s.Pass, s.Fail, s.Replays), Connected: connected[s.Node],
			Held: !s.HeldAt.IsZero(), Last: "–"}
		if len(s.Checks) > 0 {
			last := s.Checks[len(s.Checks)-1]
			row.WorstKL, row.Flips = fmt.Sprintf("%.4f", worst), fmt.Sprintf("%d", flips)
			row.Last = last.Verdict + ", " + ago(now.Sub(last.At))
			for _, k := range slices.Backward(s.Checks) {
				if k.Verdict != modelcheck.Pass {
					row.Reasons = strings.Join(k.Reasons, "; ")
					break
				}
			}
		}
		if res == MCFail {
			c.Failing++
		}
		c.Rows = append(c.Rows, row)
	}
	sort.Slice(c.Rows, func(i, j int) bool {
		a, b := c.Rows[i], c.Rows[j]
		if rank[a.Result] != rank[b.Result] {
			return rank[a.Result] < rank[b.Result]
		}
		return a.Node < b.Node
	})
	return c
}

// opsReplayTmpl is the card's template, after the model check's.
const opsReplayTmpl = `{{with .Replay}}<div class="card" id="replay-check"><div class="card-head"><h2>Replay checks</h2><span class="badge {{if eq .Mode "withholding"}}held{{else}}paused{{end}}" data-mode>{{.Mode}}</span></div>
<p class="mut small">Science answers replayed on a <strong data-source>{{.Source}}</strong> reference of the same model (greedy, 32 tokens) and compared with the probabilities the node sent; observing since {{.Since}}. Judged as the model check's probes: {{.Limits}}. <code>aisathome-gateway accounts replay-check [node]</code> lists them.</p>
{{if .Models}}<div class="table-wrap"><table><tr><th>Model</th><th class="num">Kept</th><th class="num">Sent</th><th class="num">Compared</th><th class="num">Positions</th><th>KL per replay</th><th class="num">Flips</th><th class="num">Failed groups</th><th class="num">No reference</th><th class="num">Reference time</th></tr>
{{range .Models}}<tr data-replay-model="{{.Model}}"><td data-label="Model">{{.Model}}</td><td data-label="Kept" class="num">{{.Kept}}{{if .Skips}} <span class="mut small">({{.Skips}} not)</span>{{end}}</td><td data-label="Sent" class="num" data-sent>{{.Sent}}</td>
<td data-label="Compared" class="num">{{.Compared}}{{if .Unanswered}} <span class="mut small">({{.Unanswered}} unanswered)</span>{{end}}</td><td data-label="Positions" class="num">{{.Positions}}</td>
<td data-label="KL per replay">{{.KL}}; largest {{.KLMax}}</td><td data-label="Flips" class="num">{{.Flips}}</td><td data-label="Failed groups" class="num">{{.FailedGroups}}</td>
<td data-label="No reference" class="num">{{.NoRef}}</td><td data-label="Reference time" class="num" data-reference-time>{{.Reference}}{{if ne .Credit "0"}} <span class="mut small" data-replay-credit>({{.Credit}} credit)</span>{{end}}</td></tr>{{end}}</table></div>{{end}}
{{if .Rows}}<div class="table-wrap"><table><tr><th>Node</th><th>Result</th><th>Groups</th><th class="num">Largest KL</th><th class="num">Flips</th><th>Last group</th></tr>
{{range .Rows}}<tr data-replay-node="{{.Node}}"><td data-label="Node"><code>{{.Node}}</code>{{if not .Connected}} <span class="badge offline">offline</span>{{end}}{{if .Held}} <span class="badge held">held</span>{{end}}<br><span class="mut small">{{.Operator}} · {{.Model}}</span></td>
<td data-label="Result"><span class="badge {{mcbadge .Result}}" data-result>{{.Result}}</span>{{with .Reasons}}<br><span class="mut small">{{.}}</span>{{end}}</td>
<td data-label="Groups">{{.Checks}}</td><td data-label="Largest KL" class="num">{{.WorstKL}}</td><td data-label="Flips" class="num">{{.Flips}}</td><td data-label="Last group">{{.Last}}</td></tr>{{end}}</table></div>
{{else}}<p class="mut">No node replayed yet.</p>{{end}}</div>{{end}}
`

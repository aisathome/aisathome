// Per-model settings for counting and credit (Config.Models): a factor per model on the credit an
// answer earns, and who counts its tokens. A model the block does not name is counted and credited
// as before: by the gateway's tokenizer when one is loaded, at factor 1.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"fmt"
	"math"
	"sort"
)

// Who counts a model's tokens (ModelSettings.Count, usageRecord.Counted).
const (
	CountGateway = "gateway" // the gateway's tokenizer (when one is loaded), the default
	CountNode    = "node"    // the node's reported counts, clamped as for budgets
)

// maxCreditFactor bounds a model's credit factor: a typo must not multiply anyone's credit tenfold.
const maxCreditFactor = 2.0

// ModelSettings are one model's counting and credit settings (Config.Models, by the model name nodes
// announce).
type ModelSettings struct {
	// CreditFactor multiplies the credit its answers earn (answers, pilots' answers and replays alike).
	// Absent: 1. Above 0 and at most 2.
	CreditFactor *float64 `json:"credit_factor,omitempty"`
	// Count is who counts its tokens: "gateway" (default: the gateway's tokenizer, if one is loaded) or
	// "node" (the node's reported counts, clamped as for budgets, also when a tokenizer is loaded: for a
	// model the tokenizer and chat template do not fit).
	Count string `json:"count,omitempty"`
}

// modelPolicy is a model's settings with the defaults filled in.
type modelPolicy struct {
	factor float64
	count  string
}

// modelPolicies are the models block's policies, by model name.
type modelPolicies map[string]modelPolicy

// newModelPolicies checks the models block and fills in its defaults.
func newModelPolicies(models map[string]ModelSettings) (modelPolicies, error) {
	names := make([]string, 0, len(models))
	for name := range models {
		names = append(names, name)
	}
	sort.Strings(names) // the first bad entry by name, so the error is the same every time
	out := make(modelPolicies, len(models))
	for _, name := range names {
		m := models[name]
		if name == "" {
			return nil, fmt.Errorf("models: a model needs a name")
		}
		p := modelPolicy{factor: 1, count: CountGateway}
		if f := m.CreditFactor; f != nil {
			if !(*f > 0 && *f <= maxCreditFactor) || math.IsNaN(*f) {
				return nil, fmt.Errorf("models.%s.credit_factor %v: above 0 and at most %v", name, *f, maxCreditFactor)
			}
			p.factor = *f
		}
		switch m.Count {
		case "", CountGateway:
		case CountNode:
			p.count = CountNode
		default:
			return nil, fmt.Errorf("models.%s.count %q: gateway or node", name, m.Count)
		}
		out[name] = p
	}
	return out, nil
}

// of is model's policy: the defaults for a model the models block does not name.
func (ps modelPolicies) of(model string) modelPolicy {
	if p, ok := ps[model]; ok {
		return p
	}
	return modelPolicy{factor: 1, count: CountGateway}
}

// gatewayCounts reports whether the gateway counts model's tokens itself: it has a tokenizer (tok) and
// the model is not counted by its nodes.
func (ps modelPolicies) gatewayCounts(tok *Tokenizer, model string) bool {
	return tok != nil && ps.of(model).count != CountNode
}

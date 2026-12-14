// Checks of what the task queue takes in (tasks.go): every field a client sends.
//
// SPDX-License-Identifier: Apache-2.0
package taskq

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"unicode/utf8"

	"github.com/aisathome/aisathome/gateway/internal/fieldcheck"
)

// Validate checks a result a worker reports.
func (r *TaskResult) Validate() error {
	errs := []error{fieldcheck.Text("result.outcome", r.Outcome, 200), fieldcheck.Num("result.model_min", r.ModelMin, 1e5),
		fieldcheck.Num("result.awake_min", r.AwakeMin, 1e5)}
	if r.Outcome == "" {
		errs = append(errs, errors.New("result.outcome: required"))
	}
	if r.Score != nil {
		if err := checkObject("result.score", r.Score, MaxTaskScore); err != nil {
			errs = append(errs, err)
		}
	}
	if r.Steps < 0 || r.Steps > 100000 || r.PromptTokens < 0 || r.PromptTokens > 1e12 || (r.CachedTokens != nil && (*r.CachedTokens < 0 || *r.CachedTokens > 1e12)) || r.CompletionTokens < 0 || r.CompletionTokens > 1e12 {
		errs = append(errs, errors.New("result: steps or tokens out of range"))
	}
	if r.RawRef != "" && (len(r.RawRef) > 512 || !fieldcheck.Printable(r.RawRef)) {
		errs = append(errs, errors.New("result.raw_ref: at most 512 printable bytes"))
	}
	return errors.Join(errs...)
}

// checkObject accepts a JSON object of at most max bytes.
func checkObject(field string, raw json.RawMessage, max int) error {
	if len(raw) > max {
		return fmt.Errorf("%s: at most %d bytes", field, max)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return fmt.Errorf("%s: must be a JSON object", field)
	}
	return nil
}

// canonicalJSON re-encodes a JSON value with sorted keys and no spaces (numbers kept as
// written), so that the same spec compares equal however a client formats it.
func canonicalJSON(raw json.RawMessage) (json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return json.Marshal(v)
}

// CheckKind accepts a kind or a role: lower-case letters, digits, '_' and '-', 1-32, a letter first.
func CheckKind(field, s string) error {
	if !KindRe.MatchString(s) {
		return fmt.Errorf("%s: 1-32 lower-case letters, digits, '_' or '-', a letter first", field)
	}
	return nil
}

// CheckClosedBy accepts what closed a task: a task's id, or "reuse:<by>".
func CheckClosedBy(s string) error {
	if !taskClosedByRe.MatchString(s) || fieldcheck.PublicSecret.MatchString(s) {
		return errors.New("closed_by: a task's id or reuse:<by>, 1-200 characters without spaces")
	}
	return nil
}

// CheckLabels accepts at most MaxTaskLabels public labels: a name of lower-case letters, digits and
// '_', and a value of 1-MaxTaskLabelValue printable bytes that holds nothing key-shaped and no
// e-mail address. Labels are public (GET /v1/tasks).
func CheckLabels(labels map[string]string) error {
	if len(labels) > MaxTaskLabels {
		return fmt.Errorf("labels: at most %d", MaxTaskLabels)
	}
	var errs []error
	for k, v := range labels {
		switch {
		case !LabelKeyRe.MatchString(k):
			errs = append(errs, fmt.Errorf("labels: name %q: 1-32 lower-case letters, digits or '_', a letter first", k))
		case v == "" || len(v) > MaxTaskLabelValue || !utf8.ValidString(v) || !fieldcheck.Printable(v):
			errs = append(errs, fmt.Errorf("labels.%s: 1-%d printable bytes", k, MaxTaskLabelValue))
		case fieldcheck.PublicSecret.MatchString(v) || fieldcheck.PublicEmail.MatchString(v):
			errs = append(errs, fmt.Errorf("labels.%s: looks like a key or an e-mail address; labels are public", k))
		}
	}
	return errors.Join(errs...)
}

// Validate checks a create request. kinds are the project's declared kinds: a task's kind is one of
// them or "other".
func (n *NewTask) Validate(kinds []string) error {
	errs := []error{fieldcheck.ID("id", n.ID), fieldcheck.ID("created_by", n.CreatedBy), fieldcheck.Text("title", n.Title, 200)}
	if err := CheckKind("kind", n.Kind); err != nil {
		errs = append(errs, err)
	} else if n.Kind != KindOther && !slices.Contains(kinds, n.Kind) {
		errs = append(errs, fmt.Errorf("kind: %q is not one of this project's kinds (other, or one its configuration declares)", n.Kind))
	}
	if n.Spec == nil {
		errs = append(errs, errors.New("spec: required (a JSON object)"))
	} else if err := checkObject("spec", n.Spec, MaxTaskSpec); err != nil {
		errs = append(errs, err)
	}
	if n.Order < -MaxTaskOrder || n.Order > MaxTaskOrder {
		errs = append(errs, fmt.Errorf("order: %d to %d (lower is claimed first)", -MaxTaskOrder, MaxTaskOrder))
	}
	if n.MaxTries < 0 || n.MaxTries > MaxMaxTries {
		errs = append(errs, fmt.Errorf("max_tries: 1 to %d (0: %d)", MaxMaxTries, DefaultMaxTries))
	}
	if n.Role != "" {
		if err := CheckKind("role", n.Role); err != nil {
			errs = append(errs, err)
		}
	}
	for _, f := range []struct{ field, ref string }{{"parent", n.Parent}, {"retry_of", n.RetryOf}, {"replaces", n.Replaces}} {
		if f.ref == "" {
			continue
		}
		if err := fieldcheck.ID(f.field, f.ref); err != nil {
			errs = append(errs, err)
		} else if f.ref == n.ID {
			errs = append(errs, fmt.Errorf("%s: not the task itself", f.field))
		}
	}
	if len(n.Needs) > MaxTaskNeeds {
		errs = append(errs, fmt.Errorf("needs: at most %d tasks", MaxTaskNeeds))
	} else {
		seen := map[string]bool{}
		for _, ref := range n.Needs {
			if err := fieldcheck.ID("needs", ref); err != nil {
				errs = append(errs, err)
			} else if ref == n.ID {
				errs = append(errs, errors.New("needs: not the task itself"))
			} else if seen[ref] {
				errs = append(errs, fmt.Errorf("needs: %s twice", ref))
			}
			seen[ref] = true
		}
	}
	if n.HoleID != "" && !taskHoleRe.MatchString(n.HoleID) {
		errs = append(errs, errors.New("hole_id: 1-64 lower-case letters, digits, '.', '_', ':' or '-'"))
	}
	if err := CheckLabels(n.Labels); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

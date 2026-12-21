// SPDX-License-Identifier: Apache-2.0
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/aisathome/aisathome/gateway"
	"github.com/aisathome/aisathome/gateway/internal/rulestats"
)

// parseRulesArgs reads `accounts rules`' arguments: [days] [-rates 150,200,250].
func parseRulesArgs(args []string) (days int, rates []float64, err error) {
	days, rates = 7, gateway.DefaultRulesRates
	for i := 0; i < len(args); i++ {
		a := args[i]
		name, value, hasValue := strings.Cut(strings.TrimLeft(a, "-"), "=")
		switch {
		case strings.HasPrefix(a, "-") && name == "rates":
			if !hasValue {
				if i+1 >= len(args) {
					return 0, nil, errors.New("rules: -rates needs a value, e.g. 150,200,250")
				}
				i++
				value = args[i]
			}
			if rates, err = gateway.ParseRulesRates(value); err != nil {
				return 0, nil, fmt.Errorf("rules: %w", err)
			}
		default:
			n, aerr := strconv.Atoi(a)
			switch {
			case aerr != nil:
				return 0, nil, fmt.Errorf("rules: unknown argument %q (rules [days] [-rates 150,200,250])", a)
			case n < 1 || n > rulestats.MaxDays:
				return 0, nil, fmt.Errorf("rules: days must be from 1 to %d", rulestats.MaxDays)
			}
			days = n
		}
	}
	return days, rates, nil
}

func accountsRules(c *accountsCall) error {
	days, rates, err := parseRulesArgs(c.a[1:])
	if err != nil {
		return err
	}
	f, err := os.Open(c.cfg.UsageLog)
	if err != nil {
		return err
	}
	defer f.Close()
	var mc *gateway.ModelCheckState
	if m := c.cfg.ModelCheck; m != nil && m.Enabled && c.cfg.StateDir != "" {
		if mc, err = gateway.ReadModelCheckState(c.cfg.StateDir); errors.Is(err, os.ErrNotExist) {
			mc = nil
		} else if err != nil {
			return err
		}
	}
	card, err := gateway.ReadRules(c.cfg, f, mc, days, rates, time.Now())
	if err != nil {
		return err
	}
	return printRules(c.out, card)
}

// printRules prints the card "Checks and rules" as text.
func printRules(out io.Writer, c *gateway.RulesCard) error {
	fmt.Fprintf(out, "Checks and rules, last %d days (since %s), answers that could earn credit. Observe records and counts; enforce voids the credit.\n",
		c.Days, c.SinceText())
	if c.Skipped > 0 {
		fmt.Fprintf(out, "%d usage log lines are not a record and were skipped: the numbers below leave them out.\n", c.Skipped)
	}
	fmt.Fprintln(out)
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "RULE\tMODE\tLIMITS\tANSWERS\tFLAGGED\tNODES\tACCOUNTS")
	for _, r := range c.Rules {
		mode := r.Mode
		if r.Note != "" {
			mode += " (" + r.Note + ")"
		}
		flagged := strconv.Itoa(r.Flagged.Answers)
		if n := r.RecordedNote(); n != "" {
			flagged += " (" + n + ")"
		}
		checked := strconv.Itoa(r.Checked)
		if r.Unknown {
			checked = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%d\t%d\n", r.Name, mode, r.Limits, checked, flagged, r.Flagged.Nodes, r.Flagged.Accounts)
	}
	m := c.Model
	if cv := m.Coverage; cv != nil {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%d of %d nodes checked\t%d failed checks\t-\t-\n", m.Name, m.Mode, m.Limits, cv.Checked, cv.Nodes, cv.Failed)
	} else {
		fmt.Fprintf(tw, "%s\t%s\t-\t-\t-\t-\t-\n", m.Name, m.Mode)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	fmt.Fprintln(out)
	for _, r := range c.Rules {
		fmt.Fprintf(out, "%s: %s\n  Catches: %s\n", r.Name, r.Description, r.Catches)
		if r.CheckedNote != "" {
			fmt.Fprintf(out, "  Answers: %s\n", r.CheckedNote)
		}
	}
	fmt.Fprintf(out, "%s: %s\n  Catches: %s\n", m.Name, m.Description, m.Catches)
	if m.Note != "" {
		fmt.Fprintf(out, "  Note: %s\n", m.Note)
	}
	fmt.Fprintln(out)

	rep := c.Report
	if rep.Checked == 0 {
		fmt.Fprintln(out, "Speed what-if: no answers in the window.")
	} else {
		fmt.Fprintf(out, "Speed what-if at the burst of %d tokens: %s answers fit inside it and can never fail.\n", c.SpeedBurst, c.InBurst())
		fmt.Fprintf(out, "The highest rate an answer needed: %s, 99th percentile %s.", c.MaxNeeded(), c.P99Needed())
		if rep.Approx {
			fmt.Fprint(out, " (Lower bounds: an hour had more answers than are kept.)")
		}
		fmt.Fprintln(out)
		tw = tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "RATE\tANSWERS THAT WOULD FAIL\tNODES\tACCOUNTS")
		for _, w := range rep.WhatIf {
			cur := ""
			if w.Current {
				cur = " (current)"
			}
			fmt.Fprintf(tw, "%g tok/s%s\t%d\t%d\t%d\n", w.Rate, cur, w.Answers, w.Nodes, w.Accounts)
		}
		if err := tw.Flush(); err != nil {
			return err
		}
	}
	if cv := m.Coverage; cv != nil {
		fmt.Fprintf(out, "\nModel check coverage: %d of %d nodes checked in the window (those that answered or were seen by the check)",
			cv.Checked, cv.Nodes)
		if n := c.NotChecked(); n != "" {
			fmt.Fprintf(out, "; never checked: %s", n)
		}
		judged := ""
		if cv.Errors > 0 {
			judged = fmt.Sprintf(", %d could not be judged", cv.Errors)
		}
		_, err := fmt.Fprintf(out, ".\nChecks in the window: %d passed, %d failed%s. Probe prompts never answered (all time, of these nodes): %d.\n",
			cv.Passed, cv.Failed, judged, cv.Unanswered)
		return err
	}
	return nil
}

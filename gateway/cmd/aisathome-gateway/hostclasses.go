// SPDX-License-Identifier: Apache-2.0
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/aisathome/aisathome/gateway"
	"github.com/aisathome/aisathome/gateway/internal/hostclass"
)

// hostClassArgs are `accounts host-classes`' arguments.
type hostClassArgs struct {
	days      int
	cells     bool   // by cell (kind, model, file, backend, OS) instead of by full class
	hosts     string // the operator's host file (hostclass.ReadHostFile), "" for none
	scienceDB string // the science database to read pilots from, "" for state_dir's
}

func parseHostClassArgs(args []string) (hostClassArgs, error) {
	h := hostClassArgs{days: 7}
	for i := 0; i < len(args); i++ {
		a := args[i]
		value := func() (string, error) {
			if i+1 >= len(args) || args[i+1] == "" {
				return "", fmt.Errorf("host-classes: %s needs a value", a)
			}
			i++
			return args[i], nil
		}
		var err error
		switch strings.TrimPrefix(a, "-") {
		case "cells", "-cells":
			h.cells = true
		case "hosts", "-hosts":
			h.hosts, err = value()
		case "science-db", "-science-db":
			h.scienceDB, err = value()
		default:
			n, aerr := strconv.Atoi(a)
			switch {
			case aerr != nil:
				return h, fmt.Errorf("host-classes: unknown argument %q", a)
			case n < 1:
				return h, errors.New("host-classes: days must be 1 or more")
			}
			h.days = n
		}
		if err != nil {
			return h, err
		}
	}
	return h, nil
}

// hostClasses prints `accounts host-classes [days] [-cells] [-hosts FILE] [-science-db FILE]`: the usage log's
// answers over the last days and the model check's results, by host class. It reads the state only: the
// science database is opened read-only, and nothing is written.
func hostClasses(out io.Writer, cfg *gateway.Config, args []string, now time.Time) error {
	h, err := parseHostClassArgs(args)
	if err != nil {
		return err
	}
	f, err := os.Open(cfg.UsageLog)
	if err != nil {
		return err
	}
	defer f.Close()
	window := hostclass.Window{From: now.Add(-time.Duration(h.days) * 24 * time.Hour), To: now}
	answers, err := gateway.ReadHostAnswers(f, window.From, window.To)
	if err != nil {
		return err
	}
	var results []hostclass.ModelCheck
	mcNote := "the model check's latest checks per node"
	if st, err := gateway.ReadModelCheckState(cfg.StateDir); err == nil {
		results = gateway.HostModelChecks(st)
	} else if errors.Is(err, os.ErrNotExist) {
		mcNote = "no model check results (model_check off, or none saved yet)"
	} else {
		return err
	}
	var hf *hostclass.HostFile
	if h.hosts != "" {
		hfile, err := os.Open(h.hosts)
		if err != nil {
			return err
		}
		hf, err = hostclass.ReadHostFile(hfile)
		hfile.Close()
		if err != nil {
			return err
		}
	}
	nodes := map[string]bool{}
	var ids []string
	for _, a := range answers {
		if !nodes[a.Node] {
			nodes[a.Node] = true
			ids = append(ids, a.Node)
		}
	}
	for _, m := range results {
		if !nodes[m.Node] {
			nodes[m.Node] = true
			ids = append(ids, m.Node)
		}
	}
	db := h.scienceDB
	if db == "" {
		db = filepath.Join(cfg.StateDir, gateway.ScienceDBFile)
	}
	pilotNote := ""
	reports, err := gateway.ReadPilotReports(db, ids)
	if err != nil {
		pilotNote = fmt.Sprintf("; pilots' hosts and versions unknown (%v)", err)
		reports = map[string]hostclass.Report{}
	} else {
		missing := 0
		for _, id := range ids {
			if _, ok := reports[id]; !ok && strings.HasPrefix(id, "p-") {
				missing++
			}
		}
		if missing > 0 { // e.g. a daily copy older than the log: each counts as a host of its own
			pilotNote = fmt.Sprintf("; %d pilots not in the science database (host and version unknown, each counted as a host)", missing)
		}
	}
	for _, id := range ids {
		r := reports[id]
		r.Node = id
		reports[id] = hf.Fill(r)
	}
	rows := hostclass.Aggregate(reports, answers, results, h.cells, window)

	by := "host class"
	if h.cells {
		by = "cell"
	}
	fmt.Fprintf(out, "Answer checks (last %d days, answers that could earn credit) and %s, by %s%s\n", h.days, mcNote, by, pilotNote)
	fmt.Fprintln(out, "Classes are reported, never checked: what nodes announced, their connector passed and the host file says"+
		hostFileNote(hf)+". For reading only: they choose no verifier, limit, route or credit.")
	fmt.Fprintf(out, "Ladder inputs, observe only (nothing enforces a rung): LARGEST is the largest account's share of the answers; "+
		"ESTABLISHED the accounts whose first answer in the span lies %d days or more back (n/a under %d days); "+
		"DUTY p50 the median over the accounts of the share of the span's hours with an answer; "+
		"LONG the answers to prompts over %d tokens; RUNG 1 ready at %d accounts with answers.\n",
		int(hostclass.EstablishedAge.Hours()/24), int(hostclass.EstablishedAge.Hours()/24)+1, hostclass.LongPromptTokens, hostclass.Rung1Accounts)
	fmt.Fprintln(out)
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	head := "KIND\tMODEL\tFILE\tBACKEND\tOS"
	if !h.cells {
		head += "\tVRAM\tGPU\tENGINE"
	}
	fmt.Fprintln(tw, head+"\tHOSTS\tNODES\tACCOUNTS\tANSWERS\tFAILED\tRULES\tMODEL CHECK pass/suspect/fail/unknown\tCHECKS\tKL max/median\tFLIPS\tTOK/S p50/p10/min (n)\tLARGEST\tESTABLISHED\tDUTY p50\tLONG\tRUNG 1")
	for _, r := range rows {
		cols := []string{r.Kind, r.Model, r.File, r.Backend, r.OS}
		if !h.cells {
			cols = append(cols, r.VRAM, r.GPU, r.Engine)
		}
		kl, tps := "-", "-"
		if r.KLN > 0 {
			kl = fmt.Sprintf("%.4f/%.4f", r.WorstKL, r.MedianKL)
		}
		if r.TPSN > 0 {
			tps = fmt.Sprintf("%.1f/%.1f/%.1f (%d)", r.TPS50, r.TPS10, r.TPSMin, r.TPSN)
		}
		cols = append(cols, strconv.Itoa(r.Hosts), strconv.Itoa(r.Nodes), strconv.Itoa(r.Accounts), strconv.Itoa(r.Answers),
			pctOf(r.Failed, r.Answers), dash(r.Rules()),
			fmt.Sprintf("%d/%d/%d/%d", r.MC["pass"], r.MC["suspect"], r.MC["fail"], r.MC["unknown"]),
			strconv.Itoa(r.MCChecks), kl, strconv.Itoa(r.Flips), tps)
		cols = append(cols, ladderCols(r)...)
		fmt.Fprintln(tw, strings.Join(cols, "\t"))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if len(rows) == 0 {
		if _, err := fmt.Fprintln(out, "(no answers and no model check results)"); err != nil {
			return err
		}
	}
	return nil
}

// ladderCols are r's ladder inputs as the CLI shows them: the largest account's share (never which one),
// the established accounts, the median duty cycle, the long prompts and whether rung 1 is ready.
func ladderCols(r hostclass.Row) []string {
	largest, est, duty, rung := "-", "n/a", "n/a", "no"
	if r.TopShare > 0 {
		largest = fmt.Sprintf("%.0f%%", 100*r.TopShare)
	}
	if r.EstablishedKnown {
		est = strconv.Itoa(r.Established)
	}
	if r.DutyKnown {
		duty = fmt.Sprintf("%.1f%%", 100*r.DutyMedian)
	}
	if r.Rung1 {
		rung = "ready"
	}
	return []string{largest, est, duty, pctOf(r.Long, r.Answers), rung}
}

func hostFileNote(hf *hostclass.HostFile) string {
	if hf == nil {
		return " (none given: OS, card and backend unknown)"
	}
	return fmt.Sprintf(" (%d nodes and hosts)", hf.Len())
}

// pctOf is n of all as "n (p%)", or "-" when all is 0.
func pctOf(n, all int) string {
	if all == 0 {
		return "-"
	}
	return fmt.Sprintf("%d (%.1f%%)", n, 100*float64(n)/float64(all))
}

// SPDX-License-Identifier: Apache-2.0
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"

	"github.com/aisathome/aisathome/node/setup"
)

// fetchModelDownload downloads one pinned file and checks its SHA-256 (setup.Download). A variable
// for tests.
var fetchModelDownload = setup.Download

// runFetchModel is `aisathome-node fetch-model -tier <name> -dir <dir>`: it downloads a tier's model
// file, and its draft model when the tier has one, into dir under their own names, resuming a partial
// download and checking each file's size and SHA-256 against tiers.json. It is how a developer gets
// the files of a family no installer sets up yet (engine.model_family); the engine's model and draft
// paths are then these files (engine.model; the draft is found beside the model).
func runFetchModel(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("fetch-model", flag.ContinueOnError)
	fs.SetOutput(stderr)
	tierName := fs.String("tier", "", "the tier whose files to fetch (tiers.json): "+allTierNames())
	dir := fs.String("dir", "", "the folder the files go into")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 || *tierName == "" || *dir == "" {
		fmt.Fprintln(stderr, "usage: aisathome-node fetch-model -tier <name> -dir <dir>")
		return 2
	}
	var tier setup.Tier
	found := false
	for _, t := range setup.AllTiers {
		if t.Name == *tierName {
			tier, found = t, true
		}
	}
	if !found {
		fmt.Fprintf(stderr, "fetch-model: no tier %q; tiers: %s\n", *tierName, allTierNames())
		return 2
	}
	if err := os.MkdirAll(*dir, 0o755); err != nil {
		fmt.Fprintln(stderr, "fetch-model:", err)
		return 1
	}
	files := []setup.Model{tier.Model}
	if tier.Draft != nil {
		files = append(files, tier.Draft.Model)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	for _, m := range files {
		dest := filepath.Join(*dir, m.File())
		fmt.Fprintf(stdout, "%s (%d bytes, sha256 %s)\n", m.URL, m.Size, m.SHA256)
		if err := fetchModelDownload(ctx, m, dest, setup.DownloadOptions{}); err != nil {
			fmt.Fprintf(stderr, "fetch-model: %s: %v\n", m.File(), err)
			return 1
		}
		fmt.Fprintf(stdout, "  checked: %s\n", dest)
	}
	fmt.Fprintf(stdout, "The %s tier (family %s) serves as %s; set engine.model to %s\n",
		tier.Name, tier.Family, tier.Alias, filepath.Join(*dir, tier.Model.File()))
	return 0
}

// allTierNames is every family's tier names, for messages.
func allTierNames() string {
	var names []string
	for _, t := range setup.AllTiers {
		names = append(names, t.Name)
	}
	return strings.Join(names, ", ")
}

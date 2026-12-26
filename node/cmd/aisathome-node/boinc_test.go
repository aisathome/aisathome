//go:build !windows

// SPDX-License-Identifier: Apache-2.0
package main

import (
	"archive/tar"
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/ulikunitz/xz"
)

// BOINC's stock wrapper, as far as the pilot's tests need it (samples/wrapper/wrapper.cpp at
// tag wrapper/26019, the same file at server_release/1.6/1.6.3).

// jobTask is boinc/job.xml's one task.
type jobTask struct {
	Application string    `xml:"task>application"`
	CommandLine string    `xml:"task>command_line"`
	Setenv      []string  `xml:"task>setenv"`
	AppendArgs  *struct{} `xml:"task>append_cmdline_args"`
}

// The job files: job.xml for the production apps, job-staging.xml for the staging ones. Each
// names its gateway; the work unit never does.
const (
	prodJob, stagingJob         = "job.xml", "job-staging.xml"
	prodGateway, stagingGateway = "wss://api.aisathome.org/v1/node/connect", "wss://api.staging.aisathome.org/v1/node/connect"
)

func readJob(t *testing.T, name string) jobTask {
	t.Helper()
	var j jobTask
	if err := xml.Unmarshal([]byte(readFile(t, filepath.Join("..", "..", "..", "boinc", name))), &j); err != nil {
		t.Fatalf("boinc/%s: %v", name, err)
	}
	return j
}

// jobGateway is the --gateway of job's command line, or "".
func jobGateway(j jobTask) string {
	f := strings.Fields(j.CommandLine)
	for i := 0; i+1 < len(f); i++ {
		if f[i] == "--gateway" {
			return f[i+1]
		}
	}
	return ""
}

// wuCommandLine is the work unit's command line as boinc/docs/files.md documents it, for tier ("" for
// a bridge without tiers).
func wuCommandLine(t *testing.T, tier string) string {
	t.Helper()
	m := regexp.MustCompile("A work unit's command line is `([^`]+)`, and from a bridge with tiers `([^`]+)`").
		FindStringSubmatch(readFile(t, filepath.Join("..", "..", "..", "boinc", "docs", "files.md")))
	if m == nil {
		t.Fatal("boinc/docs/files.md does not give the work unit's command line")
	}
	if tier == "" {
		return m[1]
	}
	return strings.ReplaceAll(m[2], "<tier>", tier)
}

// wrapperChildArgs parses the wrapper's own command line (the work unit's) as main() does: the
// options it knows, everything after --passthrough_child for the task, and anything else refused
// ("Unrecognized option", then exit).
func wrapperChildArgs(argv []string) ([]string, error) {
	var child []string
	pass := false
	for j := 0; j < len(argv); j++ {
		switch a := argv[j]; {
		case pass:
			child = append(child, a)
		case a == "--nthreads" || a == "--device" || a == "--trickle":
			j++
		case a == "--sporadic" || a == "--use_tstp" || a == "--version" || a == "-v":
		case a == "--passthrough_child":
			pass = true
		default:
			return nil, fmt.Errorf("Unrecognized option %s", a)
		}
	}
	return child, nil
}

// taskCommand builds the task from job.xml as the wrapper does, with gateway in place of job.xml's
// own (a test's gateway stands in for a job file of its own, as job-staging.xml is): $PROJECT_DIR and
// $GPU_DEVICE_NUM substituted in the command line and the <setenv> entries, the pass-through
// arguments appended (<append_cmdline_args/>), each boinc_resolve(name) replaced by
// resolve(name). It returns the command line the wrapper prints to stderr ("wrapper: running
// ..."), which BOINC shows on the public result page; the task's arguments; and its environment,
// which on Linux is only the <setenv> entries (execve with them alone).
func taskCommand(t *testing.T, child []string, gateway, projectDir string, resolve func(string) string) (logged string, args, env []string) {
	t.Helper()
	j := readJob(t, prodJob)
	if j.Application != "aisathome-node" {
		t.Fatalf("job.xml runs %q", j.Application)
	}
	sub := strings.NewReplacer("$PROJECT_DIR", projectDir, "$GPU_DEVICE_NUM", "0", "--gateway "+jobGateway(j)+" ", "--gateway "+gateway+" ")
	line := sub.Replace(j.CommandLine)
	for _, e := range j.Setenv {
		env = append(env, sub.Replace(e))
	}
	if j.AppendArgs != nil {
		for _, a := range child {
			line += " " + a
		}
	}
	re := regexp.MustCompile(`boinc_resolve\(([^)]*)\)`)
	line = re.ReplaceAllStringFunc(line, func(m string) string { return resolve(re.FindStringSubmatch(m)[1]) })
	return line, strings.Fields(line), env
}

// boincResolve is boinc_resolve_filename in a slot folder: a file whose first line is
// <soft_link>path</soft_link> stands for path; any other name stands for itself.
func boincResolve(slot, name string) string {
	b, err := os.ReadFile(filepath.Join(slot, name))
	if err != nil {
		return name
	}
	line, _, _ := strings.Cut(string(b), "\n")
	if p, ok := strings.CutPrefix(line, "<soft_link>"); ok {
		if p, ok = strings.CutSuffix(p, "</soft_link>"); ok {
			return p
		}
	}
	return name
}

// writeBundle writes a node bundle (.tar.xz) whose bin/llama-server is script, and whose lib/ holds
// files (name to content), executable.
func writeBundle(t *testing.T, path, script string, files map[string][]byte) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	xw, err := xz.NewWriter(f)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(xw)
	dir := "aisathome-node-bundle-linux-amd64/"
	for _, h := range []*tar.Header{
		{Name: dir, Typeflag: tar.TypeDir, Mode: 0o755},
		{Name: dir + "bin/llama-server", Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(script))},
		{Name: dir + "lib/libggml-cuda.so.0", Typeflag: tar.TypeSymlink, Linkname: "libggml-cuda.so"},
	} {
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			tw.Write([]byte(script))
		}
	}
	for name, b := range files {
		if err := tw.WriteHeader(&tar.Header{Name: dir + "lib/" + name, Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(b))}); err != nil {
			t.Fatal(err)
		}
		tw.Write(b)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := xw.Close(); err != nil {
		t.Fatal(err)
	}
}

// The work unit's command line as documented gets past the wrapper's own option parsing, and
// job.xml never has the wrapper resolve (and so print) the credential's physical name. The
// task's environment has PATH (the wrapper passes no other variable). The gateway is the job
// file's, before the mark; the staging job file differs from job.xml only in its gateway.
func TestJobFile(t *testing.T) {
	for tier, want := range map[string]string{"": "", "big": "--tier big"} {
		child, err := wrapperChildArgs(strings.Fields(wuCommandLine(t, tier)))
		if err != nil {
			t.Fatalf("the wrapper refuses the documented work-unit command line: %v", err)
		}
		if strings.Join(child, " ") != want {
			t.Errorf("tier %q: the task gets %q, want %q", tier, child, want)
		}
	}
	for name, gateway := range map[string]string{prodJob: prodGateway, stagingJob: stagingGateway} {
		j := readJob(t, name)
		if j.AppendArgs == nil {
			t.Errorf("%s has no <append_cmdline_args/>: the task would not get --tier or the volunteer's --cache-ram", name)
		}
		// The work unit's arguments come after the mark, so the pilot takes only workUnitFlags from them.
		f := strings.Fields(j.CommandLine)
		if len(f) == 0 || f[len(f)-1] != workUnitMark {
			t.Errorf("%s's command line does not end with %s: a work unit could set any option", name, workUnitMark)
		}
		if got := jobGateway(j); got != gateway || strings.Count(j.CommandLine, "--gateway") != 1 {
			t.Errorf("%s: gateway %q, want %q once", name, got, gateway)
		}
		if !strings.Contains(j.CommandLine, " --project-dir $PROJECT_DIR ") {
			t.Errorf("%s: no --project-dir $PROJECT_DIR: the pilot would refuse the credential's soft link", name)
		}
		if strings.Contains(j.CommandLine, "boinc_resolve(credential)") {
			t.Errorf("%s resolves the credential: the wrapper prints its physical name on the result page", name)
		}
		path := false
		for _, e := range j.Setenv {
			path = path || strings.HasPrefix(e, "PATH=/")
		}
		if !path {
			t.Errorf("%s sets no PATH: the task's environment is only <setenv>", name)
		}
	}
	prod := readFile(t, filepath.Join("..", "..", "..", "boinc", prodJob))
	if staging := readFile(t, filepath.Join("..", "..", "..", "boinc", stagingJob)); strings.ReplaceAll(prod, prodGateway, stagingGateway) != staging {
		t.Errorf("%s is not %s with the staging gateway", stagingJob, prodJob)
	}
}

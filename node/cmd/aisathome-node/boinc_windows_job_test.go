// SPDX-License-Identifier: Apache-2.0
package main

import (
	"encoding/xml"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The Windows job files (boinc/job-windows.xml, job-windows-staging.xml), for the windows_x86_64
// app versions. BOINC's Windows wrapper builds the task's command line as one string, with the
// macros put in as they are, and hands it to CreateProcess; the pilot (a Go program) splits it by
// Windows' rules. Its environment block is the <setenv> entries alone (set_up_env_vars).

// winJob is a Windows job file's one task.
type winJob struct {
	Application string    `xml:"task>application"`
	CommandLine string    `xml:"task>command_line"`
	Setenv      []string  `xml:"task>setenv"`
	AppendArgs  *struct{} `xml:"task>append_cmdline_args"`
	Checkpoint  string    `xml:"task>checkpoint_filename"`
	Fraction    string    `xml:"task>fraction_done_filename"`
	MultiProc   *struct{} `xml:"task>multi_process"`
	TimeLimit   string    `xml:"task>time_limit"`
}

func readWinJob(t *testing.T, name string) (winJob, string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "boinc", name))
	if err != nil {
		t.Fatal(err)
	}
	var j winJob
	if err := xml.Unmarshal(b, &j); err != nil {
		t.Fatalf("boinc/%s: %v", name, err)
	}
	return j, string(b)
}

// splitWindows splits a command line as the Microsoft C runtime and Go's os.Args on Windows do:
// spaces and tabs separate arguments outside double quotes; 2n backslashes before a quote are n
// backslashes and the quote toggles quoting; 2n+1 are n and a literal quote; other backslashes are
// themselves.
func splitWindows(s string) []string {
	var args []string
	var cur strings.Builder
	inArg, quoted := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\':
			n := 0
			for i < len(s) && s[i] == '\\' {
				n++
				i++
			}
			if i < len(s) && s[i] == '"' {
				cur.WriteString(strings.Repeat(`\`, n/2))
				if n%2 == 1 {
					cur.WriteByte('"')
				} else {
					quoted = !quoted
				}
			} else {
				cur.WriteString(strings.Repeat(`\`, n))
				i--
			}
			inArg = true
		case c == '"':
			quoted, inArg = !quoted, true
		case (c == ' ' || c == '\t') && !quoted:
			if inArg {
				args = append(args, cur.String())
				cur.Reset()
				inArg = false
			}
		default:
			cur.WriteByte(c)
			inArg = true
		}
	}
	if inArg {
		args = append(args, cur.String())
	}
	return args
}

// The Windows job files are job.xml's for Windows: the same task, flags and values, with the
// project folder quoted (a BOINC data folder may have spaces) and joined with a backslash, and no
// PATH (Windows finds llama-server's DLLs beside it, and the pilot completes SystemRoot itself).
// Each names its own gateway, and the staging one differs only there.
func TestWindowsJobFiles(t *testing.T) {
	linux, _ := readWinJob(t, "job.xml")
	const pd = `D:\BOINC Data\projects\aisathome.org_aisathome`
	for name, gateway := range map[string]string{"job-windows.xml": "wss://api.aisathome.org/v1/node/connect",
		"job-windows-staging.xml": "wss://api.staging.aisathome.org/v1/node/connect"} {
		j, _ := readWinJob(t, name)
		if j.Application != linux.Application || j.AppendArgs == nil || j.MultiProc == nil ||
			j.Checkpoint != linux.Checkpoint || j.Fraction != linux.Fraction || j.TimeLimit != linux.TimeLimit {
			t.Errorf("%s: task %+v differs from job.xml's %+v", name, j, linux)
		}
		if !slices.Equal(j.Setenv, []string{"CUDA_VISIBLE_DEVICES=$GPU_DEVICE_NUM"}) {
			t.Errorf("%s: setenv %q", name, j.Setenv)
		}
		if strings.Contains(j.CommandLine, "boinc_resolve(credential)") {
			t.Errorf("%s resolves the credential: the wrapper prints its physical name on the result page", name)
		}
		args := splitWindows(strings.ReplaceAll(j.CommandLine, "$PROJECT_DIR", pd))
		if args[len(args)-1] != workUnitMark {
			t.Errorf("%s does not end with %s", name, workUnitMark)
		}
		got := map[string]string{}
		for i := 1; i+1 < len(args); i += 2 {
			got[args[i]] = args[i+1]
		}
		if got["--gateway"] != gateway || strings.Count(j.CommandLine, "--gateway") != 1 {
			t.Errorf("%s: gateway %q, want %q once", name, got["--gateway"], gateway)
		}
		if got["--project-dir"] != pd || got["--engine-dir"] != pd+`\engine` {
			t.Errorf("%s: with a project folder with a space: project %q, engine %q", name, got["--project-dir"], got["--engine-dir"])
		}
		// Every flag of job.xml, in order, with the same value but the gateway and the folders.
		lf := strings.Fields(strings.ReplaceAll(linux.CommandLine, "$PROJECT_DIR", "/p"))
		wf := splitWindows(strings.ReplaceAll(j.CommandLine, "$PROJECT_DIR", `\p`))
		if len(lf) != len(wf) {
			t.Fatalf("%s: %d arguments, job.xml %d", name, len(wf), len(lf))
		}
		for i := range lf {
			l, w := lf[i], wf[i]
			if i > 0 && (lf[i-1] == "--gateway" || lf[i-1] == "--project-dir" || lf[i-1] == "--engine-dir") {
				continue
			}
			if l != w {
				t.Errorf("%s: argument %d is %q, job.xml's %q", name, i, w, l)
			}
		}
	}
	_, prod := readWinJob(t, "job-windows.xml")
	if _, staging := readWinJob(t, "job-windows-staging.xml"); strings.ReplaceAll(prod,
		"wss://api.aisathome.org/", "wss://api.staging.aisathome.org/") != staging {
		t.Error("job-windows-staging.xml is not job-windows.xml with the staging gateway")
	}
}

func TestSplitWindows(t *testing.T) {
	for in, want := range map[string][]string{
		`a "b c" d`:          {"a", "b c", "d"},
		`--x "C:\a b\c"`:     {"--x", `C:\a b\c`},
		`"C:\a b\c\engine"`:  {`C:\a b\c\engine`},
		`a\\"b c" d`:         {`a\b c`, "d"},
		`a\"b`:               {`a"b`},
		`  lead   trail  `:   {"lead", "trail"},
		`"C:\p"\engine`:      {`C:\p\engine`},
		`x ..\..\projects\y`: {"x", `..\..\projects\y`},
	} {
		if got := splitWindows(in); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
}

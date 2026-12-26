// SPDX-License-Identifier: Apache-2.0
package main

import (
	"encoding/json"
	"fmt"
	"github.com/aisathome/aisathome/internal/testkit"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// BOINC's real Windows wrapper (boinc/wrapper/fetch-windows.sh; CI sets AISATHOME_BOINC_WRAPPER to
// the pinned file) running boinc/job-windows.xml in a BOINC-like layout, without a client: a data
// folder with a space in its name, the project folder holding the files, a slot folder with BOINC's
// soft-link files and an init_data.xml naming the project folder (absolute, as the client writes
// it), the GPU and the app version's files (no account key: the wrapper finds no client and runs
// standalone). A probe (testdata/wrapperprobe) stands in for the
// pilot and records what it got.

// wrapperLayout makes <data>/projects/x and <data>/slots/0 under a folder with a space, the probe
// as the project's aisathome-node, and job (a job file's content) as the slot's job.xml. It returns
// the slot and the project folder.
func wrapperLayout(t *testing.T, job string) (slot, project string) {
	t.Helper()
	data := filepath.Join(t.TempDir(), "BOINC Data")
	project = filepath.Join(data, "projects", "x")
	slot = filepath.Join(data, "slots", "0")
	for _, d := range []string{project, slot} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	build := exec.Command("go", "build", "-o", filepath.Join(project, "aisathome-node_test.exe"), "./testdata/wrapperprobe")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("building the probe: %v\n%s", err, out)
	}
	files := map[string]string{
		filepath.Join(slot, "job.xml"): job,
		filepath.Join(slot, "init_data.xml"): fmt.Sprintf("<app_init_data>\n<project_dir>%s</project_dir>\n<gpu_device_num>0</gpu_device_num>\n"+
			"<app_file>wrapper_test.exe</app_file>\n<app_file>aisathome-node_test.exe</app_file>\n<app_file>job_test.xml</app_file>\n"+
			"<app_file>aisathome-node-bundle-windows-amd64_abc.tar.xz</app_file>\n</app_init_data>\n", project),
	}
	// The slot's soft links, as the client writes them (make_soft_link), and the files they name.
	for logical, physical := range map[string]string{"aisathome-node": "aisathome-node_test.exe", "model.gguf": "model_abc",
		"engine.tar.xz": "aisathome-node-bundle-windows-amd64_abc.tar.xz", "summary.json": "p-0123456789ab_0_r1_0", "credential": "cred_abc"} {
		files[filepath.Join(slot, logical)] = "<soft_link>../../projects/x/" + physical + "</soft_link>\n"
		if p := filepath.Join(project, physical); !strings.HasSuffix(physical, ".exe") {
			files[p] = "x"
		}
	}
	for p, b := range files {
		if err := os.WriteFile(p, []byte(b), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return slot, project
}

// runWrapper runs the wrapper in slot with the work unit's arguments, as the client would; it returns how
// long it ran, its output and its exit code.
func runWrapper(t *testing.T, wrapper, slot string, timeout time.Duration, args ...string) (time.Duration, string, int) {
	t.Helper()
	c := exec.Command(wrapper, args...)
	c.Dir = slot
	start := time.Now()
	done := make(chan []byte, 1)
	go func() {
		out, _ := c.CombinedOutput()
		done <- out
	}()
	select {
	case out := <-done:
		return time.Since(start), string(out), c.ProcessState.ExitCode()
	case <-testkit.After(timeout):
		c.Process.Kill()
		t.Fatalf("the wrapper did not end within %s", timeout)
	}
	return 0, "", 0
}

func TestWindowsWrapper(t *testing.T) {
	wrapper := os.Getenv("AISATHOME_BOINC_WRAPPER")
	if wrapper == "" {
		t.Skip("AISATHOME_BOINC_WRAPPER not set (CI fetches BOINC's pinned Windows wrapper)")
	}
	job, err := os.ReadFile(filepath.Join("..", "..", "..", "boinc", "job-windows.xml"))
	if err != nil {
		t.Fatal(err)
	}

	// job-windows.xml as the wrapper runs it: the probe gets job.xml's arguments with BOINC's
	// resolved paths (relative: no absolute path on the public result page; the model's folder,
	// which --project-dir-of-model takes, is the project folder, though the data folder's name has
	// a space), and the work unit's after the mark; its environment is the <setenv> entries alone,
	// and after PrepareEnv it can use the network.
	t.Run("job-windows.xml", func(t *testing.T) {
		slot, project := wrapperLayout(t, string(job))
		took, out, _ := runWrapper(t, wrapper, slot, 2*time.Minute, "--passthrough_child", "--tier", "big")
		t.Logf("wrapper (%s):\n%s", took, out)
		b, err := os.ReadFile(filepath.Join(slot, "probe.json"))
		if err != nil {
			t.Fatalf("the probe did not run: %v", err)
		}
		var p struct {
			Args    []string `json:"args"`
			Env     []string `json:"env"`
			EnvSet  []string `json:"env_set"`
			Network string   `json:"network"`
		}
		if err := json.Unmarshal(b, &p); err != nil {
			t.Fatal(err)
		}
		t.Logf("probe: %+v", p)
		if len(p.Args) < 4 {
			t.Fatalf("arguments %q", p.Args)
		}
		got := flagValues(p.Args[:len(p.Args)-3])
		want := map[string]string{
			"--gateway": "wss://api.aisathome.org/v1/node/connect", "--project-dir-of-model": "",
			"--model":           `..\..\projects\x\model_abc`,
			"--engine-archive":  `..\..\projects\x\aisathome-node-bundle-windows-amd64_abc.tar.xz`,
			"--credential-file": "credential", "--tier": "auto",
		}
		if d := filepath.Dir(filepath.Join(slot, got["--model"])); d != project {
			t.Errorf("the model's folder %s, want the project folder %s", d, project)
		}
		// What BOINC shows on the public result page: the wrapper's output and the slot's stderr.txt.
		errTxt, _ := os.ReadFile(filepath.Join(slot, "stderr.txt"))
		public := out + string(errTxt)
		if strings.Contains(public, filepath.Dir(filepath.Dir(project))) {
			t.Error("the public output names the data folder")
		}
		for k, v := range want {
			if got[k] != v {
				t.Errorf("%s %q, want %q", k, got[k], v)
			}
		}
		if len(p.Args) < 3 || p.Args[0] != "pilot" || !slices.Equal(p.Args[len(p.Args)-3:], []string{workUnitMark, "--tier", "big"}) {
			t.Errorf("arguments %q: want pilot ... %s --tier big", p.Args, workUnitMark)
		}
		if !slices.Equal(p.Env, []string{"CUDA_VISIBLE_DEVICES=0"}) {
			t.Errorf("environment %q, want only CUDA_VISIBLE_DEVICES=0", p.Env)
		}
		if p.Network != "ok" {
			t.Errorf("network after PrepareEnv: %s", p.Network)
		}
		if strings.Contains(public, "cred_abc") {
			t.Error("the wrapper printed the credential's physical name")
		}
	})

	// The wrapper ends a task with TerminateProcess: at its time limit the task gets no console
	// event or signal (on Linux it gets SIGTERM and 10 s), which is why the pilot on Windows cannot
	// drain (boinc/docs/windows.md).
	t.Run("time limit", func(t *testing.T) {
		slot, _ := wrapperLayout(t, `<job_desc><task><application>aisathome-node</application>`+
			`<command_line>sleep</command_line><time_limit>3</time_limit></task></job_desc>`)
		took, out, _ := runWrapper(t, wrapper, slot, 45*time.Second)
		t.Logf("wrapper (%s):\n%s", took, out)
		b, _ := os.ReadFile(filepath.Join(slot, "probe.json"))
		if string(b) != `"sleeping"` {
			t.Errorf("probe.json %q: want \"sleeping\" (no interrupt reached the task)", b)
		}
		if took > 30*time.Second {
			t.Errorf("the wrapper took %s to end the task", took)
		}
		// It was the time limit that ended it, not the probe ending on its own.
		errTxt, _ := os.ReadFile(filepath.Join(slot, "stderr.txt"))
		if !strings.Contains(out+string(errTxt), "reached time limit") {
			t.Errorf("the wrapper did not report the time limit:\n%s\n%s", out, errTxt)
		}
	})
	// A slow pilot postpones its task (node/pilot, postpone.go): it ends the wrapper with code 0 before it
	// exits, so the wrapper writes no finish file and its checkpoint says its task is not done, and the
	// client, which looks for the finish file first, takes the postponement. Started again after the delay
	// (the client removes the postponement first), the wrapper runs the pilot again, and then finishes.
	t.Run("postpone", func(t *testing.T) {
		slot, project := wrapperLayout(t, `<job_desc><task><application>aisathome-node</application>`+
			`<command_line>postpone</command_line></task></job_desc>`)
		// As the client runs it: from the project folder, beside the pilot (the probe), which ends only
		// a wrapper there.
		b, err := os.ReadFile(wrapper)
		if err != nil {
			t.Fatal(err)
		}
		wrapper := filepath.Join(project, "wrapper_test.exe")
		if err := os.WriteFile(wrapper, b, 0o755); err != nil {
			t.Fatal(err)
		}
		probe := func() string {
			b, _ := os.ReadFile(filepath.Join(slot, "probe.json"))
			return string(b)
		}
		exists := func(name string) bool {
			_, err := os.Stat(filepath.Join(slot, name))
			return err == nil
		}
		took, out, code := runWrapper(t, wrapper, slot, time.Minute)
		t.Logf("wrapper (%s, code %d):\n%s", took, code, out)
		cp, _ := os.ReadFile(filepath.Join(slot, "wrapper_checkpoint.txt"))
		if p := probe(); p != `"ended"` || code != 0 || exists("boinc_finish_called") || !exists("boinc_temporary_exit") || !strings.HasPrefix(string(cp), "0 ") {
			t.Fatalf("probe %s, code %d, finish file %v, postponement %v, checkpoint %q: want \"ended\", 0, none, there, 0 tasks done",
				p, code, exists("boinc_finish_called"), exists("boinc_temporary_exit"), cp)
		}
		os.Remove(filepath.Join(slot, "boinc_temporary_exit"))
		took, out, code = runWrapper(t, wrapper, slot, time.Minute)
		t.Logf("wrapper again (%s, code %d):\n%s", took, code, out)
		if p := probe(); p != `"ran again"` || code != 0 || !exists("boinc_finish_called") {
			t.Errorf("probe %s, code %d, finish file %v: want \"ran again\", 0, there", p, code, exists("boinc_finish_called"))
		}
	})
}

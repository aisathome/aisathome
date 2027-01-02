//go:build !windows

// The drift guard: install.sh (the Linux installer, bash) and the Go tier table (tiers.json, which
// the node embeds) must agree. The test cuts install.sh's tier_* functions out of the script, runs
// them in bash and compares every answer with Tiers, so a tier change in one fails CI until the
// other follows. It also
// checks the speed test's numbers and prompt. Linux only: it runs the Linux installer's bash.
//
// SPDX-License-Identifier: Apache-2.0
package setup

import (
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const installSh = "../packaging/linux/install.sh"

// shellFunc is the definition of the function name in script: a one-line "name() { ...; }" or
// from "name() {" to the next line that is just "}".
func shellFunc(t *testing.T, script, name string) string {
	t.Helper()
	lines := strings.Split(script, "\n")
	for i, l := range lines {
		if !strings.HasPrefix(l, name+"() {") {
			continue
		}
		if strings.HasSuffix(strings.TrimSpace(l), "}") {
			return l
		}
		for j := i + 1; j < len(lines); j++ {
			if lines[j] == "}" {
				return strings.Join(lines[i:j+1], "\n")
			}
		}
	}
	t.Fatalf("install.sh has no function %s()", name)
	return ""
}

func TestInstallShDrift(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	b, err := os.ReadFile(installSh)
	if err != nil {
		t.Fatal(err)
	}
	script := string(b)

	// The tier names install.sh's --tier accepts must be the Go table's, every family's.
	m := regexp.MustCompile(`case "\$want_tier" in\s*\n\s*""\|([a-z|-]+)\)`).FindStringSubmatch(script)
	if m == nil {
		t.Fatal(`install.sh: cannot find the --tier names (case "$want_tier" in ""|...)`)
	}
	shNames := strings.Split(m[1], "|")
	var goNames []string
	for _, tr := range AllTiers {
		goNames = append(goNames, tr.Name)
	}
	slices.Sort(shNames)
	slices.Sort(goNames)
	if !slices.Equal(shNames, goNames) {
		t.Errorf("tier names: install.sh %v, Go %v", shNames, goNames)
	}

	var defs []string
	for _, f := range []string{"tier_ctx", "tier_kv", "tier_min_free", "tier_alias", "tier_model", "tier_text", "tier_for_total",
		"tier_family", "tier_draft", "family_min_build"} {
		defs = append(defs, shellFunc(t, script, f))
	}
	// The family names install.sh's --family accepts must be the Go table's.
	fm := regexp.MustCompile(`case "\$want_family" in\s*\n\s*""\|([a-z|]+)\)`).FindStringSubmatch(script)
	if fm == nil {
		t.Fatal(`install.sh: cannot find the --family names (case "$want_family" in ""|...)`)
	}
	shFams := strings.Split(fm[1], "|")
	var goFams []string
	for _, f := range familyNames {
		goFams = append(goFams, string(f))
	}
	slices.Sort(shFams)
	slices.Sort(goFams)
	if !slices.Equal(shFams, goFams) {
		t.Errorf("family names: install.sh %v, Go %v", shFams, goFams)
	}
	// Card sizes: every Go boundary and one below it, then a sweep, so a moved threshold or a
	// new tier in install.sh shows.
	totals := []int{0}
	for _, tr := range AllTiers {
		totals = append(totals, tr.MinTotalMiB-1, tr.MinTotalMiB, tr.MinTotalMiB+1)
	}
	for mib := 0; mib <= 131072; mib += 128 {
		totals = append(totals, mib)
	}
	var sb strings.Builder
	sb.WriteString("set -eu\n" + strings.Join(defs, "\n") + "\n")
	for _, n := range goNames {
		fmt.Fprintf(&sb, "printf 'tier %%s|%%s|%%s|%%s|%%s|%%s|%%s|%%s|%%s\\n' %[1]s \"$(tier_ctx %[1]s)\" \"$(tier_kv %[1]s)\" \"$(tier_min_free %[1]s)\" \"$(tier_alias %[1]s)\" \"$(tier_model %[1]s)\" \"$(tier_text %[1]s)\" \"$(tier_family %[1]s)\" \"$(tier_draft %[1]s)\"\n", n)
	}
	for _, f := range goFams {
		fmt.Fprintf(&sb, "printf 'family %%s|%%s\\n' %[1]s \"$(family_min_build %[1]s)\"\n", f)
		for _, mib := range totals {
			fmt.Fprintf(&sb, "printf 'total %%s|%%s|%%s\\n' %[1]s %[2]d \"$(tier_for_total %[2]d %[1]s)\"\n", f, mib)
		}
	}
	// Without a family, tier_for_total is the default family's (qwen).
	for _, mib := range totals {
		fmt.Fprintf(&sb, "printf 'total |%%s|%%s\\n' %d \"$(tier_for_total %d)\"\n", mib, mib)
	}
	// On stdin: the checks of every family and card size are longer than one argument may be.
	cmd := exec.Command(bash, "-s")
	cmd.Stdin = strings.NewReader(sb.String())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("bash: %v\n%s", err, out)
	}

	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		kind, rest, _ := strings.Cut(line, " ")
		f := strings.Split(rest, "|")
		switch kind {
		case "tier":
			tr, _ := TierByNameAll(f[0])
			model := fmt.Sprintf("%s %s %d", tr.Model.URL, tr.Model.SHA256, tr.Model.Size)
			draft := ""
			if d := tr.Draft; d != nil {
				draft = fmt.Sprintf("%s %s %d %s %d", d.Model.URL, d.Model.SHA256, d.Model.Size, d.SpecType, d.DraftMax)
			}
			for _, c := range []struct{ what, sh, goVal string }{
				{"tier_family", f[7], string(tr.Family)},
				{"tier_draft", f[8], draft},
				{"tier_ctx", f[1], strconv.Itoa(tr.Ctx)},
				{"tier_kv", f[2], tr.KV},
				{"tier_min_free", f[3], strconv.Itoa(tr.MinFreeMiB)},
				{"tier_alias", f[4], tr.Alias},
				{"tier_model", f[5], model},
				{"tier_text", f[6], tr.Text()},
			} {
				if c.sh != c.goVal {
					t.Errorf("%s %s: install.sh %q, Go %q", c.what, tr.Name, c.sh, c.goVal)
				}
			}
		case "family":
			if want := strconv.Itoa(Families[Family(f[0])].MinLlamaBuild); f[1] != want {
				t.Errorf("family_min_build %s: install.sh %q, Go %q", f[0], f[1], want)
			}
		case "total":
			mib, _ := strconv.Atoi(f[1])
			fam := Family(f[0])
			if fam == "" {
				fam = FamilyQwen
			}
			goTier, _ := TierForTotalIn(fam, mib)
			if f[2] != goTier.Name {
				t.Errorf("tier_for_total %d %s: install.sh %q, Go %q", mib, f[0], f[2], goTier.Name)
			}
		default:
			t.Errorf("unexpected bash output %q", line)
		}
	}

	// The speed test: minimum, prompt length, tokens written and the prompt itself.
	if m := regexp.MustCompile(`min_tps="\$\{MIN_DECODE_TPS:-([0-9.]+)\}" speed_ctx=([0-9]+)`).FindStringSubmatch(script); m == nil {
		t.Error("install.sh: cannot find min_tps and speed_ctx")
	} else if m[1] != strconv.FormatFloat(MinDecodeTPS, 'f', -1, 64) || m[2] != strconv.Itoa(SpeedPromptTokens) {
		t.Errorf("speed test: install.sh min %s, %s tokens; Go %g, %d", m[1], m[2], MinDecodeTPS, SpeedPromptTokens)
	}
	probe := shellFunc(t, script, "speed_probe")
	if !strings.Contains(probe, fmt.Sprintf(`"n_predict": %d,`, SpeedPredict)) {
		t.Errorf("speed_probe does not write %d tokens", SpeedPredict)
	}
	tm := regexp.MustCompile(`(?s)\ntext = \((.*?)\)\n`).FindStringSubmatch(probe)
	if tm == nil {
		t.Fatal("speed_probe: cannot find its prompt text")
	}
	var text strings.Builder
	for _, lit := range regexp.MustCompile(`"([^"]*)"`).FindAllStringSubmatch(tm[1], -1) {
		text.WriteString(lit[1])
	}
	if text.String() != speedText {
		t.Errorf("speed prompt: install.sh %q, Go %q", text.String(), speedText)
	}
}

// The engine command: install.sh's set_engine, run in bash for each tier with the script's own
// defaults (no environment overrides), must give exactly the arguments EngineSettings.Args
// gives, in the same order; and the node's model entry must announce the same roles.
func TestInstallShEngineDrift(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	b, err := os.ReadFile(installSh)
	if err != nil {
		t.Fatal(err)
	}
	script := string(b)
	// The defaults set_engine reads, as the script sets them.
	var defaults []string
	for _, re := range []string{`(?m)^target=.*$`, `(?m)^custom=0$`, `(?m)^slots="\$\{SLOTS:-[0-9]+\}" ctx_per_slot=.*$`,
		`(?m)^reasoning_budget="\$\{REASONING_BUDGET:-[-0-9]+\}"$`,
		`(?m)^cache_ram="\$\{CACHE_RAM_MIB:-\$\(cache_ram_for "\$\(mem_total_mib\)"\)\}"$`} {
		l := regexp.MustCompile(re).FindString(script)
		if l == "" {
			t.Fatalf("install.sh: no line matching %s", re)
		}
		defaults = append(defaults, l)
	}
	var sb strings.Builder
	// The cache default reads the machine's RAM in bash as Tier.Engine does in Go (same machine).
	sb.WriteString("set -eu\n" + shellFunc(t, script, "cache_ram_for") + "\n" + shellFunc(t, script, "mem_total_mib") + "\n")
	sb.WriteString(strings.Join(defaults, "\n") + "\n")
	for _, f := range []string{"tier_ctx", "tier_kv", "tier_alias", "tier_draft", "spec_type", "spec_draft_max", "set_engine"} {
		sb.WriteString(shellFunc(t, script, f) + "\n")
	}
	for _, tr := range AllTiers {
		// set_engine reads alias (set_model's), ctx_per_slot and kv_type (empty: the tier's), and for a
		// tier with its own drafter spec and draft_target as pick_spec sets them.
		spec := "spec=off draft_target="
		if d := tr.Draft; d != nil {
			spec = fmt.Sprintf("spec=%s draft_target=%s", d.Mode, draftTarget(t, script, d.Model.File()))
		}
		fmt.Fprintf(&sb, "tier=%s alias=\"$(tier_alias %[1]s)\" ctx_per_slot= kv_type= %[2]s\nset_engine\neval \"argv=($llama_exec)\"\nprintf 'engine %[1]s'; printf '\\x1f%%s' \"${argv[@]}\"; echo\n", tr.Name, spec)
	}
	cmd := exec.Command(bash, "-c", sb.String())
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")} // no SLOTS, KV_TYPE, REASONING_BUDGET, ... overrides
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("bash: %v\n%s", err, out)
	}
	target := strings.TrimPrefix(defaults[0], "target=")
	seen := 0
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.Split(strings.TrimPrefix(line, "engine "), "\x1f")
		tr, ok := TierByNameAll(f[0])
		if !ok || len(f) < 2 {
			t.Fatalf("unexpected bash output %q", line)
		}
		seen++
		e := tr.Engine(f[1], target)
		if err := e.Validate(); err != nil {
			t.Errorf("%s: %v", tr.Name, err)
		}
		if want := e.Args(); !slices.Equal(f[2:], want) {
			t.Errorf("%s: set_engine's arguments differ from Go's\n install.sh %q\n Go         %q", tr.Name, f[2:], want)
		}
	}
	if seen != len(AllTiers) {
		t.Errorf("set_engine ran for %d tiers, want %d", seen, len(AllTiers))
	}
	// The engine's environment: the unit's Environment= lines and the card pin.
	unit := shellFunc(t, script, "llama_unit")
	for _, kv := range (EngineSettings{}).Env() {
		if !strings.Contains(unit, "\nEnvironment="+kv+"\n") {
			t.Errorf("llama_unit does not set %s", kv)
		}
	}
	if !strings.Contains(script, `gpu_pin="Environment=CUDA_VISIBLE_DEVICES=$gpu_uuid"`) {
		t.Error("install.sh no longer pins the card with CUDA_VISIBLE_DEVICES=<uuid> (EngineSettings.CUDADevice)")
	}
	// The generated node.json's roles are the tier's (aisathome-node config preflight writes it).
}

// draftTarget is where install.sh's pick_spec puts a drafter called file: beside the model, as
// Tier.Engine puts it.
func draftTarget(t *testing.T, script, file string) string {
	t.Helper()
	if !strings.Contains(shellFunc(t, script, "pick_spec"), `draft_target="/var/lib/aisathome-node/models/${draft_url##*/}"`) {
		t.Fatal("install.sh: pick_spec no longer puts the draft model in /var/lib/aisathome-node/models")
	}
	return "/var/lib/aisathome-node/models/" + file
}

// Speculation: install.sh's spec_* table must be Drafters, and set_engine with a mode must give
// exactly the arguments EngineSettings.WithSpec gives.
func TestInstallShSpecDrift(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	b, err := os.ReadFile(installSh)
	if err != nil {
		t.Fatal(err)
	}
	script := string(b)
	m := regexp.MustCompile(`case "\$want_spec" in\s*\n\s*""\|([a-z0-9|]+)\)`).FindStringSubmatch(script)
	if m == nil {
		t.Fatal(`install.sh: cannot find the --speculation values (case "$want_spec" in ""|...)`)
	}
	shModes := strings.Split(m[1], "|")
	goModes := []string{SpecOff}
	for mode := range Drafters {
		goModes = append(goModes, mode)
	}
	slices.Sort(shModes)
	slices.Sort(goModes)
	if !slices.Equal(shModes, goModes) {
		t.Errorf("speculation modes: install.sh %v, Go %v", shModes, goModes)
	}

	var defaults []string
	for _, re := range []string{`(?m)^target=.*$`, `(?m)^custom=0$`, `(?m)^slots="\$\{SLOTS:-[0-9]+\}" ctx_per_slot=.*$`,
		`(?m)^reasoning_budget="\$\{REASONING_BUDGET:-[-0-9]+\}"$`, `(?m)^cache_ram=.*$`} {
		l := regexp.MustCompile(re).FindString(script)
		if l == "" {
			t.Fatalf("install.sh: no line matching %s", re)
		}
		defaults = append(defaults, l)
	}
	var sb strings.Builder
	sb.WriteString("set -eu\n" + shellFunc(t, script, "cache_ram_for") + "\n" + shellFunc(t, script, "mem_total_mib") + "\n")
	sb.WriteString(strings.Join(defaults, "\n") + "\n")
	for _, f := range []string{"tier_ctx", "tier_kv", "tier_alias", "tier_draft", "spec_type", "spec_draft_max", "spec_extra", "spec_min_build", "spec_model", "set_engine"} {
		sb.WriteString(shellFunc(t, script, f) + "\n")
	}
	for mode := range Drafters {
		fmt.Fprintf(&sb, "printf 'spec %[1]s|%%s|%%s|%%s|%%s|%%s\\n' \"$(spec_type %[1]s)\" \"$(spec_draft_max %[1]s)\" \"$(spec_extra %[1]s)\" \"$(spec_min_build %[1]s)\" \"$(spec_model %[1]s)\"\n", mode)
		fmt.Fprintf(&sb, "tier=big alias=\"$(tier_alias big)\" ctx_per_slot= kv_type= spec=%[1]s draft_target=/d/%[1]s.gguf\nset_engine\neval \"argv=($llama_exec)\"\nprintf 'engine %[1]s|%%s' \"$tier_label\"; printf '\\x1f%%s' \"${argv[@]}\"; echo\n", mode)
	}
	cmd := exec.Command(bash, "-c", sb.String())
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("bash: %v\n%s", err, out)
	}
	big, _ := TierByName("big")
	target := strings.TrimPrefix(defaults[0], "target=")
	seen := 0
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		kind, rest, _ := strings.Cut(line, " ")
		switch kind {
		case "spec":
			f := strings.Split(rest, "|")
			d, ok := Drafters[f[0]]
			if !ok {
				t.Fatalf("unexpected mode %q", f[0])
			}
			model := fmt.Sprintf("%s %s %d", d.Model.URL, d.Model.SHA256, d.Model.Size)
			for _, c := range []struct{ what, sh, goVal string }{
				{"spec_type", f[1], d.SpecType}, {"spec_draft_max", f[2], strconv.Itoa(d.DraftMax)},
				{"spec_extra", f[3], strconv.Itoa(d.ExtraMiB)}, {"spec_min_build", f[4], strconv.Itoa(d.MinBuild)},
				{"spec_model", f[5], model},
			} {
				if c.sh != c.goVal {
					t.Errorf("%s %s: install.sh %q, Go %q", c.what, d.Mode, c.sh, c.goVal)
				}
			}
			seen++
		case "engine":
			mode, rest, _ := strings.Cut(rest, "|")
			f := strings.Split(rest, "\x1f")
			e := big.Engine(f[1], target).WithSpec(Drafters[mode], "/d/"+mode+".gguf")
			if err := e.Validate(); err != nil {
				t.Errorf("%s: %v", mode, err)
			}
			if want := e.Args(); !slices.Equal(f[2:], want) {
				t.Errorf("%s: set_engine's arguments differ from Go's\n install.sh %q\n Go         %q", mode, f[2:], want)
			}
			if want := "big, speculation " + mode; f[0] != want {
				t.Errorf("%s: tier label %q, want %q", mode, f[0], want)
			}
			seen++
		default:
			t.Errorf("unexpected bash output %q", line)
		}
	}
	if seen != 2*len(Drafters) {
		t.Errorf("checked %d lines, want %d", seen, 2*len(Drafters))
	}
}

// The Windows build is upstream's release of the commit the Linux bundle builds: moving one
// fails until the other follows.
func TestLlamaCommitDrift(t *testing.T) {
	b, err := os.ReadFile("../../scripts/build-llama.sh")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^LLAMA_COMMIT=([0-9a-f]{40})$`).FindSubmatch(b)
	if m == nil {
		t.Fatal("build-llama.sh: no LLAMA_COMMIT")
	}
	if string(m[1]) != WindowsLlama.Commit {
		t.Errorf("llama.cpp commit: Linux bundle %s, Windows zips %s (release %s)", m[1], WindowsLlama.Commit, WindowsLlama.Tag)
	}
}

// The Muse family's engine: the Linux bundles' source pin (build-llama.sh, LLAMA_PIN=muse) is the commit
// of upstream's Windows and Vulkan builds, and the oldest build the release scripts let into a Muse
// bundle is the family's own minimum.
func TestMuseLlamaDrift(t *testing.T) {
	b, err := os.ReadFile("../../scripts/build-llama.sh")
	if err != nil {
		t.Fatal(err)
	}
	tag := regexp.MustCompile(`(?m)^MUSE_LLAMA_TAG=(b[0-9]+)$`).FindSubmatch(b)
	commit := regexp.MustCompile(`(?m)^MUSE_LLAMA_COMMIT=([0-9a-f]{40})$`).FindSubmatch(b)
	if tag == nil || commit == nil {
		t.Fatal("build-llama.sh: no MUSE_LLAMA_TAG or MUSE_LLAMA_COMMIT")
	}
	for _, lb := range []LlamaBuild{MuseLinuxLlama, MuseWindowsLlama, MuseLinuxVulkanLlama, MuseWindowsVulkanLlama} {
		if string(tag[1]) != lb.Tag || string(commit[1]) != lb.Commit {
			t.Errorf("%s: %s %s, build-llama.sh pins %s %s", lb.Name, lb.Tag, lb.Commit, tag[1], commit[1])
		}
	}
	want := Families[FamilyMuse].MinLlamaBuild
	if want <= 0 {
		t.Fatal("tiers.json: no min_llama_build for muse")
	}
	if n, _ := strconv.Atoi(strings.TrimPrefix(string(tag[1]), "b")); n < want {
		t.Errorf("build-llama.sh: MUSE_LLAMA_TAG %s is older than the family's minimum %d", tag[1], want)
	}
	for _, f := range []string{"../../scripts/build-release.sh", "../../boinc/app-version.sh"} {
		s, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		m := regexp.MustCompile(`(?m)^(?:muse=0 )?muse_min_build=([0-9]+)$`).FindSubmatch(s)
		if m == nil {
			t.Errorf("%s: no muse_min_build", f)
		} else if string(m[1]) != strconv.Itoa(want) {
			t.Errorf("%s: muse_min_build=%s, tiers.json min_llama_build %d", f, m[1], want)
		}
	}
}

// The prompt cache's size for the machine's RAM: install.sh's cache_ram_for and CacheRAMFor
// must agree for every RAM size, around the cap and for an unknown (0) size.
func TestInstallShCacheRAMDrift(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	b, err := os.ReadFile(installSh)
	if err != nil {
		t.Fatal(err)
	}
	totals := []int{0, 1, 2047, 4096, 8192, 16384, 24576, 32766, 32767, 32768, 32769, 65536, 131072, 1 << 20}
	var sb strings.Builder
	sb.WriteString("set -eu\n" + shellFunc(t, string(b), "cache_ram_for") + "\n")
	for _, n := range totals {
		fmt.Fprintf(&sb, "cache_ram_for %d\n", n)
	}
	out, err := exec.Command(bash, "-c", sb.String()).CombinedOutput()
	if err != nil {
		t.Fatalf("bash: %v\n%s", err, out)
	}
	got := strings.Fields(string(out))
	if len(got) != len(totals) {
		t.Fatalf("bash printed %q for %d sizes", got, len(totals))
	}
	for i, n := range totals {
		if want := strconv.Itoa(CacheRAMFor(n)); got[i] != want {
			t.Errorf("RAM %d MiB: install.sh %s, Go %s", n, got[i], want)
		}
	}
}

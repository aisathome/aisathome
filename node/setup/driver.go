// SPDX-License-Identifier: Apache-2.0
package setup

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// DriverReq is what the engine build needs from the NVIDIA driver and the card. Cards with
// native code for their compute capability need MinDriver (CUDA minor-version compatibility);
// cards that run from PTX (compiled by the driver at first start) need a driver for the build's
// own CUDA version, MinDriverPTX.
type DriverReq struct {
	CUDA          string   // the build's CUDA version, for messages ("12.4")
	MinDriver     string   // every card
	Native        []string // compute capabilities with native code ("8.6")
	PTXFrom       string   // the lowest compute capability its PTX runs on ("5.0"); "" = native only
	MinDriverPTX  string   // cards that run from PTX
	MinDriverCC12 string   // compute capability 12 and up (RTX 50); "" = no extra minimum
	Hint          string   // how to update the driver on this platform
}

// WindowsCUDA124 is upstream llama.cpp's Windows CUDA 12.4 build of the pinned commit (the
// plan's choice; WindowsLlama pins the zips). ggml's default architectures for CUDA 12.4:
// native code for 8.6 and 8.9, PTX for 5.0 to 9.0. Drivers (Checked 2026-11-10, NVIDIA's CUDA Toolkit release
// notes, Windows x86_64 column): 527.41 is CUDA 12.0 GA's (CUDA 12.x minor-version
// compatibility), 551.78 CUDA 12.4 Update 1's (upstream builds with that toolkit, nvcc 12.4.131, and its
// PTX needs that driver; 12.4 GA's 551.61 is not enough by NVIDIA's table), 570.65 CUDA 12.8 GA's, the
// first CUDA with RTX 50 (Blackwell, 12.0). To re-measure on the GPU checklist (slice 7).
var WindowsCUDA124 = DriverReq{
	CUDA:          "12.4",
	MinDriver:     "527.41",
	Native:        []string{"8.6", "8.9"},
	PTXFrom:       "5.0",
	MinDriverPTX:  "551.78",
	MinDriverCC12: "570.65",
	Hint:          "Update it from nvidia.com/drivers or the NVIDIA app, then restart the PC.",
}

var (
	reVersion = regexp.MustCompile(`^[0-9]+(\.[0-9]+)+$`)
	reCap     = regexp.MustCompile(`^[0-9]+\.[0-9]+$`)
)

// ReqFromBuildInfo reads a CUDA bundle's BUILD-INFO (key=value lines): cuda_version, min_driver,
// min_driver_cc12 and compute_caps (native code), and where the build has PTX (the Windows bundle, as
// fetch-llama writes it) ptx_from and min_driver_ptx; Linux's (scripts/build-llama.sh) has native code
// only. The hint is Linux's: a Windows caller sets its own (WindowsCUDA124.Hint).
func ReqFromBuildInfo(r io.Reader) (DriverReq, error) {
	kv := map[string]string{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), "=")
		if _, seen := kv[k]; ok && !seen {
			kv[k] = strings.TrimSpace(v)
		}
	}
	if err := sc.Err(); err != nil {
		return DriverReq{}, err
	}
	req := DriverReq{
		CUDA: kv["cuda_version"], MinDriver: kv["min_driver"], MinDriverCC12: kv["min_driver_cc12"],
		Native: strings.Fields(kv["compute_caps"]), PTXFrom: kv["ptx_from"], MinDriverPTX: kv["min_driver_ptx"],
		Hint: "Update the driver (Ubuntu: sudo ubuntu-drivers install), then reboot.",
	}
	ok := reVersion.MatchString(req.MinDriver) && (req.MinDriverCC12 == "" || reVersion.MatchString(req.MinDriverCC12)) && len(req.Native) > 0
	if req.PTXFrom != "" {
		ok = ok && reCap.MatchString(req.PTXFrom) && reVersion.MatchString(req.MinDriverPTX)
	}
	for _, c := range req.Native {
		ok = ok && reCap.MatchString(c)
	}
	if !ok {
		return DriverReq{}, fmt.Errorf("BUILD-INFO is incomplete; download the bundle again")
	}
	return req, nil
}

// DriverTooOld is CheckDriver's refusal of a driver older than the build needs for the card: Have is the
// machine's, Need the minimum.
type DriverTooOld struct {
	Have, Need string
	msg        string
}

func (e *DriverTooOld) Error() string { return e.msg }

// CapUnsupported is CheckDriver's refusal of a card the build has no code for (Cap, its compute
// capability).
type CapUnsupported struct {
	Cap string
	msg string
}

func (e *CapUnsupported) Error() string { return e.msg }

// CheckDriver refuses a card the build cannot run on (*CapUnsupported), or a driver too old for it
// (*DriverTooOld), with the minimum in the message: the highest that applies to the card (every card's,
// PTX's, RTX 50's), so that a driver updated to it runs the build.
func CheckDriver(g GPU, req DriverReq) error {
	if !reVersion.MatchString(g.Driver) || !reCap.MatchString(g.Cap) {
		return fmt.Errorf("cannot read the driver version and compute capability from nvidia-smi: %q, %q", g.Driver, g.Cap)
	}
	native := slices.Contains(req.Native, g.Cap)
	if !native && (req.PTXFrom == "" || !VersionAtLeast(g.Cap, req.PTXFrom)) {
		return &CapUnsupported{Cap: g.Cap,
			msg: fmt.Sprintf("GPU %d (%s) has compute capability %s; the node's llama-server supports %s. This card cannot run it.",
				g.Index, g.Name, g.Cap, supported(req))}
	}
	need, ptx, cc12 := req.MinDriver, false, false
	if !native && !VersionAtLeast(need, req.MinDriverPTX) {
		need, ptx = req.MinDriverPTX, true
	}
	if major, _, _ := strings.Cut(g.Cap, "."); req.MinDriverCC12 != "" && atoi(major) >= 12 && !VersionAtLeast(need, req.MinDriverCC12) {
		need, cc12 = req.MinDriverCC12, true
	}
	switch {
	case VersionAtLeast(g.Driver, need):
		return nil
	case cc12:
		return &DriverTooOld{Have: g.Driver, Need: need,
			msg: fmt.Sprintf("GPU %d (%s) needs NVIDIA driver %s or newer; this machine has %s. %s",
				g.Index, g.Name, need, g.Driver, req.Hint)}
	case ptx:
		return &DriverTooOld{Have: g.Driver, Need: need,
			msg: fmt.Sprintf("GPU %d (%s) needs NVIDIA driver %s or newer for the node's llama-server (CUDA %s); this machine has %s. %s",
				g.Index, g.Name, need, req.CUDA, g.Driver, req.Hint)}
	}
	return CheckDriverVersion(g.Driver, req)
}

// CheckDriverVersion refuses a driver below the build's minimum for every card (*DriverTooOld): the
// check that needs no card, for when its compute capability is not known.
func CheckDriverVersion(driver string, req DriverReq) error {
	if !VersionAtLeast(driver, req.MinDriver) {
		return &DriverTooOld{Have: driver, Need: req.MinDriver,
			msg: fmt.Sprintf("NVIDIA driver %s is too old for the node's llama-server (CUDA %s): it needs %s or newer. %s",
				driver, req.CUDA, req.MinDriver, req.Hint)}
	}
	return nil
}

// Driver is the machine's NVIDIA driver, as nvidia-smi reports it, and its cards' compute capabilities
// and names in nvidia-smi's order (none of either when the driver is too old to report them).
type Driver struct {
	Version string
	Caps    []string
	Names   []string
}

// ReadDriver reads the driver from nvidia-smi: its version, with each card's compute capability and
// name; a driver too old to know compute_cap (before 510) gives its version alone. One machine has one
// driver: rows with different versions, or a version that is not one, are an error, as are no
// nvidia-smi (ErrNoSMI) and its failure.
func ReadDriver(ctx context.Context, smi SMI) (Driver, error) {
	out, err := smi.Query(ctx, "--query-gpu=driver_version,compute_cap,name", "--format=csv,noheader")
	if errors.Is(err, ErrNoSMI) {
		return Driver{}, err
	}
	full := err == nil
	if !full {
		if out, err = smi.Query(ctx, "--query-gpu=driver_version", "--format=csv,noheader"); err != nil {
			return Driver{}, fmt.Errorf("nvidia-smi failed: %v", err)
		}
	}
	recs, err := readCSV(out)
	if err != nil {
		return Driver{}, fmt.Errorf("cannot read nvidia-smi's output: %v", err)
	}
	var d Driver
	for _, f := range recs {
		if len(f) == 1 && f[0] == "" {
			continue
		}
		if full && len(f) != 3 || !full && len(f) != 1 || !reVersion.MatchString(f[0]) || d.Version != "" && f[0] != d.Version {
			return Driver{}, fmt.Errorf("cannot read the driver version from nvidia-smi: %q", strings.Join(f, ", "))
		}
		d.Version = f[0]
		if full {
			d.Caps, d.Names = append(d.Caps, f[1]), append(d.Names, f[2])
		}
	}
	if d.Version == "" {
		return Driver{}, errors.New("nvidia-smi lists no GPU")
	}
	return d, nil
}

// SameCap is the compute capability every card of the machine has, or "" when they differ or one is
// unknown (or none is listed).
func (d Driver) SameCap() string {
	if len(d.Caps) == 0 || !reCap.MatchString(d.Caps[0]) {
		return ""
	}
	for _, c := range d.Caps[1:] {
		if c != d.Caps[0] {
			return ""
		}
	}
	return d.Caps[0]
}

func supported(req DriverReq) string {
	s := strings.Join(req.Native, " ")
	if req.PTXFrom != "" {
		s = "compute capability " + req.PTXFrom + " and newer"
	}
	return s
}

// VersionAtLeast compares dotted versions number by number ("570.65" >= "570.124.06" is
// false); a missing part counts as 0. Parts that are not numbers count as 0 too.
func VersionAtLeast(have, want string) bool {
	a, b := strings.Split(have, "."), strings.Split(want, ".")
	for i := 0; i < len(a) || i < len(b); i++ {
		var x, y int
		if i < len(a) {
			x = atoi(a[i])
		}
		if i < len(b) {
			y = atoi(b[i])
		}
		if x != y {
			return x > y
		}
	}
	return true
}

func atoi(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0
	}
	return n
}

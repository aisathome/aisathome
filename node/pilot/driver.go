// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"time"

	"github.com/aisathome/aisathome/node"
	"github.com/aisathome/aisathome/node/setup"
)

// The NVIDIA driver check. A CUDA bundle's BUILD-INFO says which driver its engine needs (setup.DriverReq):
// one minimum for every card, a higher one for cards that run from PTX (the Windows bundle on cards older
// than the RTX 30 series) and for RTX 50 cards. The BOINC plan classes ask for the same minimums, but the
// scheduler skips a plan class's driver minimum for a host whose client reports no driver version (0): such
// a host may get a task whose engine then fails at its start or at its first kernel. So the pilot checks
// the driver itself, before the model loads, and refuses with the driver it found and the one it needs.
//
// The driver is the machine's, one for all its cards (nvidia-smi). The card matters only for its compute
// capability, which the engine's own listing gives (listDevices): that listing runs under the
// CUDA_VISIBLE_DEVICES the BOINC client assigned, in CUDA's own order, so no nvidia-smi row is matched to
// the card (nvidia-smi's order is the PCI bus's, CUDA's the fastest card first). When the listing does not
// say, nvidia-smi's capability is used only when every card of the machine has the same one; else only the
// minimum for every card is checked. A driver that cannot be read (no nvidia-smi, output it cannot parse),
// and a bundle that names no requirement, are logged and never block the pilot: it goes on as before.

// ReasonDriver: the NVIDIA driver is too old for the engine on this card, or the engine has no code for the
// card (driver.go): it never connected, and the task is postponed as a slow card's is.
const ReasonDriver = "driver"

// driverRetryAfter is how long a task refused for its driver is postponed. A driver does not change by
// itself, but the check costs a second: the first start after the volunteer updates it passes.
const driverRetryAfter = 6 * time.Hour

// driverWait bounds reading the driver: nvidia-smi's two queries (setup.ExecSMI, 15 s each) and a margin.
const driverWait = 40 * time.Second

// boundedDriver is read, given up after wait even when read does not return: an nvidia-smi stuck in the
// driver (an uninterruptible call) outlives its kill, and waiting for it would hang the pilot before the
// card is listed. The query then runs on unwatched; the pilot goes on without the check.
func boundedDriver(read func(context.Context) (setup.Driver, error), wait time.Duration) func(context.Context) (setup.Driver, error) {
	return func(ctx context.Context) (setup.Driver, error) {
		ctx, cancel := context.WithTimeout(ctx, wait)
		defer cancel()
		type result struct {
			d   setup.Driver
			err error
		}
		done := make(chan result, 1)
		go func() {
			d, err := read(ctx)
			done <- result{d, err}
		}()
		select {
		case r := <-done:
			return r.d, r.err
		case <-ctx.Done():
			return setup.Driver{}, fmt.Errorf("nvidia-smi did not answer within %s", wait)
		}
	}
}

// driverReq is the engine's driver requirement from its bundle's BUILD-INFO, with this platform's hint;
// false when it names none (a Vulkan bundle, a llama-server given by hand) or cannot be read (logged).
func (r *pilotRun) driverReq() (setup.DriverReq, bool) {
	if r.backend != setup.CUDA {
		return setup.DriverReq{}, false
	}
	info := setup.ReadBuildInfo(r.exe)
	if !strings.Contains(info, "min_driver=") {
		r.log.Info("the engine names no NVIDIA driver requirement (no min_driver in a BUILD-INFO beside it); not checked")
		return setup.DriverReq{}, false
	}
	req, err := setup.ReqFromBuildInfo(strings.NewReader(info))
	if err != nil {
		r.log.Warn("the engine's driver requirement is not checked", "err", err)
		return setup.DriverReq{}, false
	}
	if runtime.GOOS == "windows" {
		req.Hint = setup.WindowsCUDA124.Hint
	}
	return req, true
}

// readDriver is the machine's NVIDIA driver for a check against req; false when there is no requirement
// or the driver cannot be read (logged).
func (r *pilotRun) readDriver(ctx context.Context) (setup.Driver, setup.DriverReq, bool) {
	req, ok := r.driverReq()
	if !ok {
		return setup.Driver{}, req, false
	}
	drv, err := r.d.Driver(ctx)
	if err != nil {
		r.log.Warn("cannot read the NVIDIA driver; the engine's driver requirement is not checked", "err", basePaths(err.Error()))
		return setup.Driver{}, req, false
	}
	return drv, req, true
}

// checkDriver is the refusal of driver drv for req on card dev, when there is one: with the card's compute
// capability (its listing's, else the machine's when all its cards share one) every minimum, else the one
// for every card. listed is false when the engine could not list the card (a driver too old for CUDA to
// start); the card's name is then nvidia-smi's, when the machine's cards share one.
func (r *pilotRun) checkDriver(drv setup.Driver, req setup.DriverReq, dev Device, listed bool) (refusal, bool) {
	capOf, from := dev.Cap, "engine"
	if capOf == "" {
		capOf, from = drv.SameCap(), "nvidia-smi"
	}
	if capOf == "" {
		from = "unknown"
	}
	desc := dev.Desc
	if !listed {
		desc = sameName(drv.Names)
	}
	var err error
	if capOf == "" {
		err = setup.CheckDriverVersion(drv.Version, req)
	} else {
		err = setup.CheckDriver(setup.GPU{Name: desc, Driver: drv.Version, Cap: capOf}, req)
	}
	r.log.Info("nvidia driver", "driver", drv.Version, "needs", req.MinDriver, "needs_ptx", req.MinDriverPTX,
		"cap", capOf, "cap_from", from, "ok", err == nil)
	if err == nil {
		return refusal{}, false
	}
	f := refusal{desc: desc, until: r.d.Now().Add(driverRetryAfter),
		detail: []any{"driver", drv.Version, "cap", capOf, "cap_from", from, "cuda", req.CUDA}}
	var old *setup.DriverTooOld
	var unsupported *setup.CapUnsupported
	switch {
	case errors.As(err, &old):
		f.cause = fmt.Sprintf("its NVIDIA driver %s is too old, and AIs@home needs %s or newer for this card", old.Have, old.Need)
		f.short = fmt.Sprintf("NVIDIA driver %s is too old for this GPU, needs %s or newer", old.Have, old.Need)
		f.hint = req.Hint
		f.detail = append(f.detail, "needs", old.Need)
	case errors.As(err, &unsupported):
		f.cause = fmt.Sprintf("it has compute capability %s, and the engine this task brought supports %s", unsupported.Cap, supportedCaps(req))
		f.short = fmt.Sprintf("the task's engine has no code for this GPU's compute capability %s", unsupported.Cap)
	default: // the capability could not be read: no refusal
		r.log.Warn("the engine's driver requirement is not checked", "err", err)
		return refusal{}, false
	}
	return f, true
}

// driverRefused ends the pilot for refusal f (ReasonDriver).
func (r *pilotRun) driverRefused(f refusal) Result {
	code := r.refuse(f, Summary{Agent: node.AgentVersion(), Reason: ReasonDriver, ServedSeconds: int64(r.d.Now().Sub(r.start) / time.Second)})
	r.log.Info("pilot ended", "reason", ReasonDriver, "requests", 0, "code", code)
	return Result{Reason: ReasonDriver, Code: code}
}

// sameName is the cards' name when they all have the same one, else "NVIDIA GPU".
func sameName(names []string) string {
	if len(names) == 0 || names[0] == "" {
		return "NVIDIA GPU"
	}
	for _, n := range names[1:] {
		if n != names[0] {
			return "NVIDIA GPU"
		}
	}
	return names[0]
}

// supportedCaps is what the engine of req runs on, for a volunteer: "7.0, 7.5 and 8.0 only", or with PTX
// "compute capability 5.0 and newer".
func supportedCaps(req setup.DriverReq) string {
	if req.PTXFrom != "" {
		return "compute capability " + req.PTXFrom + " and newer"
	}
	n := req.Native
	if len(n) == 1 {
		return n[0] + " only"
	}
	return strings.Join(n[:len(n)-1], ", ") + " and " + n[len(n)-1] + " only"
}

// SPDX-License-Identifier: Apache-2.0
package setup

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Backend is the GPU interface an engine build uses. It belongs to the engine bundle, which names it
// in its BUILD-INFO (backend=...), and is never guessed from the machine: a BOINC app version carries
// one bundle and its plan class picks the hosts for it, and an installer picks the bundle for the card
// it finds.
type Backend string

const (
	CUDA   Backend = "cuda"   // NVIDIA cards
	Vulkan Backend = "vulkan" // AMD cards
)

// Label is the backend's name in messages.
func (b Backend) Label() string {
	if b == Vulkan {
		return "Vulkan"
	}
	return "CUDA"
}

// BackendFromBuildInfo is the backend a bundle's BUILD-INFO text names: CUDA when it names none (the
// bundles from before the field), an error for one this node does not know.
func BackendFromBuildInfo(info string) (Backend, error) {
	switch b := Backend(buildInfoValue(info, "backend")); b {
	case "":
		return CUDA, nil
	case CUDA, Vulkan:
		return b, nil
	default:
		return "", fmt.Errorf("the engine bundle is for %q, which this node does not know: update the node", string(b))
	}
}

// BackendOf is the backend of the llama-server at exe, from its bundle's BUILD-INFO; CUDA without one
// (a llama-server given by hand).
func BackendOf(exe string) (Backend, error) { return BackendFromBuildInfo(ReadBuildInfo(exe)) }

// ReadBuildInfo is the BUILD-INFO text of the llama-server at exe: beside it, or one folder up (a
// bundle's bin/llama-server); "" without one.
func ReadBuildInfo(exe string) string {
	dir := filepath.Dir(exe)
	for _, d := range []string{dir, filepath.Dir(dir)} {
		if b, err := os.ReadFile(filepath.Join(d, "BUILD-INFO")); err == nil {
			return string(b)
		}
	}
	return ""
}

// buildInfoValue is key's first value in a BUILD-INFO text (key=value lines), or "".
func buildInfoValue(info, key string) string {
	for _, l := range strings.Split(info, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(l), key+"="); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// discreteAMD matches the names of AMD's cards ("AMD Radeon RX 9070 XT", "AMD Radeon AI PRO R9700",
// with Mesa's "(RADV NAVI48)" after it or not). Integrated graphics are "AMD Radeon(TM) Graphics",
// "AMD Radeon(TM) 610M", "AMD Radeon 780M Graphics" or "AMD Radeon(TM) RX Vega 11 Graphics".
var (
	discreteAMD   = regexp.MustCompile(`(?i)\bradeon\b.*\b(RX|PRO|VII)\b`)
	integratedAMD = regexp.MustCompile(`(?i)\bgraphics\b`)
)

// DiscreteAMD says whether name (Vulkan's or OpenCL's) is an AMD graphics card's, not integrated
// graphics', which share the machine's RAM and report more memory than a card has.
func DiscreteAMD(name string) bool {
	return discreteAMD.MatchString(name) && !integratedAMD.MatchString(name)
}

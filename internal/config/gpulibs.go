package config

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"syscall"
)

const reexecEnv = "_TOMOE_GPU_REEXEC"

// GPULibsVersionFile, in LibDir(), names the sherpa-onnx release the GPU
// libraries there came from (`make install-gpu` writes it, e.g. "v1.13.8").
const GPULibsVersionFile = "SHERPA_ONNX_VERSION"

// sherpaModule is the module whose C API the binary is built against; GPU
// libraries from any other sherpa-onnx release crash it on the first call.
const sherpaModule = "github.com/k2-fsa/sherpa-onnx-go-linux"

// EnsureGPULibs checks if GPU-enabled sherpa-onnx libraries exist in
// LibDir() and, if so, re-execs the process with LD_LIBRARY_PATH set so
// the dynamic linker loads them instead of the CPU-only libraries bundled
// with the sherpa-onnx-go module. This must be called very early in main()
// before any cgo/sherpa-onnx code runs.
//
// Returns without action if:
//   - GPU libraries are not installed
//   - they are from another sherpa-onnx release than the one this binary
//     is built against (or don't say which): loading them would crash, so
//     Tomoe says so and runs on the CPU
//   - LD_LIBRARY_PATH already includes LibDir()
//   - Already re-execed (guard env var set)
func EnsureGPULibs() {
	// Guard against infinite re-exec
	if os.Getenv(reexecEnv) == "1" {
		return
	}

	libDir := LibDir()
	soPath := libDir + "/libsherpa-onnx-c-api.so"
	if _, err := os.Stat(soPath); err != nil {
		return // No GPU libraries installed
	}
	if ok, why := gpuLibsMatch(libDir, sherpaVersion()); !ok {
		fmt.Fprintf(os.Stderr, "GPU libraries in %s not used: %s. Run `make install-gpu` to update them; running on the CPU.\n", libDir, why)
		return
	}

	// Already in LD_LIBRARY_PATH?
	cur := os.Getenv("LD_LIBRARY_PATH")
	if strings.Contains(cur, libDir) {
		return
	}

	// Set LD_LIBRARY_PATH with GPU lib dir first, mark as re-execed, and re-exec
	newLD := libDir
	if cur != "" {
		newLD = libDir + ":" + cur
	}
	_ = os.Setenv("LD_LIBRARY_PATH", newLD)
	_ = os.Setenv(reexecEnv, "1")

	exe, err := os.Executable()
	if err != nil {
		return // Can't determine executable path, skip
	}

	// Re-exec — this replaces the current process
	_ = syscall.Exec(exe, os.Args, os.Environ())
	// If Exec fails, continue without GPU
}

// gpuLibsMatch reports whether the GPU libraries in libDir are from the
// sherpa-onnx release want (this binary's), and if not, why.
func gpuLibsMatch(libDir, want string) (bool, string) {
	if want == "" {
		return false, "this build doesn't record its sherpa-onnx version"
	}
	b, err := os.ReadFile(filepath.Join(libDir, GPULibsVersionFile))
	if err != nil {
		return false, fmt.Sprintf("they don't say which sherpa-onnx release they are from; this build needs %s", want)
	}
	if have := strings.TrimSpace(string(b)); have != want {
		return false, fmt.Sprintf("they are from sherpa-onnx %s; this build needs %s", have, want)
	}
	return true, ""
}

// sherpaVersion is the version of the sherpa-onnx Go module this binary
// was built with, or "" if the build doesn't record it.
func sherpaVersion() string {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	for _, d := range bi.Deps {
		if d.Path == sherpaModule {
			if d.Replace != nil {
				return d.Replace.Version
			}
			return d.Version
		}
	}
	return ""
}

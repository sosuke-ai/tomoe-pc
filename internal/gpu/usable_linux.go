package gpu

/*
#cgo LDFLAGS: -ldl
#include <dlfcn.h>
#include <stddef.h>
#include <stdlib.h>

// tomoe_cuda_free asks the CUDA driver how much memory the first GPU has
// free. Returns 0 and sets *mb, or the step that failed (1 library, 2
// cuInit, 3 device, 4 context, 5 memory query) with the CUDA error in *err.
static int tomoe_cuda_free(unsigned long long *mb, int *err) {
	void *lib = dlopen("libcuda.so.1", RTLD_LAZY | RTLD_LOCAL);
	if (!lib) return 1;
	int (*init)(unsigned) = (int (*)(unsigned))dlsym(lib, "cuInit");
	int (*dev)(int *, int) = (int (*)(int *, int))dlsym(lib, "cuDeviceGet");
	int (*create)(void **, unsigned, int) = (int (*)(void **, unsigned, int))dlsym(lib, "cuCtxCreate_v2");
	int (*destroy)(void *) = (int (*)(void *))dlsym(lib, "cuCtxDestroy_v2");
	int (*info)(size_t *, size_t *) = (int (*)(size_t *, size_t *))dlsym(lib, "cuMemGetInfo_v2");
	if (!init || !dev || !create || !destroy || !info) return 1;
	int d = 0;
	void *ctx = NULL;
	size_t avail = 0, total = 0;
	if ((*err = init(0))) return 2;
	if ((*err = dev(&d, 0))) return 3;
	if ((*err = create(&ctx, 0, d))) return 4;
	*err = info(&avail, &total);
	destroy(ctx);
	if (*err) return 5;
	*mb = avail >> 20;
	return 0;
}

// tomoe_load loads a library and keeps it loaded. Returns NULL, or why it
// can't be loaded.
static const char *tomoe_load(const char *name) {
	return dlopen(name, RTLD_LAZY | RTLD_LOCAL) ? NULL : dlerror();
}
*/
import "C"

import (
	"debug/elf"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"
)

const (
	cudaProvider   = "libonnxruntime_providers_cuda.so"
	sharedProvider = "libonnxruntime_providers_shared.so"
	// cudnn is opened by the provider by name, so it isn't in its list of
	// needed libraries. Its version goes with the sherpa-onnx release
	// `make install-gpu` installs.
	cudnn = "libcudnn.so.9"
)

// Usable reports whether ONNX Runtime can run a model on the GPU with
// needMB of its memory free, and if not, why. Ask before every load with
// the CUDA provider: without a working GPU, ONNX Runtime doesn't fall
// back to the CPU but aborts the process.
func Usable(needMB uint64) (bool, string) {
	// The CUDA context is current on the calling thread while it exists.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	var free C.ulonglong
	var code C.int
	switch C.tomoe_cuda_free(&free, &code) {
	case 0:
	case 1:
		return false, "the NVIDIA driver isn't installed"
	default:
		return false, fmt.Sprintf("the NVIDIA driver reports CUDA error %d", int(code))
	}
	if why := missingLibrary(os.Getenv("LD_LIBRARY_PATH")); why != "" {
		return false, why
	}
	return enoughMemory(uint64(free), needMB)
}

// missingLibrary says which library ONNX Runtime's CUDA provider lacks, or
// "". The provider is looked for where config.EnsureGPULibs puts it, on
// searchPath (LD_LIBRARY_PATH). It can't be loaded itself to find out: only
// ONNX Runtime can, and it crashes anyone else.
func missingLibrary(searchPath string) string {
	for _, dir := range filepath.SplitList(searchPath) {
		f, err := elf.Open(filepath.Join(dir, cudaProvider))
		if err != nil {
			continue
		}
		needed, err := f.ImportedLibraries()
		_ = f.Close()
		if err != nil {
			return fmt.Sprintf("can't read %s: %v", filepath.Join(dir, cudaProvider), err)
		}
		for _, lib := range append(needed, cudnn) {
			if strings.HasPrefix(lib, sharedProvider) {
				continue
			}
			name := C.CString(lib)
			why := C.tomoe_load(name)
			C.free(unsafe.Pointer(name))
			if why != nil {
				return "a CUDA library can't be loaded: " + C.GoString(why)
			}
		}
		return ""
	}
	return "the CUDA libraries aren't installed (make install-gpu)"
}

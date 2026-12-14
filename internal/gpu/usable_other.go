//go:build !linux

package gpu

// Usable reports whether models can run on the GPU; CUDA is Linux-only
// here.
func Usable() (bool, string) { return false, "GPU transcription is Linux-only" }

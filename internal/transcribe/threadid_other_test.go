//go:build !linux

package transcribe

// osThreadID is 0 where Go has no portable thread id; the tests then don't
// check which thread ran what (GPU transcription is Linux-only anyway).
func osThreadID() int { return 0 }

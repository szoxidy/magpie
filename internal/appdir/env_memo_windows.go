//go:build windows

package appdir

import (
	"slices"
	"sync"
	"syscall"
)

// EnvVar reads one environment variable without allocating when its value
// has not changed since the previous read. On Windows os.Getenv allocates
// a UTF-16 name, a UTF-16 buffer and a UTF-8 string on every call; EnvVar
// reads into a reused UTF-16 buffer and compares UTF-16 code units before
// decoding a new Go string.
type EnvVar struct {
	mu      sync.Mutex
	key     *uint16
	scratch []uint16
	raw     []uint16
	val     string
}

// NewEnvVar prepares a zero-allocation reader for the named environment
// variable.
func NewEnvVar(name string) *EnvVar {
	key, _ := syscall.UTF16PtrFromString(name) // an invalid name reads as unset
	return &EnvVar{key: key}
}

// Get returns the current value of the environment variable, or "" when
// unset.
func (v *EnvVar) Get() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.key == nil {
		return ""
	}
	if len(v.scratch) == 0 {
		v.scratch = make([]uint16, 128)
	}
	for {
		n, _ := syscall.GetEnvironmentVariable(v.key, &v.scratch[0], uint32(len(v.scratch)))
		// Empty and absent both read as "". On a short buffer n includes
		// the terminator; on success it doesn't.
		if n == 0 {
			v.raw, v.val = v.raw[:0], ""
			return ""
		}
		if n >= uint32(len(v.scratch)) {
			v.scratch = make([]uint16, n+1)
			continue
		}
		got := v.scratch[:n]
		if !slices.Equal(v.raw, got) {
			v.raw = append(v.raw[:0], got...)
			v.val = syscall.UTF16ToString(got)
		}
		return v.val
	}
}

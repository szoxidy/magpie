//go:build !windows

package appdir

import "os"

// EnvVar reads one environment variable without allocating when its value
// has not changed. On Unix os.Getenv already returns the stored string.
type EnvVar struct {
	name string
}

// NewEnvVar prepares a zero-allocation reader for the named environment
// variable.
func NewEnvVar(name string) *EnvVar { return &EnvVar{name: name} }

// Get returns the current value of the environment variable, or "" when
// unset.
func (v *EnvVar) Get() string { return os.Getenv(v.name) }

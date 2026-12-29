package appdir

import (
	"os"
	"strings"
	"testing"
)

func TestEnvVarTracksChangesWithoutSteadyAllocations(t *testing.T) {
	const name = "MAGPIE_TEST_ENV_MEMO"
	v := NewEnvVar(name)

	t.Setenv(name, "")
	if err := os.Unsetenv(name); err != nil {
		t.Fatal(err)
	}
	if got := v.Get(); got != "" {
		t.Fatalf("unset: got %q, want empty", got)
	}
	if n := testing.AllocsPerRun(50, func() { _ = v.Get() }); n != 0 {
		t.Fatalf("unset steady read allocated %v times, want 0", n)
	}

	// Get has os.Getenv's contract, including an explicitly empty value.
	for _, value := range []string{strings.Repeat("x", 127), strings.Repeat("x", 126) + "🌐", "", "中文", strings.Repeat("x", 129)} {
		t.Setenv(name, value)
		if got := v.Get(); got != value {
			t.Fatalf("got %q, want %q", got, value)
		}
	}

	short := "/tmp/short"
	t.Setenv(name, short)
	if got := v.Get(); got != short {
		t.Fatalf("short value: got %q, want %q", got, short)
	}
	if n := testing.AllocsPerRun(50, func() { _ = v.Get() }); n != 0 {
		t.Fatalf("short steady read allocated %v times, want 0", n)
	}

	// Longer than the initial scratch buffer on Windows (128 UTF-16 units).
	long := strings.Repeat("/opt/some/long/toolchain/bin:", 30) + "/usr/bin"
	t.Setenv(name, long)
	if got := v.Get(); got != long {
		t.Fatalf("long value: got %q, want %q", got, long)
	}
	if n := testing.AllocsPerRun(50, func() { _ = v.Get() }); n != 0 {
		t.Fatalf("long steady read allocated %v times, want 0", n)
	}

	if err := os.Unsetenv(name); err != nil {
		t.Fatal(err)
	}
	if got := v.Get(); got != "" {
		t.Fatalf("after unset: got %q, want empty", got)
	}
}

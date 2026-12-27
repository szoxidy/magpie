package appdir

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

// Windows can rename a running image's folder. A handle without delete
// sharing makes it refuse the move even on those systems (#11620).
func TestRuntimeMigrationRunningBun(t *testing.T) {
	const name = "magpie-bun.exe"
	if filepath.Base(os.Args[0]) == name {
		f, err := os.Open(os.Args[0])
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		old := filepath.Join(Cache(), "bun")
		if got := Runtime("bun"); got != old {
			t.Errorf("running Bun selected %s, want %s", got, old)
		}
		if _, err := os.Stat(filepath.Join(old, "state.json")); err != nil {
			t.Fatal(err)
		}
		return
	}
	cfg, cache, _ := moveHome(t)
	old := filepath.Join(cache, "bun")
	touch(t, filepath.Join(old, "state.json"))
	exe := filepath.Join(old, "1.5.0", name)
	mkdir(t, filepath.Dir(exe))
	if err := copyFile(os.Args[0], exe, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(exe, "-test.run=^"+t.Name()+"$").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	want := filepath.Join(cfg, "runtimes", "bun")
	if _, err := os.Stat(want); !os.IsNotExist(err) {
		t.Fatalf("copied a held runtime: %v", err)
	}
	if got := Runtime("bun"); got != want {
		t.Fatalf("after exit selected %s, want %s", got, want)
	}
	if _, err := os.Stat(filepath.Join(want, "1.5.0", name)); err != nil {
		t.Fatal(err)
	}
}

func TestRuntimeMigrationAcrossWindowsDrives(t *testing.T) {
	cfg, cache, _ := moveHome(t)
	from := filepath.Join(cache, "bun")
	exe := touch(t, filepath.Join(from, "1.5.0", "magpie-bun.exe"))
	touch(t, filepath.Join(from, "state.json"))
	f, err := os.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	old := rename
	rename = func(string, string) error { return windows.ERROR_NOT_SAME_DEVICE }
	t.Cleanup(func() { rename = old })
	want := filepath.Join(cfg, "runtimes", "bun")
	if got := Runtime("bun"); got != want {
		t.Fatalf("folder = %s, want %s", got, want)
	}
	for _, dir := range []string{from, want} {
		for _, p := range []string{"state.json", "1.5.0/magpie-bun.exe"} {
			if got := readThrough(t, filepath.Join(dir, p)); got != "x" {
				t.Errorf("%s in %s = %q", p, dir, got)
			}
		}
	}
}

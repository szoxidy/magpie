package appdir

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
)

// Runtimes keeps the runtimes an installed magpie downloads with its
// config, so they follow `magpie data move` and survive a cache clear
// (#8376, #11615, #11620). A portable magpie keeps them in its own cache.
func Runtimes() string {
	if (runtimesOS == "linux" || runtimesOS == "darwin" || runtimesOS == "windows") && Portable() == "" {
		return Join(Config(), "runtimes")
	}
	return Cache()
}

// runtimesOS is the system Runtimes judges, a variable so a test on any
// system can check another's folder.
var runtimesOS = runtime.GOOS

// UseRuntimesOS has Runtimes judge as if magpie ran on goos, until the
// function it gives back puts this system back: for tests.
func UseRuntimesOS(goos string) (restore func()) {
	was := runtimesOS
	runtimesOS = goos
	return func() { runtimesOS = was }
}

var (
	runtimeMu    sync.Mutex
	runtimeTried = map[string]string{} // from+"\x00"+to: the folder Runtime gave
)

// Runtime is the folder for the runtime called name, in Runtimes. The
// first time a magpie asks for it, a folder of that name in Cache, where
// it was kept before, is moved there: a rename, or across disks a whole
// copy put in place at once. An existing folder wins. If the move fails,
// magpie logs the error and uses the old folder until the next start.
func Runtime(name string) string {
	from, to := filepath.Join(Cache(), name), filepath.Join(Runtimes(), name)
	if from == to {
		return to
	}
	runtimeMu.Lock()
	defer runtimeMu.Unlock()
	key := from + "\x00" + to
	if got, ok := runtimeTried[key]; ok {
		return got
	}
	got := to
	if err := moveRuntime(from, to); err != nil {
		if fi, serr := os.Stat(to); serr != nil || !fi.IsDir() {
			log.Printf("appdir: %s stays in %s: %v", name, from, err)
			got = from
		}
	}
	runtimeTried[key] = got
	return got
}

// moveRuntime moves the folder from to to, which a folder already there
// wins over. Nothing at from is nothing to move.
func moveRuntime(from, to string) error {
	if fi, err := os.Lstat(to); err == nil {
		if fi.IsDir() {
			return nil
		}
		return fmt.Errorf("%s is there and is no folder", to)
	} else if !os.IsNotExist(err) {
		return err
	}
	if _, err := os.Lstat(from); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	const notSameDevice = syscall.Errno(17) // Windows ERROR_NOT_SAME_DEVICE
	if err := rename(from, to); err == nil {
		return nil
	} else if runtime.GOOS == "windows" && !errors.Is(err, notSameDevice) {
		// An older plugin host can hold the folder open. Leave it
		// in use until the next start rather than copying ~100MB.
		return err
	}
	// Cache and config on different disks: the whole copy is put in place
	// first, so a copy cut short leaves the old folder whole
	tmp, err := os.MkdirTemp(filepath.Dir(to), ".runtime-move-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := copyTree(from, tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, to); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		// A cross-drive rename says nothing about open files. RemoveAll
		// could delete state.json and leave a running magpie-bun.exe.
		return nil
	}
	if err := os.RemoveAll(from); err != nil {
		log.Printf("appdir: runtime moved to %s, the old copy left in %s: %v", to, from, err)
	}
	return nil
}

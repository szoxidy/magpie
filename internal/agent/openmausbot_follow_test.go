package agent

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/provider"
)

// OpenMausBot writes the engine it held back over magpie's list when its
// Settings page saves. The next list round is an hour away here, so the
// saved list must be put back as soon as config.json changes.
func TestOpenMausBotListBackAtOnceAfterOpenMausBotSaves(t *testing.T) {
	t.Cleanup(provider.AntigravityBuiltinForTest())
	home := syncHome(t)
	ombHasClaude(t, true)
	stashHome(t)
	ombRelay(t)
	a := openMausBot(home)
	path := a.Path
	t.Setenv("OMB_DATA_DIR", filepath.Dir(path))
	writeFile(t, path, `{"instances":{"claude":{"driver":"claudeAgent"}}}`)
	if err := a.Field("provider").Set(magpieID); err != nil {
		t.Fatal(err)
	}
	held := ombRead(t, path)[magpieID]

	ombAntigravity(t)
	if err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	full := ombSaved(path)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		keepOMBListed(ctx, time.Hour)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	deadline := time.Now().Add(10 * time.Second)
	for save := 1; save <= 2; save++ {
		ombSaves(t, path, held)
		if !ombListStale(path, filepath.Dir(path)) || slices.Equal(ombSaved(path), full) {
			t.Fatal("the OpenMausBot save did not leave a stale model list")
		}
		for time.Now().Before(deadline) {
			if slices.Equal(ombSaved(path), full) {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if !slices.Equal(ombSaved(path), full) {
			t.Fatalf("OpenMausBot's save %d left magpie's list stale past 10s, with the next round an hour away: %q", save, ombSaved(path))
		}
	}
}

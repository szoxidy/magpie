package plugin

// Bun kept up to date, as the plugins are: every six hours magpie asks
// GitHub for Bun's newest release and, once it has been out two days (a
// release with a bad bug is usually followed by a fix within them),
// downloads it, checks its checksum, tries it and switches the plugin
// host to it, a reply streaming through the old host finishing first.
// BunVersion is the floor: magpie never runs an older Bun. The Bun it ran
// before stays on disk, and a new one the host won't start on is set
// aside for the one before, never tried again.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/appdir"
	"github.com/yetone/magpie/internal/lazyre"
	"github.com/yetone/magpie/internal/steady"
	"github.com/yetone/magpie/internal/update"
)

// bunSettle is how long a Bun release is out before magpie takes it.
const bunSettle = 48 * time.Hour

// bunState is what magpie keeps about the Bun it runs, in bun/state.json.
type bunState struct {
	// Current is the Bun the host runs on, "" for BunVersion.
	Current string `json:"current,omitempty"`
	// Previous is the one it ran on before, kept to fall back on.
	Previous string `json:"previous,omitempty"`
	// Bad are versions that failed their try or the host's start.
	Bad     []string       `json:"bad,omitempty"`
	Checked time.Time      `json:"checked,omitzero"`
	Release bunReleaseInfo `json:"release,omitzero"`
}

// bunRoot is where magpie keeps its Buns and their state.json. A musl
// Linux keeps them under bun/musl: one version is a different build there,
// so a machine whose C library changed under it (a container's image
// moved from Debian to Alpine, or back) never runs the other one's build,
// nor takes its state, whose Bad may list versions only the wrong build
// failed (#1877). Everywhere else they stay in bun itself, where a Bun
// downloaded before is. bun is appdir.Runtime's: on an installed Linux or
// macOS in magpie's config folder, out of the cache that gets emptied
// (#8376, #11615).
func bunRoot() string {
	root := appdir.Runtime("bun")
	if t, err := bunTarget(); err == nil && strings.Contains(t, "-musl") {
		root = filepath.Join(root, "musl")
	}
	return root
}

func bunDirOf(v string) string { return filepath.Join(bunRoot(), v) }

// bunExeOf is where magpie keeps Bun v: named magpie-bun, so a proxy app's
// PROCESS-NAME rule can tell the requests plugins make (and their installs)
// from any other Bun's (#1048).
func bunExeOf(v string) string { return filepath.Join(bunDirOf(v), magpieBun()) }

func magpieBun() string { return "magpie-" + bunExe() }

func bunStatePath() string { return filepath.Join(bunRoot(), "state.json") }

func readBunState() bunState {
	var s bunState
	if b, err := steady.ReadFile(bunStatePath()); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	return s
}

func writeBunState(s bunState) error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(bunRoot(), 0o755); err != nil {
		return err
	}
	return writeWhole(bunStatePath(), b)
}

func haveBun(v string) bool {
	exe := bunExeOf(v)
	if _, err := os.Stat(exe); err == nil {
		return true
	}
	// a Bun downloaded before it was named magpie-bun takes the name
	_ = os.Rename(filepath.Join(bunDirOf(v), bunExe()), exe)
	_, err := os.Stat(exe)
	return err == nil
}

// usable is whether v may be run: no older than the floor, not set aside.
func (s bunState) usable(v string) bool {
	return v != "" && !update.Newer(BunVersion, v) && !slices.Contains(s.Bad, v)
}

// BunInUse is the version of the Bun plugins run on (or will, once it is
// downloaded): the newest magpie took, else BunVersion.
func BunInUse() string {
	if b := os.Getenv("MAGPIE_BUN"); b != "" {
		bunMu.Lock()
		defer bunMu.Unlock()
		if _, ok := envBunVersion[b]; !ok {
			envBunVersion[b] = bunReported(b)
		}
		return envBunVersion[b]
	}
	bunMu.Lock()
	defer bunMu.Unlock()
	return inUseLocked()
}

func inUseLocked() string {
	s := readBunState()
	if s.usable(s.Current) && haveBun(s.Current) {
		return s.Current
	}
	return BunVersion
}

// envBunVersion is what each $MAGPIE_BUN said it is, asked once.
var envBunVersion = map[string]string{}

var bunVersionRe = lazyre.New(`^\d+\.\d+\.\d+$`)

// bunReported is the version a bun says it is, "" when it won't say.
func bunReported(exe string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := command(ctx, exe, "--version").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// A 304 can still make a release eligible: it may have turned two days
// old since the last check. Keep the publication time with its validator.
type bunReleaseInfo struct {
	ETag      string        `json:"etag,omitempty"`
	Version   string        `json:"version,omitempty"`
	Published time.Time     `json:"published,omitzero"`
	RetryAt   time.Time     `json:"retryAt,omitzero"`
	Delay     time.Duration `json:"delay,omitempty"`
}

func (r bunReleaseInfo) save() error {
	// The host may have fallen back while GitHub was answering.
	bunMu.Lock()
	defer bunMu.Unlock()
	s := readBunState()
	s.Release = r
	return writeBunState(s)
}

// Wait at least as long as GitHub asks, even across restarts. Repeated
// refusals space the six-hour checks out to twelve, 24 and then 48 hours.
func (r *bunReleaseInfo) backOff(h http.Header, now time.Time) {
	r.Delay = min(2*max(bunEvery, r.Delay), 48*time.Hour)
	r.RetryAt = now.Add(r.Delay)
	if reset, err := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64); err == nil && reset > r.RetryAt.Unix() {
		r.RetryAt = time.Unix(reset, 0)
	}
	retry := h.Get("Retry-After")
	at, err := http.ParseTime(retry)
	if err != nil {
		if seconds, err := strconv.ParseUint(retry, 10, 32); err == nil {
			at = now.Add(time.Duration(seconds) * time.Second)
		}
	}
	if at.After(r.RetryAt) {
		r.RetryAt = at
	}
}

// bunLatest is Bun's newest release and when it was published (tests stub it).
var bunLatest = func(ctx context.Context) (string, time.Time, error) {
	cache := readBunState().Release
	if time.Now().Before(cache.RetryAt) {
		return "", time.Time{}, fmt.Errorf("Bun release check deferred until %s", cache.RetryAt)
	}
	tag := cache.ETag
	if !bunVersionRe.MatchString(cache.Version) || cache.Published.IsZero() {
		tag = ""
	}
	b, res, err := getURLFrom(ctx, githubAPI+"/repos/oven-sh/bun/releases/latest", 4<<20, true, tag)
	if err != nil {
		if res != nil && (res.StatusCode == http.StatusForbidden || res.StatusCode == http.StatusTooManyRequests) {
			cache.backOff(res.Header, time.Now())
			err = errors.Join(err, cache.save())
		}
		return "", time.Time{}, err
	}
	if res.StatusCode == http.StatusNotModified {
		if cache.Delay != 0 {
			cache.Delay, cache.RetryAt = 0, time.Time{}
			err = cache.save()
		}
		return cache.Version, cache.Published, err
	}
	var r struct {
		Tag       string    `json:"tag_name"`
		Published time.Time `json:"published_at"`
		Draft     bool      `json:"draft"`
		Pre       bool      `json:"prerelease"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return "", time.Time{}, err
	}
	v := strings.TrimPrefix(r.Tag, "bun-v")
	if r.Draft || r.Pre || r.Published.IsZero() || !bunVersionRe.MatchString(v) {
		return "", time.Time{}, fmt.Errorf("Bun's latest release is %q", r.Tag)
	}
	latest := bunReleaseInfo{ETag: res.Header.Get("ETag"), Version: v, Published: r.Published}
	return v, r.Published, latest.save()
}

// tryBun runs a downloaded Bun on what the host needs of it: it says its
// version, and runs a script with fetch, AsyncLocalStorage and the file
// system (tests stub it).
var tryBun = func(ctx context.Context, exe, v string) error {
	if got := bunReported(exe); got != v {
		return fmt.Errorf("it says it is %q", got)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	script := `const { AsyncLocalStorage } = require("node:async_hooks"); const fs = require("node:fs"); const s = new AsyncLocalStorage();` +
		`s.run(1, async () => { await Promise.resolve(); if (s.getStore() !== 1 || typeof fetch !== "function" || !fs.existsSync(process.execPath)) process.exit(3); console.log("ok") })`
	out, err := command(ctx, exe, "-e", script).Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(ee.Stderr)))
		}
		return err
	}
	if strings.TrimSpace(string(out)) != "ok" {
		return fmt.Errorf("it printed %q", strings.TrimSpace(string(out)))
	}
	return nil
}

// CheckBun takes Bun's newest release when it is newer than the one in
// use, out two days and not set aside: downloaded, checked, tried, then
// switched to, the host restarted gracefully unless it is answering
// requests (pluginsInUse). It says the version taken,
// "" when none was.
func CheckBun(ctx context.Context) (string, error) {
	if os.Getenv("MAGPIE_BUN") != "" {
		return "", nil
	}
	latest, published, err := bunLatest(ctx)
	if err != nil {
		return "", err
	}
	bunMu.Lock()
	s := readBunState()
	s.Checked = time.Now().UTC().Truncate(time.Second)
	use := inUseLocked()
	if !update.Newer(latest, use) || !s.usable(latest) || time.Since(published) < bunSettle {
		err := writeBunState(s)
		bunMu.Unlock()
		return "", err
	}
	bunMu.Unlock()

	exe := bunExeOf(latest)
	if !haveBun(latest) {
		if err := downloadBun(ctx, latest, exe); err != nil {
			return "", fmt.Errorf("downloading Bun %s: %w", latest, err)
		}
	}
	if err := tryBun(ctx, exe, latest); err != nil {
		if ctx.Err() != nil {
			return "", err
		}
		setAside(latest, fmt.Sprintf("its try failed: %s", err))
		return "", fmt.Errorf("Bun %s: %w", latest, err)
	}
	bunMu.Lock()
	s = readBunState()
	if use != BunVersion || haveBun(BunVersion) {
		s.Previous = use
	}
	s.Current = latest
	s.Checked = time.Now().UTC().Truncate(time.Second)
	err = writeBunState(s)
	if err == nil {
		pruneBuns(s)
	}
	bunMu.Unlock()
	if err != nil {
		return "", err
	}
	log.Printf("plugins: Bun %s → %s", use, latest)
	// a host answering requests goes on with the Bun it has, which stays
	// (Previous): restarting it would end every plugin's sessions
	// (updatewait.go). The next host starts on the new one.
	if Running() && !pluginsInUse() {
		Restart()
	}
	return latest, nil
}

// setAside marks v as not to be run again and goes back to the Bun before
// it, removing it from disk.
func setAside(v, why string) {
	log.Printf("plugins: Bun %s set aside, %s", v, why)
	bunMu.Lock()
	defer bunMu.Unlock()
	s := readBunState()
	if !slices.Contains(s.Bad, v) {
		s.Bad = append(s.Bad, v)
	}
	if s.Current == v {
		s.Current, s.Previous = s.Previous, ""
	}
	_ = writeBunState(s)
	_ = os.RemoveAll(bunDirOf(v))
}

// fallBack is the Bun to start the host on when it wouldn't start on the
// one in use: the one before, when there is one to go back to.
func fallBack() (string, bool) {
	bunMu.Lock()
	defer bunMu.Unlock()
	s := readBunState()
	if s.Current == "" || !s.usable(s.Current) {
		return "", false
	}
	prev := s.Previous
	if prev == "" {
		prev = BunVersion
	}
	if prev == s.Current || !s.usable(prev) || !haveBun(prev) {
		return "", false
	}
	return bunExeOf(prev), true
}

// pruneBuns removes the Buns neither in use nor kept to fall back on.
func pruneBuns(s bunState) {
	keep := map[string]bool{s.Current: true, s.Previous: true}
	if s.Previous == "" {
		keep[BunVersion] = true
	}
	es, _ := os.ReadDir(bunRoot())
	for _, e := range es {
		if e.IsDir() && bunVersionRe.MatchString(e.Name()) && !keep[e.Name()] {
			_ = os.RemoveAll(filepath.Join(bunRoot(), e.Name()))
		}
	}
}

// KeepBunUpdated looks for a newer Bun a little after magpie starts, then
// every bunEvery, while there are plugins to run on it. One this magpie
// has outgrown is replaced at once: until it is, no page's service runs,
// and what asks HasBun first leaves the plugins alone.
func KeepBunUpdated(ctx context.Context) {
	replaceOutgrownBun(ctx)
	t := time.NewTimer(2 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		replaceOutgrownBun(ctx) // again, when the first download failed
		if len(Load().Plugins) == 0 || !HasBun() {
			t.Reset(bunEvery)
			continue
		}
		if wait := time.Until(readBunState().Release.RetryAt); wait > 0 {
			t.Reset(wait)
			continue
		}
		// no bound on the whole: a slow download still moving
		// finishes, and one that stops sending is ended by
		// downloadStall (#5572)
		wait := bunEvery
		if _, err := CheckBun(ctx); err != nil {
			cache := readBunState().Release
			retry := time.Until(cache.RetryAt)
			wait = max(wait, retry)
			// Report the first refusal and every unrelated error.
			if retry <= 0 || cache.Delay == 2*bunEvery {
				log.Printf("plugins: looking for a newer Bun: %s", err)
			}
		}
		t.Reset(wait)
	}
}

// replaceOutgrownBun downloads BunVersion when there are plugins to run
// and only Buns older than it here (bunOutgrown).
func replaceOutgrownBun(ctx context.Context) {
	if len(Load().Plugins) == 0 || !bunOutgrown() {
		return
	}
	// run logs how the download went
	_, _ = Bun(ctx)
}

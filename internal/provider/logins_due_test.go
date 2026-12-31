package provider

import (
	"bytes"
	"os"
	"sync"
	"testing"
	"time"
)

// #1665: rememberLogins took loginsMu, and with it made and locked
// logins.json.lock, before it looked whether 30 seconds had passed since
// its last look: every list of accounts did, ~370 times in a Windows
// start's first 25s, each a file an antivirus' filter driver works on.
// A look that isn't due takes no lock: it returns while another holds it.
func TestRememberLoginsNotDueTakesNoLock(t *testing.T) {
	signIn(t)
	rememberLogins(true) // a look, just now

	loginsMu.Lock() // another, writing logins.json
	done := make(chan struct{})
	go func() {
		for range 100 {
			rememberLogins(false)
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		loginsMu.Unlock()
		<-done
		t.Fatal("a look not due waited for logins.json's lock")
	}
	loginsMu.Unlock()

	// due again, it looks
	loginsSeenAt.Store(time.Now().Add(-31 * time.Second).UnixNano())
	rememberLogins(false)
	if loginsLookDue() {
		t.Fatal("a due look didn't look")
	}
}

// #11887: an expired look used to open and lock logins.json.lock even
// when the agent was still on the very same credentials.
func TestDueLookLocksOnlyForAChange(t *testing.T) {
	home := signIn(t)
	rememberLogins(true)
	raw, mod := seenAgo(t, time.Minute)
	locks := countLoginLocks(t)
	loginsSeenAt.Store(0)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range 12 {
		wg.Go(func() {
			<-start
			rememberLogins(false)
		})
	}
	close(start)
	wg.Wait()
	if got := locks.Load(); got != 0 || loginsSeenAt.Load() == 0 || !loginsUnchanged(t, raw, mod) {
		t.Fatalf("unchanged sign-in: %d locks, last look %d", got, loginsSeenAt.Load())
	}

	codexSignIn(t, home, "me@example.com", "r-refreshed")
	loginsSeenAt.Store(0)
	rememberLogins(false)
	b, err := os.ReadFile(loginsPath())
	if err != nil || locks.Load() != 1 || !bytes.Contains(b, []byte("r-refreshed")) {
		t.Fatalf("refreshed sign-in: %d locks, read error %v", locks.Load(), err)
	}
}

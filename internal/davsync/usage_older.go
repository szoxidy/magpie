package davsync

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/backup"
	"github.com/yetone/magpie/internal/edit"
	"github.com/yetone/magpie/internal/usage"
)

// The days before the window (usage.SharedDays): how long this computer
// keeps its own on the server (Config.UsageDays), and the others', read for
// as long as their computers keep them there (#8034, #11423).

// AllUsageDays is Config.UsageDays' every day this computer has.
const AllUsageDays = -1

// UsageDaysChoices are the days SetUsageDays takes.
var UsageDaysChoices = []int{usage.SharedDays, 365, AllUsageDays}

func (c Config) usageDays() int {
	if c.UsageDays == AllUsageDays || c.UsageDays > usage.SharedDays {
		return c.UsageDays
	}
	return usage.SharedDays
}

// keepUsageFrom is the first of this computer's days kept on the server.
func (c Config) keepUsageFrom(today time.Time) string {
	n := c.usageDays()
	if n == AllUsageDays {
		return "0000-00-00"
	}
	return today.AddDate(0, 0, 1-n).Format(time.DateOnly)
}

// SetUsageDays sets how many of this computer's days of usage stay on the
// server, one of UsageDaysChoices. More, and the next shares put the days
// the server doesn't have; fewer, and they take this computer's own past
// them away. The history on this computer stays either way.
func SetUsageDays(days int) error {
	if !slices.Contains(UsageDaysChoices, days) {
		return fmt.Errorf("usage is kept on the server for 90 or 365 days, or all of it, not %d", days)
	}
	return locked(func() error {
		c, ok := Load()
		if !ok {
			return ErrOff
		}
		c.UsageDays = days
		if days == usage.SharedDays {
			c.UsageDays = 0
		}
		b, err := json.MarshalIndent(c, "", "  ")
		if err != nil {
			return err
		}
		if err := edit.WriteAtomic(path("sync.json"), b); err != nil {
			return err
		}
		return os.Chmod(path("sync.json"), 0o600)
	})
}

// A share does this much of the days before the window and leaves the rest
// to the next, so that years of them don't make one long sync, nor more
// changes than GitHub takes in an hour (a file is a commit there).
var (
	olderReads  = 300
	olderWrites = 100
	olderFor    = 30 * time.Second // each way
)

// olderFault is a share whose days before the window alone went wrong.
type olderFault struct{ error }

func (f olderFault) Unwrap() error { return f.error }

// removePast takes this computer's days it no longer keeps off the server.
// One that won't go is tried again at the next share.
func removePast(ctx context.Context, fs files, past []string) {
	slices.Sort(past)
	for _, f := range past[:min(len(past), olderWrites)] {
		if fs.remove(ctx, f) != nil {
			return
		}
	}
}

// unread marks a file in usageState.Got that can't be used at the version
// it is followed by: sealed with another passphrase, or named for another.
const unread = "!"

// takeOlder brings the others' days before the window in, the newest first.
// One that doesn't open is left out and not asked for again until it
// changes: it may be from before the passphrase was another, which is no
// reason to hold back the days that open.
func takeOlder(ctx context.Context, c Config, u *usageState, fs files, listed map[string]string, older []string, here map[string]bool) error {
	key := func(f string) string { // the day, then whose
		who, day, _ := usageName(f)
		return day + who
	}
	slices.SortFunc(older, func(a, b string) int { return cmp.Compare(key(b), key(a)) })
	until := time.Now().Add(olderFor)
	reads, failed := 0, 0
	var fault error
	for _, f := range older {
		ver := listed[f]
		who, day, _ := usageName(f)
		if got, ok := u.Got[f]; ok && (got == unread+ver || got == ver && here[who+"/"+day]) {
			continue
		}
		if reads == olderReads || failed == 3 || time.Now().After(until) || ctx.Err() != nil {
			break
		}
		reads++
		sealed, err := fs.read(ctx, f)
		if err != nil {
			failed++
			if fault == nil {
				fault = err
			}
			continue
		}
		var d usage.SharedDay
		plain, err := openSealed(sealed, f, c.Passphrase)
		if err == nil {
			err = json.Unmarshal(plain, &d)
		}
		if err != nil || d.Computer != who || d.Day != day {
			u.Got[f] = unread + ver
			continue
		}
		if err := usage.KeepShared(d); err != nil {
			return errors.Join(fault, err)
		}
		u.Got[f] = ver
	}
	return fault
}

// inPart is what Sent has for a day before the window that was put while it
// still went on, and never since: the one there lacks calls.
const inPart = "in part"

// putOlder checks for calls recovered since an older day was shared
// (#11717). Once after upgrade, once a day and on Sync now, not at every
// 15-minute poll. The server listing also tells us of a missing day.
func putOlder(ctx context.Context, c Config, u *usageState, fs files, d usage.SharedDay, keep, from string, own map[string]string) error {
	if keep >= from {
		u.Back, u.Before, u.Reviewed = "", "", ""
		return nil
	}
	if u.Back != "" && u.Back <= keep && u.Reviewed == from {
		complete := true
		for day, sent := range u.Sent {
			if day >= keep && day < from && (own[day] == "" || sent == "there" || sent == inPart) {
				complete = false
				break
			}
		}
		if complete {
			u.Back = keep
			return nil
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	u.Back = ""
	start, err := time.ParseInLocation(time.DateOnly, keep, time.Local)
	if err != nil { // every day
		start = time.Date(2000, 1, 1, 0, 0, 0, 0, time.Local)
	}
	if f := usage.WholeLog(start); f != nil {
		return f
	}
	days, _ := usage.OwnDays(start)
	served := usage.ServedDays(start)
	for day := range served {
		if _, ok := days[day]; !ok {
			days[day] = []usage.SharedCall{}
		}
	}
	// No local rows to send: let the next daily check or Sync now find
	// them. Leaving a missing file or a legacy marker here would rebuild
	// the entire history every 15 minutes.
	for day, sent := range u.Sent {
		if day >= keep && day < from && (own[day] == "" || sent == "there" || sent == inPart) {
			if _, ok := days[day]; !ok {
				delete(u.Sent, day)
			}
		}
	}
	var older []string
	for day := range days {
		if day >= keep && day < from && (u.Before == "" || day < u.Before) {
			older = append(older, day)
		}
	}
	slices.SortFunc(older, func(a, b string) int { return strings.Compare(b, a) })
	until := time.Now().Add(olderFor)
	done := 0
	var fault error
	defer func() {
		if fault != nil {
			u.Before = "" // the next check includes failed days too
		}
	}()
	for _, day := range older {
		if done >= olderWrites || time.Now().After(until) || ctx.Err() != nil {
			return fault
		}
		// A renamed computer, a repo no longer mounted or a session no
		// longer readable must not replace a more complete day.
		count := "calls:" + strconv.Itoa(len(days[day]))
		sent, file := u.Sent[day], own[day]
		if file != "" && sent == count {
			u.Before = day
			continue
		}
		d.Day, d.Calls, d.Served = day, days[day], served[day]
		plain, err := json.Marshal(d)
		if err != nil {
			return err
		}
		if file == "" || sent != sum(plain) {
			done++
			stored, err := repairOlder(ctx, c, fs, d, file, plain)
			if err != nil {
				if fault == nil {
					fault = err
				}
				continue // try the other days too
			}
			if !stored {
				// The local rows didn't cover the old day. Don't remember
				// their count as sent: recovery may replace a row in place.
				delete(u.Sent, day)
				u.Before = day
				continue
			}
		}
		u.Sent[day], u.Before = count, day
	}
	u.Before = ""
	if fault == nil {
		u.Back, u.Reviewed = keep, from
	}
	return fault
}

// repairOlder replaces a readable day only with a more complete one.
// The local served-id list expires after the recent window. Its older
// entries on the server still keep reported copies from counting twice.
func repairOlder(ctx context.Context, c Config, fs files, d usage.SharedDay, file string, plain []byte) (bool, error) {
	if file != "" {
		sealed, err := fs.read(ctx, file)
		if err != nil {
			return false, err
		}
		opened, err := unseal(sealed, c.Passphrase)
		if err == nil {
			var old usage.SharedDay
			if err := json.Unmarshal(opened, &old); err != nil {
				return false, err
			}
			if old.Day != d.Day || old.Computer != d.Computer {
				return false, fmt.Errorf("usage day does not match %s", file)
			}
			if len(old.Calls) >= len(d.Calls) {
				return true, nil
			}
			// More rows need not include all of the old ones: an agent's
			// sessions may be unreadable while gateway calls reappear.
			if !includesCalls(d.Calls, old.Calls) {
				return false, nil
			}
			if len(old.Served) > 0 {
				d.Served = append(d.Served, old.Served...)
				slices.Sort(d.Served)
				d.Served = slices.Compact(d.Served)
				plain, err = json.Marshal(d)
				if err != nil {
					return false, err
				}
			}
		} else if !errors.Is(err, backup.ErrPassphrase) {
			return false, err
		}
	}
	err := writeSealed(ctx, fs, d.Computer+"-"+d.Day+usageExt, plain, c.Passphrase)
	return err == nil, err
}

// Calls can share a timestamp, have no request id and change order when
// a session file reappears. Each old row must still have its own match.
func includesCalls(now, old []usage.SharedCall) bool {
	type identity struct {
		at                             int64
		request, agent, session, model string
		input, output                  int
	}
	key := func(c usage.SharedCall) identity {
		return identity{c.Time.UnixNano(), c.RequestID, c.Agent, c.Session, c.Model, c.Input, c.Output}
	}
	need := make(map[identity]int, len(old))
	for _, c := range old {
		need[key(c)]++
	}
	for _, c := range now {
		k := key(c)
		if n := need[k]; n == 1 {
			delete(need, k)
		} else if n > 1 {
			need[k]--
		}
	}
	return len(need) == 0
}

package gateway

import (
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/provider"
)

// Kiro spends an account's plan credits first, then its trial's, and the
// plan's end at the month's reset while a trial's run a year. Its plugin
// says a month used up with a trial left goes on on credits
// (plugin.UsageWindow.Credits): that account is asked after every account
// of the provider with plan credits left, under any routing but the
// user's pick, and before those with nothing left; the trace says why.
// Before, the plugin set the month aside, and an account at 100% of its
// month spending its trial was asked first in its listed place while
// eleven accounts' plan credits went unspent toward their reset.
func TestPluginCreditsAfterTheOthers(t *testing.T) {
	fresh(t)
	forgetRouting()
	now := time.Now()
	reset := now.Add(12 * 24 * time.Hour).UTC().Format(time.RFC3339)
	month := func(used float64, credits bool) string {
		w := `{"name":"Credits","used":` + ftoa(used) + `,"amount":` + ftoa(used*9.16) + `,"limit":916,"unit":"credits","span":2592000,"resetsAt":"` + reset + `"`
		if credits {
			w += `,"aside":true,"credits":true`
		}
		return w + `}`
	}
	trial := func(used float64) string {
		return `{"name":"Trial credits","used":` + ftoa(used) + `,"amount":` + ftoa(used*5) + `,"limit":500,"unit":"credits","aside":true}`
	}
	usage := func(ws ...string) provider.Allowance {
		b := `{"windows":[`
		for i, w := range ws {
			if i > 0 {
				b += ","
			}
			b += w
		}
		return provider.PluginAllowanceForTest([]byte(b+`]}`), now)
	}
	al := map[string]provider.Allowance{
		"trial@kiro": usage(month(100, true), trial(80.84)), // its month spent, on its trial
		"spent@kiro": usage(month(100, false), trial(100)),  // nothing left
		"plan@kiro":  usage(month(0, false), trial(0)),      // its month untouched
		"half@kiro":  usage(month(48, false), trial(0)),
	}
	old := allowances
	defer func() { allowances = old }()
	allowances = func(agent string) map[string]provider.Allowance {
		if agent != "plugin:kiro" {
			return nil
		}
		return al
	}
	acct := func(u string) candidate {
		return candidate{p: provider.Provider{ID: "kiro", Account: &provider.Account{Agent: "plugin:kiro", User: u}}, model: "claude-sonnet-4.5", rest: "kiro#" + u}
	}
	if a := al["trial@kiro"]; !a.OnCredits() {
		t.Fatalf("a month spent with credits to go on on is not on them: %+v", a)
	}
	if c := acct("trial@kiro"); !c.full(now).IsZero() {
		t.Fatal("an account on its trial is taken for used up")
	}
	order := func(routing string, users ...string) []string {
		t.Helper()
		var cs []candidate
		for _, u := range users {
			c := acct(u)
			c.p.Routing = routing
			cs = append(cs, c)
		}
		p := provider.Provider{ID: "kiro", Routing: routing}
		out, wg := weigh(p, cs, "claude-sonnet-4.5", provider.Chat)
		var got []string
		for _, c := range out {
			got = append(got, c.p.Account.User)
		}
		if routing != provider.Manual {
			w := weighed(acct("trial@kiro"), p, wg, false, provider.Chat)
			if !w.Credits || !w.CreditsLast {
				t.Fatalf("%q: the trial's account is told %+v", routing, w)
			}
		}
		return got
	}
	for _, routing := range []string{"", provider.Ordered, provider.Drain, provider.FreeFirst} {
		got := order(routing, "trial@kiro", "spent@kiro", "plan@kiro", "half@kiro")
		if i := slices.Index(got, "trial@kiro"); i != 2 || got[3] != "spent@kiro" {
			t.Fatalf("%q: order %v, want the two with plan credits first, then the trial's, then the spent", routing, got)
		}
	}
	// A trial starts only at 100%. Ranking the last plan credits behind
	// an account already on its trial kept the plan there forever (#11903).
	bonus := func(end time.Time) string {
		return `{"name":"Holiday credits","unit":"credits","limit":10000,"used":0,"aside":true,"runsOut":10000,"runsOutAt":"` + end.UTC().Format(time.RFC3339) + `"}`
	}
	for _, used := range []float64{98, 99.87, 99.99} {
		al["almost"] = usage(month(used, false), bonus(now.Add(60*24*time.Hour)))
		for _, routing := range []string{"", provider.Rotate, provider.LeastUsed, provider.Pace, provider.Weighted, provider.FreeFirst, provider.Fastest} {
			got := order(routing, "trial@kiro", "spent@kiro", "almost")
			if !slices.Equal(got, []string{"almost", "trial@kiro", "spent@kiro"}) {
				t.Errorf("%q at %v%%: order %v", routing, used, got)
			}
		}
	}
	al["almost"] = usage(month(99, false), trial(0))
	if got := order(provider.Rotate, "trial@kiro", "almost"); got[0] != "almost" {
		t.Errorf("unspent trial without expiry: %v", got)
	}
	for _, a := range []provider.Allowance{
		usage(month(99, false)),
		usage(month(99, false), trial(100)),
		usage(month(99, false), bonus(now.Add(-time.Hour))),
		usage(month(100, false), trial(0)),
		usage(month(99, false), trial(0), `{"name":"Daily","used":100,"resetsAt":"`+reset+`"}`),
	} {
		al["spent"] = a
		if got := order(provider.Rotate, "spent", "trial@kiro"); got[0] != "trial@kiro" {
			t.Errorf("spent account before the trial: %v", a)
		}
	}
	// with no plan credits left anywhere the trial is spent first
	if got := order(provider.Ordered, "spent@kiro", "trial@kiro"); got[0] != "trial@kiro" {
		t.Fatalf("order %v, want the trial's before the spent", got)
	}
	// the account the user picked stays where they put it
	if got := order(provider.Manual, "trial@kiro", "plan@kiro"); got[0] != "trial@kiro" {
		t.Fatalf("manual order %v", got)
	}
}

func ftoa(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

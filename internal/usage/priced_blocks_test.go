package usage

import (
	"strconv"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/catalog"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
	"github.com/yetone/magpie/internal/testenv"
)

func TestRequestPageAppendDoesNotRepriceHistory(t *testing.T) {
	settleLogClock(t)
	holdClock(t, time.Date(2026, 9, 30, 12, 0, 0, 0, time.Local))
	for _, n := range []int{10, logBlockRows - 1, 8000} {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			pageHome(t)
			historyLog(t, n)
			// Count the blocks the page prices, not allocations by every
			// goroutine in the process. The cold read must see them all.
			priced := 0
			blockPricing = func() { priced++ }
			t.Cleanup(func() { blockPricing = nil })
			page := QueryPage(All, Filter{}, 0, 100)
			if want := (n + logBlockRows - 1) / logBlockRows; priced < want || page.Total != n {
				t.Fatalf("cold page: %d blocks priced, %d rows, want at least %d and %d", priced, page.Total, want, n)
			}
			// Only the tail changes, including when one append fills a
			// block and the next starts a new one.
			for i := 1; i <= 3; i++ {
				priced = 0
				Append(Record{Agent: "codex", Provider: "relay", Model: "m", Input: 1, Status: 200})
				page = QueryPage(All, Filter{}, 0, 100)
				if priced != 1 || page.Total != n+i {
					t.Fatalf("append %d: %d blocks priced, %d rows, want 1 and %d", i, priced, page.Total, n+i)
				}
			}
			for _, period := range []Period{All, Today, Week} {
				got := QueryPage(period, Filter{}, 0, 100)
				want := pageFromLedger(period, Filter{}, 0, 100, LedgerOf(period, Filter{}))
				equalPage(t, got, want)
			}
		})
	}
}

func TestRequestPageRepricesGatewayBlocks(t *testing.T) {
	pageHome(t)
	s := settings.Load()
	s.ModelPrices = map[string]settings.ModelPrice{"*/m": {Input: new(2.0), Output: new(8.0), CacheRead: new(0.0), CacheWrite: new(0.0)}}
	if err := settings.Save(s); err != nil {
		t.Fatal(err)
	}
	Append(Record{Agent: "codex", Provider: "relay", Model: "m", Input: 1000000, Status: 200})
	if got := QueryPage(All, Filter{}, 0, 100).Sum.Cost; got != 2 {
		t.Fatal(got)
	}
	s.ModelPrices["*/m"] = settings.ModelPrice{Input: new(4.0), Output: new(8.0), CacheRead: new(0.0), CacheWrite: new(0.0)}
	if err := settings.Save(s); err != nil {
		t.Fatal(err)
	}
	if got := QueryPage(All, Filter{}, 0, 100).Sum.Cost; got != 4 {
		t.Fatal(got)
	}
}

func TestRequestPageInvalidatesLivePrice(t *testing.T) {
	pageHome(t)
	p := provider.Provider{ID: "cline-relay", Chat: "https://api.cline.bot/v1", Key: "x", Catalog: "openai"}
	if err := provider.Save(p); err != nil {
		t.Fatal(err)
	}
	Append(Record{Time: time.Now(), Agent: "codex", Provider: p.ID, Model: "m", Input: 1000000, Status: 200})
	if err := catalog.SaveLive(p.ID, p.Chat, []catalog.Model{{ID: "m", Free: false}}); err != nil {
		t.Fatal(err)
	}
	if got := QueryPage(All, Filter{}, 0, 100).Sum.Cost; got == 0 {
		t.Fatal("need paid baseline")
	}
	if err := catalog.SaveLive(p.ID, p.Chat, []catalog.Model{{ID: "m", Free: true}}); err != nil {
		t.Fatal(err)
	}
	if got := QueryPage(All, Filter{}, 0, 100).Sum.Cost; got != 0 {
		t.Fatal(got)
	}
}

func BenchmarkRequestPageAfterAppend(b *testing.B) {
	settleLogClock(b)
	testenv.SetHome(b, b.TempDir())
	b.Setenv("XDG_CONFIG_HOME", b.TempDir())
	b.Setenv("XDG_CACHE_HOME", b.TempDir())
	historyLog(b, 100000)
	QueryPage(All, Filter{}, 0, 100)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		Append(Record{Agent: "codex", Provider: "relay", Model: "m", Input: 1, Status: 200})
		QueryPage(All, Filter{}, 0, 100)
	}
}

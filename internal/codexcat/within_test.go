package codexcat

import (
	"encoding/json"
	"testing"

	"github.com/tidwall/gjson"
	"github.com/yetone/magpie/internal/catalog"
)

func catalogJSON(t *testing.T, es []any) string {
	t.Helper()
	b, err := json.Marshal(es)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestWithinTierKeepsOtherKeysCatalog(t *testing.T) {
	var own map[string]any
	if err := json.Unmarshal([]byte(`{"service_tiers":[{"id":"priority"},{"id":"ultrafast"}],"additional_speed_tiers":["fast"]}`), &own); err != nil {
		t.Fatal(err)
	}
	other := own["service_tiers"].([]any)
	WithinTier("priority", own)
	if got := gjson.Parse(catalogJSON(t, []any{own})); got.Get("0.service_tiers.#.id").Raw != `["priority"]` || got.Get("0.additional_speed_tiers").Raw != `["fast"]` {
		t.Fatal(got)
	}
	WithinTier("default", own)
	if got := gjson.Parse(catalogJSON(t, []any{own})); got.Get("0.service_tiers").Raw != "[]" || got.Get("0.additional_speed_tiers").Raw != "[]" {
		t.Fatal(got)
	}
	if got := gjson.Parse(catalogJSON(t, other)).Get("#.id").Raw; got != `["priority","ultrafast"]` {
		t.Errorf("another key sees %s", got)
	}
}

// The picker of a Codex on a gateway key offers the levels the key may use
// (Yi_timeL on X), for OpenAI's own entries and for magpie's, Ultra among
// them, and starts at one of them. An open range changes nothing.
func TestWithinAKeysLevels(t *testing.T) {
	own := `{"slug":"gpt-6","default_reasoning_level":"xhigh","supported_reasoning_levels":[{"effort":"low","description":"L"},{"effort":"medium","description":"M"},{"effort":"xhigh","description":"X"},{"effort":"ultra","description":"U"}]}`
	entries := func() []any {
		var m map[string]any
		if err := json.Unmarshal([]byte(own), &m); err != nil {
			t.Fatal(err)
		}
		def := "high"
		return []any{m,
			&model{Slug: "ds/big", DefaultEffort: &def, Efforts: []level{{Effort: "low"}, {Effort: "high"}, {Effort: "max"}}},
			&model{Slug: "ds/plain"},
			map[string]any{"slug": "bare"}}
	}
	open := entries()
	Within(open, catalog.EffortRange{})
	if catalogJSON(t, open) != catalogJSON(t, entries()) {
		t.Fatalf("an open range changed the list: %s", catalogJSON(t, open))
	}
	for _, c := range []struct {
		r                          catalog.EffortRange
		own, ownDef, ours, oursDef string
	}{
		{catalog.EffortRange{Max: "medium"}, `["low","medium"]`, "medium", `["low"]`, "low"},
		{catalog.EffortRange{Min: "xhigh"}, `["xhigh","ultra"]`, "xhigh", `["max"]`, "max"},
		{catalog.EffortRange{Min: "low", Max: "xhigh"}, `["low","medium","xhigh"]`, "xhigh", `["low","high"]`, "high"},
	} {
		es := entries()
		Within(es, c.r)
		got := gjson.Parse(catalogJSON(t, es))
		for i, want := range [][2]string{{c.own, c.ownDef}, {c.ours, c.oursDef}} {
			e := got.Get([]string{"0", "1"}[i])
			if l, d := e.Get("supported_reasoning_levels.#.effort").Raw, e.Get("default_reasoning_level").String(); l != want[0] || d != want[1] {
				t.Errorf("%+v, %s: %s at %s, want %s at %s", c.r, e.Get("slug"), l, d, want[0], want[1])
			}
		}
		if got.Get("0.supported_reasoning_levels.0.description").String() == "" {
			t.Errorf("a level lost its description: %s", got.Get("0"))
		}
		if d := got.Get("2.default_reasoning_level"); d.String() != "" || got.Get("3").Raw != `{"slug":"bare"}` {
			t.Errorf("an entry with no levels was given some: %s", got)
		}
	}
}

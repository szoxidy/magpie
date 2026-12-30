package codexcat

import (
	"github.com/yetone/magpie/internal/catalog"
	"github.com/yetone/magpie/internal/settings"
)

// Within leaves entries, Codex's own and magpie's, the levels a gateway key's
// range lets it use (access.Key.EffortMax): the ones Codex's picker offers,
// Ultra and Persistent among them, and the one a session starts at. An entry
// that lists none stays so.
func Within(entries []any, held catalog.EffortRange) {
	if held.Open() {
		return
	}
	for _, e := range entries {
		switch o := e.(type) {
		case map[string]any:
			listed, _ := o["supported_reasoning_levels"].([]any)
			named := func(l any) string {
				m, _ := l.(map[string]any)
				ef, _ := m["effort"].(string)
				return ef
			}
			efforts := make([]string, len(listed))
			for i, l := range listed {
				efforts[i] = named(l)
			}
			of := held.Of(efforts)
			if len(of) < len(listed) {
				o["supported_reasoning_levels"] = listedIn(listed, of, named)
			}
			if d, _ := o["default_reasoning_level"].(string); d != "" {
				o["default_reasoning_level"] = held.Fit(d, efforts)
			}
		case *model:
			efforts := make([]string, len(o.Efforts))
			for i, l := range o.Efforts {
				efforts[i] = l.Effort
			}
			of := held.Of(efforts)
			if len(of) < len(o.Efforts) {
				o.Efforts = listedIn(o.Efforts, of, func(l level) string { return l.Effort })
			}
			if o.DefaultEffort != nil {
				d := held.Fit(*o.DefaultEffort, efforts)
				o.DefaultEffort = &d
			}
		}
	}
}

// WithinTier keeps the speeds a key can use on Codex entries and
// /v1/models rows. Ultrafast can fall back to priority. The source
// slices can belong to a cached catalog shared by other callers.
func WithinTier(set string, entries ...any) {
	var ids, speeds []string
	switch set {
	case settings.CodexTierStandard:
	case "priority":
		ids, speeds = []string{"priority"}, []string{"fast"}
	default:
		return
	}
	for _, entry := range entries {
		switch e := entry.(type) {
		case *model:
			e.Tiers = listedIn(e.Tiers, ids, func(t tier) string { return t.ID })
			e.SpeedTiers = listedIn(e.SpeedTiers, speeds, func(s string) string { return s })
		case map[string]any:
			if ts, ok := e["service_tiers"].([]any); ok {
				e["service_tiers"] = listedIn(ts, ids, func(v any) string {
					if t, ok := v.(tier); ok { // /v1/models
						return t.ID
					}
					m, _ := v.(map[string]any)
					id, _ := m["id"].(string)
					return id
				})
			}
			if ss, ok := e["additional_speed_tiers"].([]any); ok {
				e["additional_speed_tiers"] = listedIn(ss, speeds, func(v any) string {
					s, _ := v.(string)
					return s
				})
			}
		}
	}
}

// listedIn are the listed whose name is allowed.
func listedIn[L any](listed []L, allowed []string, named func(L) string) []L {
	kept := make([]L, 0, len(allowed))
	for _, l := range listed {
		for _, e := range allowed {
			if named(l) == e {
				kept = append(kept, l)
				break
			}
		}
	}
	return kept
}

package gateway

import (
	"cmp"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/tidwall/gjson"
	"github.com/yetone/magpie/internal/catalog"
	"github.com/yetone/magpie/internal/provider"
)

// Alma asks DeepSeek to stop thinking on Chat with thinking.type=disabled.
// An effort-only member offering "none" gets reasoning_effort="none" without
// a stray thinking field, across auto groups, custom groups and direct calls,
// while explicit efforts keep priority (#11979).
func TestChatDisabledAtGroupMember(t *testing.T) {
	fresh(t)
	const model = "deepseek-v4.1-flash"
	up := thinkVendor(t, provider.Provider{ID: "relay"}, model, []string{"none", "low", "high", "max"})
	if err := provider.SetAutoGroupsOfOne(true); err != nil {
		t.Fatal(err)
	}
	if err := provider.SaveGroup(provider.Group{ID: "mine", Name: "Mine", Members: []string{"relay/" + model}, Routing: provider.Ordered}); err != nil {
		t.Fatal(err)
	}
	s := New()
	const chat = "/v1/chat/completions"
	const messages = `"messages":[{"role":"user","content":"37 x 41"}]`
	for _, ref := range []string{"auto/" + model, "group/mine", "relay/" + model} {
		for _, stream := range []bool{true, false} {
			for _, c := range []struct {
				path, fields, wantEffort string
				wantNoThinking           bool
			}{
				{chat, messages + `,"thinking":{"type":"disabled"}`, "none", true},
				{chat, messages + `,"reasoning_effort":"none"`, "none", true},
				{chat, messages + `,"thinking":{"type":"enabled"}`, "", false},
				{chat, messages, "", false},
				{chat, messages + `,"thinking":"disabled"`, "", false},
				{chat, messages + `,"thinking":{"type":false}`, "", false},
				{chat, messages + `,"metadata":{"thinking":{"type":"disabled"}}`, "", false},
				{chat, messages + `,"extra_body":{"thinking":{"type":"disabled"}}`, "", false},
				{chat, messages + `,"thinking":{"type":"disabled"},"reasoning_effort":"high"`, "high", false},
				{chat, messages + `,"thinking":{"type":"disabled"},"reasoning":{"effort":"low"}`, "low", false},
				{chat, messages + `,"thinking":{"type":"disabled"},"output_config":{"effort":"high"}`, "high", false},
				{"/v1/messages", messages + `,"max_tokens":100,"thinking":{"type":"disabled"}`, "none", true},
				{"/v1/responses", `"input":"37 x 41","reasoning":{"effort":"none"}`, "none", true},
			} {
				n := up.count()
				body := fmt.Sprintf(`{"model":%q,"stream":%t,%s}`, ref, stream, c.fields)
				route := postProto(t, s, c.path, body)
				got := up.last()
				gotEffort := cmp.Or(
					gjson.Get(got, "reasoning_effort").String(),
					gjson.Get(got, "reasoning.effort").String(),
					gjson.Get(got, "output_config.effort").String(),
				)
				if up.count() != n+1 || gjson.Get(got, "model").String() != model || gotEffort != c.wantEffort {
					t.Errorf("%s %s: want effort %q, sent %s", c.path, body, c.wantEffort, got)
				}
				if c.path == chat && c.wantNoThinking && gjson.Get(got, "thinking").Exists() {
					t.Errorf("%s: effort-only member received stray thinking field: %s", body, got)
				}
				if c.path == chat && route.Effort != c.wantEffort {
					t.Errorf("%s logged effort %q, want %q", body, route.Effort, c.wantEffort)
				}
			}
		}
	}
}

// Native thinking-switch Chat upstreams (e.g. DeepSeek preset, Kimi preset)
// and Chat upstreams without a "none" level keep thinking.type=disabled,
// whereas effort-only relays listing "none" receive reasoning_effort="none".
func TestChatDisabledNativeVsEffortOnly(t *testing.T) {
	fresh(t)
	const model = "deepseek-v4.1-flash"
	nativeDS := thinkVendor(t, provider.Provider{ID: "ds", Preset: "deepseek"}, model, []string{"none", "low", "high"})
	noNone := thinkVendor(t, provider.Provider{ID: "legacy"}, model, []string{"low", "high"})
	effortOnly := thinkVendor(t, provider.Provider{ID: "relay"}, model, []string{"none", "low", "high"})

	s := New()
	const reqFmt = `{"model":%q,"stream":true,"messages":[{"role":"user","content":"37 x 41"}],"thinking":{"type":"disabled"}}`

	for _, tc := range []struct {
		name string
		ref  string
		last func() string
	}{
		{"native deepseek preset", "ds/" + model, nativeDS.last},
		{"relay without none level", "legacy/" + model, noNone.last},
	} {
		rt := postProto(t, s, "/v1/chat/completions", fmt.Sprintf(reqFmt, tc.ref))
		got := tc.last()
		if gjson.Get(got, "thinking.type").String() != "disabled" || gjson.Get(got, "reasoning_effort").Exists() {
			t.Errorf("%s: want native thinking.type=disabled alone, sent %s", tc.name, got)
		}
		if rt.Effort != "none" {
			t.Errorf("%s: logged effort %q, want none", tc.name, rt.Effort)
		}
	}

	rt := postProto(t, s, "/v1/chat/completions", fmt.Sprintf(reqFmt, "relay/"+model))
	got := effortOnly.last()
	if gjson.Get(got, "reasoning_effort").String() != "none" || gjson.Get(got, "thinking").Exists() {
		t.Errorf("effort-only relay: want reasoning_effort=none without thinking, sent %s", got)
	}
	if rt.Effort != "none" {
		t.Errorf("effort-only relay: logged effort %q, want none", rt.Effort)
	}
}

// A member fixed at a non-none level replaces thinking.type=disabled with that
// effort (even on a native DeepSeek preset). Mandatory-reasoning 400 retries
// strip thinking.type=disabled and reasoning_effort=none, and off-refusal
// retries fall back to the model's lowest reasoning level.
func TestChatDisabledFixedAndRetry(t *testing.T) {
	const model = "deepseek-v4.1-flash"

	t.Run("fixed member effort overrides thinking disabled", func(t *testing.T) {
		fresh(t)
		nativeDS := thinkVendor(t, provider.Provider{ID: "ds", Preset: "deepseek"}, model, []string{"none", "low", "high"})
		if err := provider.SaveGroup(provider.Group{
			ID:      "pinned",
			Name:    "Pinned",
			Members: []string{"ds/" + model + ":low"},
			Routing: provider.Ordered,
		}); err != nil {
			t.Fatal(err)
		}
		postProto(t, New(), "/v1/chat/completions", `{"model":"group/pinned","stream":false,"messages":[{"role":"user","content":"hi"}],"thinking":{"type":"disabled"}}`)
		got := nativeDS.last()
		if gjson.Get(got, "reasoning_effort").String() != "low" || gjson.Get(got, "thinking").Exists() {
			t.Fatalf("fixed low on native member: want reasoning_effort=low and no thinking, sent %s", got)
		}
	})

	t.Run("mandatory reasoning retry drops both off fields", func(t *testing.T) {
		fresh(t)
		var mu sync.Mutex
		var seen []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			seen = append(seen, string(b))
			call := len(seen)
			mu.Unlock()
			if call == 1 {
				w.WriteHeader(http.StatusBadRequest)
				io.WriteString(w, `{"error":{"message":"Reasoning is mandatory for this endpoint and cannot be disabled."}}`)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"id":"ok","object":"chat.completion","model":"`+model+`","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
		}))
		t.Cleanup(srv.Close)
		if err := provider.Save(provider.Provider{ID: "ds", Name: "DS", Preset: "deepseek", Chat: srv.URL + "/v1", Key: "k", Models: []string{model}}); err != nil {
			t.Fatal(err)
		}
		if err := catalog.SaveLive("ds", srv.URL+"/v1", []catalog.Model{{ID: model, Efforts: []string{"none", "low", "high"}}}); err != nil {
			t.Fatal(err)
		}
		postProto(t, New(), "/v1/chat/completions", `{"model":"ds/`+model+`","stream":false,"messages":[{"role":"user","content":"hi"}],"thinking":{"type":"disabled"}}`)
		mu.Lock()
		defer mu.Unlock()
		if len(seen) != 2 {
			t.Fatalf("want 2 calls (initial + retry), got %d: %v", len(seen), seen)
		}
		if gjson.Get(seen[1], "thinking").Exists() || gjson.Get(seen[1], "reasoning_effort").Exists() {
			t.Fatalf("mandatory reasoning retry kept off field: %s", seen[1])
		}
	})

	t.Run("off refused retry falls back to low and remembers", func(t *testing.T) {
		fresh(t)
		var mu sync.Mutex
		var seen []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			seen = append(seen, string(b))
			mu.Unlock()
			if gjson.GetBytes(b, "reasoning_effort").String() == "none" {
				w.WriteHeader(http.StatusBadRequest)
				io.WriteString(w, `{"error":{"message":"invalid reasoning_effort: expected one of \"low\"|\"medium\"|\"high\""}}`)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"id":"ok","object":"chat.completion","model":"`+model+`","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
		}))
		t.Cleanup(srv.Close)
		if err := provider.Save(provider.Provider{ID: "relay", Name: "Relay", Chat: srv.URL + "/v1", Key: "k", Models: []string{model}}); err != nil {
			t.Fatal(err)
		}
		if err := catalog.SaveLive("relay", srv.URL+"/v1", []catalog.Model{{ID: model, Efforts: []string{"none", "low", "medium", "high"}}}); err != nil {
			t.Fatal(err)
		}
		s := New()
		req := `{"model":"relay/` + model + `","stream":false,"messages":[{"role":"user","content":"hi"}],"thinking":{"type":"disabled"}}`
		postProto(t, s, "/v1/chat/completions", req)
		postProto(t, s, "/v1/chat/completions", req)
		mu.Lock()
		defer mu.Unlock()
		if len(seen) != 3 {
			t.Fatalf("want 3 calls (none refused, retry low, remembered low), got %d: %v", len(seen), seen)
		}
		for _, idx := range []int{1, 2} {
			if gjson.Get(seen[idx], "reasoning_effort").String() != "low" || gjson.Get(seen[idx], "thinking").Exists() {
				t.Errorf("call %d: want reasoning_effort=low without thinking, sent %s", idx, seen[idx])
			}
		}
	})
}

func TestChatDisabledTranslated(t *testing.T) {
	srv, seen := relayOfEvery(t)
	const model = "deepseek-v4.1-flash"
	for _, c := range []struct {
		p                 provider.Provider
		path, field, want string
	}{
		{provider.Provider{Anthropic: srv.URL}, "/v1/messages", "thinking.type", "disabled"},
		{provider.Provider{Responses: srv.URL + "/v1"}, "/v1/responses", "reasoning.effort", "none"},
	} {
		t.Run(c.field, func(t *testing.T) {
			fresh(t)
			p := c.p
			p.ID, p.Name, p.Key, p.Models = "relay", "Relay", "k", []string{model}
			if err := provider.Save(p); err != nil {
				t.Fatal(err)
			}
			if err := catalog.SaveLive(p.ID, cmp.Or(p.Anthropic, p.Responses), []catalog.Model{{ID: model, Efforts: []string{"none", "low", "high", "max"}}}); err != nil {
				t.Fatal(err)
			}
			s := New()
			for _, stream := range []bool{true, false} {
				body := fmt.Sprintf(`{"model":"relay/%s","stream":%t,"thinking":{"type":"disabled"},"messages":[{"role":"user","content":"37 x 41"}]}`, model, stream)
				postProto(t, s, "/v1/chat/completions", body)
				paths, bodies := seen()
				if len(paths) != 1 || paths[0] != c.path || gjson.Get(bodies[0], c.field).String() != c.want {
					t.Errorf("stream %t: want %s = %s, got %v %v", stream, c.field, c.want, paths, bodies)
				}
			}
		})
	}
}

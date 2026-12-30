package gateway

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tidwall/gjson"

	"github.com/yetone/magpie/internal/plugin"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/testenv"
)

// A plugin's Gemini model (@ai-sdk/google) is tested as the gateway asks
// it: Gemini's generateContent, through the plugin's fetch. Test models
// sent it the body of the plugin's first other API, which Zed's cloud
// read as a Google request and answered 400 "failed to parse Google AI
// request: missing field contents" (Been on Discord: every Gemini model
// failed its test while agents were answered).
func TestPluginGeminiModelTestedOnGenerateContent(t *testing.T) {
	bun := testenv.Bun(t)
	fresh(t)
	t.Setenv("MAGPIE_BUN", bun)
	t.Cleanup(plugin.Settle)

	type seen struct{ path, body string }
	var mu sync.Mutex
	var got []seen
	up := testenv.FakeVendor(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, seen{r.URL.RequestURI(), string(b)})
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		switch {
		case r.URL.Path == "/v1/chat/completions":
			fmt.Fprint(w, `data: {"id":"c","object":"chat.completion.chunk","model":"fake-1","choices":[{"index":0,"delta":{"role":"assistant","content":"hi"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
		case strings.HasPrefix(r.URL.Path, "/v1/models/"):
			fmt.Fprint(w, `data: {"candidates":[{"content":{"role":"model","parts":[{"text":"hi from gemini"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":2}}`+"\n\n")
		default:
			w.WriteHeader(404)
		}
	}))
	defer up.Close()

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	abs, _ := filepath.Abs("../plugin/testdata/fake/index.js")
	if _, err := plugin.Add(ctx, abs); err != nil {
		t.Fatal(err)
	}
	if _, err := plugin.Providers(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := plugin.APIKey(ctx, "fakeco", 0, nil, "k1", plugin.NewAccount); err != nil {
		t.Fatal(err)
	}
	p, err := provider.Find("fakeco")
	if err != nil || !p.IsPlugin() {
		t.Fatalf("Find = %+v, %v", p, err)
	}

	res := p.TestModels(ctx, []string{"fake-gemini", "fake-1"})
	byModel := map[string]provider.Result{}
	for _, r := range res {
		byModel[r.Model] = r
	}
	if r := byModel["fake-gemini"]; !r.OK || r.Protocol != provider.CodeAssist {
		t.Errorf("fake-gemini's test: %+v; want it answered on Code Assist", r)
	}
	if r := byModel["fake-1"]; !r.OK || r.Protocol != provider.Chat {
		t.Errorf("fake-1's test: %+v; want it answered on chat, as before", r)
	}
	mu.Lock()
	defer mu.Unlock()
	var gemini []seen
	for _, s := range got {
		if strings.Contains(s.body, "fake-gemini") || strings.Contains(s.path, "fake-gemini") {
			gemini = append(gemini, s)
		}
	}
	if len(gemini) != 1 {
		t.Fatalf("fake-gemini reached the vendor %d times: %+v", len(gemini), got)
	}
	g := gemini[0]
	if !strings.HasPrefix(g.path, "/v1/models/fake-gemini:streamGenerateContent") || !strings.Contains(g.body, `"contents"`) || strings.Contains(g.body, `"request"`) {
		t.Errorf("fake-gemini's test reached the vendor as %+v; want generateContent's contents, outside Code Assist's envelope", g)
	}
}

// #10871: a CodeAssist-only @ai-sdk/google plugin (like gcp-ai) must pass
// both Provider.Test (the provider card Test button) and Provider.TestModels
// for Gemini thinking models: Test routes CodeAssist through testTranslated
// instead of tinyBody (which returns empty), gives thinking models room past
// 16 tokens (256, with thinkingLevel low on Gemini 3+), never sends a
// thinkingBudget to gemini-helium, and accepts a 200 MAX_TOKENS reply.
func TestPluginGeminiCardTestAndThinkingProbe(t *testing.T) {
	bun := testenv.Bun(t)
	fresh(t)
	t.Setenv("MAGPIE_BUN", bun)
	t.Cleanup(plugin.Settle)

	type seen struct{ path, body string }
	var mu sync.Mutex
	var got []seen
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, seen{r.URL.RequestURI(), string(b)})
		mu.Unlock()
		if !strings.Contains(r.URL.Path, ":streamGenerateContent") {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprintf(w, `{"error":{"code":404,"message":"unexpected path %s"}}`, r.URL.Path)
			return
		}
		if strings.Contains(r.URL.Path, "gemini-helium") && strings.Contains(string(b), "thinkingBudget") {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":{"code":400,"message":"Thinking budget is not supported for this model. Use thinking level instead."}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if strings.Contains(r.URL.Path, "gemini-3.8-flash") {
			// Even an empty MAX_TOKENS 200 SSE answer is accepted by the probe.
			fmt.Fprint(w, `data: {"candidates":[{"finishReason":"MAX_TOKENS"}],"usageMetadata":{"promptTokenCount":1,"totalTokenCount":13,"thoughtsTokenCount":12},"modelVersion":"gemini-3.8-flash"}`+"\n\n")
			return
		}
		fmt.Fprint(w, `data: {"candidates":[{"content":{"role":"model","parts":[{"text":"hi"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":1}}`+"\n\n")
	}))
	defer up.Close()

	dir := t.TempDir()
	plug := fmt.Sprintf(`export default async () => ({
  config: async (cfg) => {
    cfg.provider = cfg.provider || {}
    cfg.provider["gcp-fake"] = {
      name: "GCP Fake",
      npm: "@ai-sdk/google",
      api: %q,
      models: {
        "gemini-3.8-flash": { id: "gemini-3.8-flash", name: "Gemini 3.8 Flash", npm: "@ai-sdk/google" },
        "gemini-helium": { id: "gemini-helium", name: "Gemini Helium", npm: "@ai-sdk/google" },
      },
    }
  },
  auth: {
    provider: "gcp-fake",
    methods: [{ type: "api", label: "Key" }],
    loader: async () => ({ baseURL: %q, apiKey: "k" }),
  },
})
`, up.URL+"/v1", up.URL+"/v1")
	plugPath := filepath.Join(dir, "index.mjs")
	if err := os.WriteFile(plugPath, []byte(plug), 0o644); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if _, err := plugin.Add(ctx, plugPath); err != nil {
		t.Fatal(err)
	}
	if _, err := plugin.Providers(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := plugin.APIKey(ctx, "gcp-fake", 0, nil, "k1", plugin.NewAccount); err != nil {
		t.Fatal(err)
	}
	p, err := provider.Find("gcp-fake")
	if err != nil || !p.IsPlugin() {
		t.Fatalf("Find = %+v, %v", p, err)
	}

	// 1. Provider card Test button (Provider.Test) must succeed for a CodeAssist-only plugin.
	cardRes := p.Test(ctx)
	if len(cardRes) != 1 || !cardRes[0].OK || cardRes[0].Protocol != provider.CodeAssist {
		t.Fatalf("Provider.Test = %+v; want 1 OK CodeAssist result", cardRes)
	}

	// 2. TestModels on gemini-3.8-flash (empty MAX_TOKENS 200) and gemini-helium (no thinkingBudget).
	res := p.TestModels(ctx, []string{"gemini-3.8-flash", "gemini-helium"})
	byModel := map[string]provider.Result{}
	for _, r := range res {
		byModel[r.Model] = r
	}
	for _, id := range []string{"gemini-3.8-flash", "gemini-helium"} {
		if r := byModel[id]; !r.OK || r.Protocol != provider.CodeAssist {
			t.Errorf("%s TestModels = %+v; want OK CodeAssist", id, r)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	var saw38, sawHelium bool
	for _, s := range got {
		if strings.Contains(s.path, "gemini-3.8-flash") {
			saw38 = true
			if gjson.Get(s.body, "generationConfig.maxOutputTokens").Int() < 256 {
				t.Errorf("gemini-3.8-flash probe maxOutputTokens too small: %s", s.body)
			}
			if lvl := gjson.Get(s.body, "generationConfig.thinkingConfig.thinkingLevel").String(); lvl != "low" {
				t.Errorf("gemini-3.8-flash probe thinkingLevel = %q, want low (%s)", lvl, s.body)
			}
		}
		if strings.Contains(s.path, "gemini-helium") {
			sawHelium = true
			if gjson.Get(s.body, "generationConfig.maxOutputTokens").Int() < 256 {
				t.Errorf("gemini-helium probe maxOutputTokens too small: %s", s.body)
			}
			if gjson.Get(s.body, "generationConfig.thinkingConfig.thinkingBudget").Exists() {
				t.Errorf("gemini-helium probe sent thinkingBudget: %s", s.body)
			}
		}
	}
	if !saw38 || !sawHelium {
		t.Fatalf("missing probe calls: saw38=%v sawHelium=%v got=%+v", saw38, sawHelium, got)
	}
}

// #11918: a native Gemini client sending an explicit thinkingLevel (including
// MINIMAL vs LOW) to an @ai-sdk/google plugin model exposed under a vendor
// alias that declares those effort variants must preserve each distinct
// thinkingLevel at the plugin fetch boundary, while budget-only models keep
// the thinkingBudget fallback.
func TestPluginGeminiPreservesDeclaredThinkingLevelForAlias(t *testing.T) {
	bun := testenv.Bun(t)
	fresh(t)
	t.Setenv("MAGPIE_BUN", bun)
	t.Cleanup(plugin.Settle)

	type seen struct {
		path   string
		effort string
		body   string
	}
	var mu sync.Mutex
	var got []seen
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, seen{r.URL.RequestURI(), r.Header.Get("X-Seen-Effort"), string(b)})
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"candidates":[{"content":{"role":"model","parts":[{"text":"pong"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":1}}`+"\n\n")
	}))
	defer up.Close()

	dir := t.TempDir()
	plug := fmt.Sprintf(`export default async () => ({
  config: async (cfg) => {
    cfg.provider = cfg.provider || {}
    cfg.provider["alias-google"] = {
      name: "Alias Google",
      npm: "@ai-sdk/google",
      api: %q,
      models: {
        "vendor-gm-helium": {
          id: "vendor-gm-helium",
          name: "Vendor GM Helium",
          provider: { api: %q, npm: "@ai-sdk/google" },
          reasoning: true,
          variants: Object.fromEntries(["minimal", "low", "medium", "high", "xhigh"].map((l) => [l, { reasoning_effort: l }])),
        },
        "vendor-budget-only": {
          id: "vendor-budget-only",
          name: "Vendor Budget Only",
          provider: { api: %q, npm: "@ai-sdk/google" },
          reasoning: true,
        },
        "gemini-2.5-pro": {
          id: "gemini-2.5-pro",
          name: "Gemini 2.5 Pro",
          provider: { api: %q, npm: "@ai-sdk/google" },
          reasoning: true,
          variants: { low: {}, medium: {}, high: {} },
        },
      },
    }
  },
  auth: {
    provider: "alias-google",
    methods: [{ type: "api", label: "Key" }],
    loader: async () => ({
      baseURL: %q,
      apiKey: "k",
      fetch: async (input, init) => {
        const h = new Headers(init?.headers)
        const eff = h.get("x-magpie-effort")
        if (eff) h.set("x-seen-effort", eff)
        return fetch(input, { ...init, headers: h })
      },
    }),
  },
})
`, up.URL+"/v1beta", up.URL+"/v1beta", up.URL+"/v1beta", up.URL+"/v1beta", up.URL+"/v1beta")
	plugPath := filepath.Join(dir, "index.mjs")
	if err := os.WriteFile(plugPath, []byte(plug), 0o644); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if _, err := plugin.Add(ctx, plugPath); err != nil {
		t.Fatal(err)
	}
	if _, err := plugin.Providers(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := plugin.APIKey(ctx, "alias-google", 0, nil, "k1", plugin.NewAccount); err != nil {
		t.Fatal(err)
	}

	h := New().Handler()
	ask := func(model, level string) seen {
		t.Helper()
		mu.Lock()
		before := len(got)
		mu.Unlock()
		rec := httptest.NewRecorder()
		body := fmt.Sprintf(`{"contents":[{"role":"user","parts":[{"text":"ping"}]}],"generationConfig":{"thinkingConfig":{"thinkingLevel":%q}}}`, level)
		req := httptest.NewRequest(http.MethodPost, "/v1beta/models/alias-google/"+model+":streamGenerateContent?alt=sse", strings.NewReader(body))
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s %s: %d %s", model, level, rec.Code, rec.Body.String())
		}
		mu.Lock()
		defer mu.Unlock()
		if len(got) != before+1 {
			t.Fatalf("%s %s: saw %d calls, want %d", model, level, len(got), before+1)
		}
		return got[len(got)-1]
	}

	for _, tc := range []struct{ sent, want string }{
		{"MINIMAL", "minimal"},
		{"LOW", "low"},
		{"MEDIUM", "medium"},
		{"HIGH", "high"},
		{"XHIGH", "xhigh"},
	} {
		s := ask("vendor-gm-helium", tc.sent)
		gotTC := gjson.Get(s.body, "generationConfig.thinkingConfig")
		if gotTC.Get("thinkingLevel").String() != tc.want || gotTC.Get("thinkingBudget").Exists() {
			t.Errorf("vendor-gm-helium %s: thinkingConfig=%s, want thinkingLevel=%q without thinkingBudget", tc.sent, gotTC.Raw, tc.want)
		}
		if s.effort != tc.want {
			t.Errorf("vendor-gm-helium %s: X-Magpie-Effort=%q, want %q", tc.sent, s.effort, tc.want)
		}
	}

	// Budget-only alias (no declared variants) keeps the thinkingBudget fallback.
	budgetOnly := ask("vendor-budget-only", "LOW")
	if gotTC := gjson.Get(budgetOnly.body, "generationConfig.thinkingConfig"); gotTC.Get("thinkingLevel").Exists() || gotTC.Get("thinkingBudget").Int() != 4096 {
		t.Errorf("vendor-budget-only LOW: thinkingConfig=%s, want thinkingBudget=4096 and no thinkingLevel", gotTC.Raw)
	}

	// Known Gemini 2.5 budget-only generation keeps thinkingBudget even when variants are listed.
	gem25 := ask("gemini-2.5-pro", "LOW")
	if gotTC := gjson.Get(gem25.body, "generationConfig.thinkingConfig"); gotTC.Get("thinkingLevel").Exists() || gotTC.Get("thinkingBudget").Int() != 4096 {
		t.Errorf("gemini-2.5-pro LOW: thinkingConfig=%s, want thinkingBudget=4096 and no thinkingLevel", gotTC.Raw)
	}
}

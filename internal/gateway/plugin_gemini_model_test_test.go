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

// #11904: when a plugin model declares @ai-sdk/google in also (not primary),
// native Gemini streaming and unary requests (including tool calls) must use
// the plugin's Google route rather than translating to the primary Responses
// route, while unmatched client protocols still keep the configured primary.
func TestPluginGeminiUsesGoogleInAlso(t *testing.T) {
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
		w.Header().Set("Content-Type", "text/event-stream")
		switch {
		case strings.Contains(r.URL.Path, ":streamGenerateContent"):
			if strings.Contains(string(b), "functionDeclarations") {
				fmt.Fprint(w, `data: {"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"ping","args":{"x":1}}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":2,"candidatesTokenCount":3}}`+"\n\n")
				return
			}
			fmt.Fprint(w, `data: {"candidates":[{"content":{"role":"model","parts":[{"text":"OK"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":1}}`+"\n\n")
		case strings.HasSuffix(r.URL.Path, "/responses"):
			fmt.Fprint(w, "event: response.completed\n"+
				`data: {"type":"response.completed","response":{"id":"r1","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"from responses"}]}],"usage":{"input_tokens":1,"output_tokens":2}}}`+"\n\n")
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer up.Close()

	dir := t.TempDir()
	plug := fmt.Sprintf(`export default async () => ({
  config: async (cfg) => {
    cfg.provider = cfg.provider || {}
    cfg.provider["also-google"] = {
      name: "Also Google",
      npm: "@ai-sdk/openai",
      api: %q,
      models: {
        "demo": {
          id: "demo-model",
          name: "Demo",
          provider: { api: %q, npm: "@ai-sdk/openai" },
          also: ["@ai-sdk/openai-compatible", "@ai-sdk/anthropic", "@ai-sdk/google"],
          capabilities: { toolcall: true, input: { text: true }, output: { text: true } },
        },
        "demo-no-chat": {
          id: "demo-model",
          name: "Demo No Chat",
          provider: { api: %q, npm: "@ai-sdk/openai" },
          also: ["@ai-sdk/google"],
        },
      },
    }
  },
  auth: {
    provider: "also-google",
    methods: [{ type: "api", label: "Key" }],
    loader: async () => ({ baseURL: %q, apiKey: "k" }),
  },
})
`, up.URL+"/v1", up.URL+"/v1", up.URL+"/v1", up.URL+"/v1")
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
	if _, err := plugin.APIKey(ctx, "also-google", 0, nil, "k1", plugin.NewAccount); err != nil {
		t.Fatal(err)
	}

	h := New().Handler()

	// 1. Streaming Gemini request -> Google route.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1beta/models/also-google/demo:streamGenerateContent?alt=sse",
		strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"Say OK"}]}]}`))
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("stream Gemini: %d %s", rec.Code, rec.Body.String())
	}

	// 2. Unary Gemini request with tool call -> Google route.
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/v1beta/models/also-google/demo:generateContent",
		strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"call ping"}]}],"tools":[{"functionDeclarations":[{"name":"ping","parameters":{"type":"object","properties":{"x":{"type":"integer"}}}}]}]}`))
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK || !strings.Contains(rec2.Body.String(), `"functionCall"`) {
		t.Fatalf("unary Gemini tool call: %d %s", rec2.Code, rec2.Body.String())
	}

	// 3. Unmatched Chat client on demo-no-chat still uses primary Responses.
	rec3 := httptest.NewRecorder()
	req3 := httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"also-google/demo-no-chat","stream":false,"messages":[{"role":"user","content":"hi"}]}`))
	h.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusOK {
		t.Fatalf("chat fallback: %d %s", rec3.Code, rec3.Body.String())
	}

	mu.Lock()
	defer mu.Unlock()
	if len(got) != 3 {
		t.Fatalf("saw %d upstream requests, want 3: %+v", len(got), got)
	}
	for i, label := range []string{"stream Gemini", "unary Gemini tool"} {
		if !strings.HasPrefix(got[i].path, "/v1/models/demo-model:streamGenerateContent") || !strings.Contains(got[i].body, `"contents"`) {
			t.Errorf("%s went to %s (%s), want /v1/models/demo-model:streamGenerateContent with contents", label, got[i].path, got[i].body)
		}
	}
	if !strings.HasSuffix(got[2].path, "/responses") {
		t.Errorf("unmatched Chat client went to %s, want primary /responses", got[2].path)
	}
}

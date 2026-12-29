package gateway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/plugin"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
)

// While the plugin host is started again (a plugin updated in the
// background), a plugin's models stay in every list the clients find
// them in, and are still routed: /v1/models (OpenCode, Cline, Crush),
// Gemini's /v1beta/models, the agents' catalog and the provider's own
// (the GUI's pickers). #7863 (Windows): dumate/glm-53 and
// dumate/qwen4-max left /v1/models for minutes, though a request to one
// was still answered, as plugin-providers.json was all the lists had
// until the host listed them again.
func TestPluginModelsListedWhileTheHostReloads(t *testing.T) {
	plugin.UseCached(nil) // an earlier test's list isn't this one's
	setup(t, provider.Chat, &fake{t: t})
	defer plugin.ListInBackground(plugin.ListInBackground(false)) // the host lists nothing here
	write := func(name string, v any) {
		t.Helper()
		b, _ := json.Marshal(v)
		if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(settings.Dir(), "plugins.json"), map[string]any{"plugins": []map[string]any{{"spec": "dumate-auth"}}})
	write(filepath.Join(settings.Dir(), "plugin-auth.json"), map[string]any{"dumate": map[string]any{"type": "api", "key": "k-dumate"}})
	plugin.Cached() // the plugins as they are now are the ones seen
	var models []plugin.Model
	for _, id := range []string{"glm-53", "qwen4-max", "kimi-k3"} {
		models = append(models, plugin.Model{ID: id, Name: id, APIID: id, NPM: "@ai-sdk/openai-compatible", URL: "https://dumate.invalid/v1", Context: 1000, Output: 100})
	}
	plugin.UseCached([]plugin.Provider{{ID: "dumate", Spec: "dumate-auth", Name: "Dumate",
		NPM: "@ai-sdk/openai-compatible", API: "https://dumate.invalid/v1",
		Methods: []plugin.Method{{Type: "api", Label: "API key"}}, Models: models}})
	t.Cleanup(func() { plugin.UseCached(nil) })

	h := New().Handler()
	check := func(when string) {
		t.Helper()
		for _, path := range []string{"/v1/models", "/v1beta/models"} {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
			for _, id := range []string{"glm-53", "qwen4-max", "kimi-k3"} {
				if !strings.Contains(rec.Body.String(), `"dumate/`+id+`"`) && !strings.Contains(rec.Body.String(), `"models/dumate/`+id+`"`) {
					t.Fatalf("%s: %s lacks dumate/%s: %d %s", when, path, id, rec.Code, rec.Body.String())
				}
			}
		}
		listed := map[string]bool{}
		for _, e := range provider.Catalog() {
			if e.Provider.ID == "dumate" {
				listed[e.Model] = true
			}
		}
		p, err := provider.Find("dumate")
		if err != nil {
			t.Fatalf("%s: the plugin's provider isn't found to route to: %v", when, err)
		}
		avail := map[string]bool{}
		for _, m := range p.Available() {
			avail[m.ID] = true
		}
		for _, id := range []string{"glm-53", "qwen4-max", "kimi-k3"} {
			if !listed[id] || !avail[id] {
				t.Fatalf("%s: dumate/%s in the agents' catalog %v, in the provider's own list %v", when, id, listed[id], avail[id])
			}
		}
	}
	check("listed")

	// the plugin updated in the background: bun's package.json is written
	// anew and the host started again, and no list is on disk (missing, or
	// a write Windows refused)
	pkg := filepath.Join(plugin.Dir(), "package.json")
	write(pkg, map[string]any{"dependencies": map[string]string{"dumate-auth": "0.2.0"}})
	at := time.Now().Add(time.Minute)
	if err := os.Chtimes(pkg, at, at); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(settings.Dir(), "plugin-providers.json"))
	plugin.Cached() // the change is seen
	plugin.Told()
	check("while the host lists them again")
}

// TestGatewayPicksUpPluginProvidersWrittenByCLI (#11797): when the running
// gateway initially cached 0 models for a dynamic provider plugin and a CLI
// process (`magpie sync`) writes updated models to plugin-providers.json
// without changing plugins.json, /v1/models and provider lookup pick them up
// without restarting the gateway.
func TestGatewayPicksUpPluginProvidersWrittenByCLI(t *testing.T) {
	plugin.UseCached(nil)
	setup(t, provider.Chat, &fake{t: t})
	defer plugin.ListInBackground(plugin.ListInBackground(false))
	write := func(name string, v any) {
		t.Helper()
		b, _ := json.Marshal(v)
		if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(settings.Dir(), "plugins.json"), map[string]any{"plugins": []map[string]any{{"spec": "dumate-auth"}}})
	write(filepath.Join(settings.Dir(), "plugin-auth.json"), map[string]any{"dumate": map[string]any{"type": "api", "key": "k-dumate"}})
	plugin.Cached()
	// Initially cached with 0 models (e.g. local daemon stopped).
	plugin.UseCached([]plugin.Provider{{
		ID: "dumate", Spec: "dumate-auth", Name: "Dumate",
		Methods: []plugin.Method{{Type: "api", Label: "API key"}},
	}})
	t.Cleanup(func() { plugin.UseCached(nil) })

	h := New().Handler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/models", nil))
	if strings.Contains(rec.Body.String(), `"dumate/local-a"`) {
		t.Fatalf("unexpected model before sync: %s", rec.Body.String())
	}

	// Simulate `magpie sync` writing plugin-providers.json with 2 models.
	models := []plugin.Model{
		{ID: "local-a", Name: "Local A", APIID: "local-a", NPM: "@ai-sdk/openai-compatible", URL: "https://dumate.invalid/v1", Context: 1000, Output: 100},
		{ID: "local-b", Name: "Local B", APIID: "local-b", NPM: "@ai-sdk/openai-compatible", URL: "https://dumate.invalid/v1", Context: 1000, Output: 100},
	}
	pp := filepath.Join(settings.Dir(), "plugin-providers.json")
	write(pp, []plugin.Provider{{
		ID: "dumate", Spec: "dumate-auth", Name: "Dumate",
		NPM: "@ai-sdk/openai-compatible", API: "https://dumate.invalid/v1",
		Methods: []plugin.Method{{Type: "api", Label: "API key"}}, Models: models,
	}})
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(pp, later, later); err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{"/v1/models", "/v1/models?kind=all"} {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		for _, id := range []string{"local-a", "local-b"} {
			if !strings.Contains(rec.Body.String(), `"dumate/`+id+`"`) {
				t.Fatalf("after CLI sync: %s lacks dumate/%s: %d %s", path, id, rec.Code, rec.Body.String())
			}
		}
	}
	p, err := provider.Find("dumate")
	if err != nil {
		t.Fatalf("after CLI sync: provider.Find(dumate): %v", err)
	}
	if p.Chat == "" {
		t.Fatal("after CLI sync: dumate provider still has no chat endpoint")
	}
	avail := map[string]bool{}
	for _, m := range p.Available() {
		avail[m.ID] = true
	}
	for _, id := range []string{"local-a", "local-b"} {
		if !avail[id] {
			t.Fatalf("after CLI sync: dumate/%s missing from provider.Available()", id)
		}
	}
}

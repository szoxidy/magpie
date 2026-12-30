package gateway

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/tidwall/gjson"
	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/provider"
)

func TestCatalogTiersFollowGatewayKey(t *testing.T) {
	fresh(t)
	if err := provider.Save(provider.Provider{ID: "relay", Name: "Relay", Key: "k", Models: []string{"gpt-6.2-sol", "gpt-6.3-astra"}, Responses: "http://relay.invalid/v1"}); err != nil {
		t.Fatal(err)
	}
	keys, secrets := newCaller(t, "Speed")
	h := httptest.NewServer(lanGuard(New().Handler()))
	t.Cleanup(h.Close)
	get := func(path, agent string) gjson.Result {
		t.Helper()
		req, _ := http.NewRequest("GET", h.URL+path, nil)
		req.Header.Set("Authorization", "Bearer "+secrets[0])
		req.Header.Set("User-Agent", agent)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != 200 {
			t.Fatalf("%s: %v %d", path, err, res.StatusCode)
		}
		return gjson.ParseBytes(b)
	}
	for _, tc := range []struct{ set, sol, astra string }{
		{"", "priority ultrafast", "priority"},
		{"standard", "", ""},
		{"fast", "priority", "priority"},
		{"ultrafast", "priority ultrafast", "priority"},
		{"", "priority ultrafast", "priority"},
	} {
		if _, err := access.Update("tier-key", access.Change{Key: keys[0].ID, ServiceTier: tc.set}); err != nil {
			t.Fatal(err)
		}
		plain := get("/v1/models", "Mira")
		dedicated := get(CodexCatalogPath, "Mira")
		remote := get("/v1/models", "magpie")
		for id, want := range map[string]string{"relay/gpt-6.2-sol": tc.sol, "relay/gpt-6.3-astra": tc.astra} {
			row := plain.Get(`data.#(id=="` + id + `")`)
			if !row.Exists() || row.Get("service_tiers").Exists() {
				t.Errorf("shared listing: %s", row)
			}
			c := dedicated.Get(`models.#(slug=="` + id + `")`)
			for name, m := range map[string]gjson.Result{"Codex": c, "Remote": remote.Get(`data.#(id=="` + id + `")`)} {
				var tiers []string
				for _, tier := range m.Get("service_tiers").Array() {
					tiers = append(tiers, tier.Get("id").String())
				}
				if !m.Exists() || strings.Join(tiers, " ") != want {
					t.Errorf("%s %s on key %q offers %v, want %q", name, id, tc.set, tiers, want)
				}
			}
			if tc.set == "standard" && len(c.Get("additional_speed_tiers").Array()) > 0 {
				t.Errorf("%s still offers legacy Fast", id)
			}
		}
	}
}

// codexModelInfo is what codex-rs's ModelInfo can't do without
// (protocol/src/openai_models.rs): a field missing here fails the whole
// list there, "failed to decode models response".
type codexModelInfo struct {
	Slug             *string           `json:"slug"`
	DisplayName      *string           `json:"display_name"`
	BaseInstructions *string           `json:"base_instructions"`
	Levels           *[]map[string]any `json:"supported_reasoning_levels"`
	ShellType        *string           `json:"shell_type"`
	Visibility       *string           `json:"visibility"`
	SupportedInAPI   *bool             `json:"supported_in_api"`
	Priority         *int              `json:"priority"`
	Verbosity        *bool             `json:"support_verbosity"`
	Truncation       *struct {
		Mode  string `json:"mode"`
		Limit int    `json:"limit"`
	} `json:"truncation_policy"`
	Tools *[]string `json:"experimental_supported_tools"`
}

// A Codex on another computer that names magpie its model_provider, with a
// gateway key (#1281), reads magpie's models from /v1/codex/models in
// Codex's own shape — through the server as it runs, lanGuard and all —
// and sees only the models its key may use; another computer without a key
// gets nothing, and /v1/models stays OpenAI's list.
func TestCodexCatalogForAGatewayKey(t *testing.T) {
	fresh(t)
	t.Setenv("MAGPIE_ADDR", "")
	plan := &fake{t: t, ctype: "application/json", reply: `{}`}
	spare := &fake{t: t, ctype: "application/json", reply: `{}`}
	twoProviders(t, plan, spare)
	keys, secrets := newCaller(t, "Held", "Free")
	if _, err := access.Update("models-key", access.Change{Key: keys[0].ID, Models: []string{"plan/*"}}); err != nil {
		t.Fatal(err)
	}
	h := lanGuard(New().Handler())
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.RemoteAddr = "192.168.1.9:5000" // another computer
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(host.Close)
	get := func(path, key string) (*http.Response, []byte) {
		req, _ := http.NewRequest("GET", host.URL+path, nil)
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res, b
	}
	// what Codex asks: model_catalog_url with ?client_version= after it
	slugs := func(key string) []string {
		t.Helper()
		res, b := get(CodexCatalogPath+"?client_version=0.161.0", key)
		if res.StatusCode != 200 {
			t.Fatalf("%d %s", res.StatusCode, b)
		}
		var list struct {
			Models []codexModelInfo `json:"models"`
		}
		if err := json.Unmarshal(b, &list); err != nil {
			t.Fatal(err, string(b))
		}
		var out []string
		for _, m := range list.Models {
			if m.Slug == nil || m.DisplayName == nil || m.BaseInstructions == nil || *m.BaseInstructions == "" ||
				m.Levels == nil || m.ShellType == nil || m.Visibility == nil || m.SupportedInAPI == nil ||
				m.Priority == nil || m.Verbosity == nil || m.Truncation == nil || m.Tools == nil {
				t.Fatalf("an entry Codex can't read: %s", b)
			}
			if slices.Contains(out, *m.Slug) {
				t.Fatalf("slug %s twice: Codex refuses the list", *m.Slug)
			}
			out = append(out, *m.Slug)
		}
		return out
	}
	if got := slugs(secrets[1]); !slices.Contains(got, "plan/m1") || !slices.Contains(got, "spare/m2") {
		t.Fatalf("free key: %v", got)
	}
	// a key held to some models is listed only those, as on /v1/models
	if got := slugs(secrets[0]); !slices.Contains(got, "plan/m1") || slices.Contains(got, "spare/m2") {
		t.Fatalf("held key: %v", got)
	}
	if res, b := get(CodexCatalogPath, ""); res.StatusCode != 401 {
		t.Fatalf("no key: %d %s", res.StatusCode, b)
	}
	if res, b := get(CodexCatalogPath, "sk-not-a-key"); res.StatusCode != 401 {
		t.Fatalf("a wrong key: %d %s", res.StatusCode, b)
	}
	// /v1/models is OpenAI's list as it was
	res, b := get("/v1/models", secrets[1])
	var l struct {
		Object string `json:"object"`
		Data   []struct {
			ID string `json:"id"`
		} `json:"data"`
		Models any `json:"models"`
	}
	if json.Unmarshal(b, &l); res.StatusCode != 200 || l.Object != "list" || len(l.Data) == 0 || l.Models != nil {
		t.Fatalf("/v1/models: %d %s", res.StatusCode, b)
	}
}

// Codex before 0.166 reads at most 1 MiB of a model_catalog_url and
// refuses the whole list past it; every entry carries the instructions
// official Codex sends its model (~21 KB), so a gateway with hundreds of
// models hands such a Codex as many as fit, and says how many it left out,
// rather than a list Codex loads none of. Codex 0.166, which says so in
// its ?client_version=, reads the list whole and gets every model.
func TestCodexCatalogFitsCodexsLimit(t *testing.T) {
	fresh(t)
	var ms []string
	for i := range 300 {
		ms = append(ms, fmt.Sprintf("model-%03d", i))
	}
	if err := provider.Save(provider.Provider{ID: "many", Name: "Many", Key: "k", Chat: "http://127.0.0.1:9/v1", Models: ms}); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	New().Handler().ServeHTTP(w, httptest.NewRequest("GET", CodexCatalogPath, nil))
	if w.Code != 200 || w.Body.Len() > codexCatalogMost {
		t.Fatalf("%d, %d bytes", w.Code, w.Body.Len())
	}
	var list struct {
		Models []codexModelInfo `json:"models"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	out, _ := strconv.Atoi(w.Header().Get("X-Magpie-Left-Out"))
	t.Logf("%d listed in %d bytes, %d left out", len(list.Models), w.Body.Len(), out)
	if len(list.Models) < 40 || out == 0 || len(list.Models)+out != 300 {
		t.Fatalf("%d listed, %d left out", len(list.Models), out)
	}
	if first := *list.Models[0].Slug; !strings.HasPrefix(first, "many/model-000") {
		t.Fatalf("the first kept is %s", first)
	}
	for _, v := range []string{"0.165.0", "0.99.1", "", "x"} {
		w := httptest.NewRecorder()
		New().Handler().ServeHTTP(w, httptest.NewRequest("GET", CodexCatalogPath+"?client_version="+v, nil))
		if w.Body.Len() > codexCatalogMost || w.Header().Get("X-Magpie-Left-Out") == "" {
			t.Errorf("client_version %q: %d bytes, %q left out", v, w.Body.Len(), w.Header().Get("X-Magpie-Left-Out"))
		}
	}
	for _, v := range []string{"0.166.0", "0.167.0-alpha.1", "1.0.0"} {
		w := httptest.NewRecorder()
		New().Handler().ServeHTTP(w, httptest.NewRequest("GET", CodexCatalogPath+"?client_version="+v, nil))
		if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
			t.Fatal(err)
		}
		if len(list.Models) != 300 || w.Header().Get("X-Magpie-Left-Out") != "" {
			t.Errorf("client_version %s: %d listed, %q left out", v, len(list.Models), w.Header().Get("X-Magpie-Left-Out"))
		}
	}
}

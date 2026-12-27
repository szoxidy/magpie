package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/appdir"
	"github.com/yetone/magpie/internal/plugin"
	"github.com/yetone/magpie/internal/testenv"
)

func TestPluginPageLineDisclosesLocalReaders(t *testing.T) {
	for _, c := range []struct {
		name, main, hooks, service, permissions, want string
	}{
		{"page", "", "", "", "", "Office (reads nothing)"},
		{"hooks", "", `,"hooks":"./office.hooks.mjs"`, "", "", "Office (runs hooks that can read local files, including your agents' sessions)"},
		{"service", `,"main":"./service.mjs"`, "", `,"service":{"port":3477}`, "", "Office (runs a local service that can read local files, including your agents' sessions)"},
		{"both", `,"main":"./service.mjs"`, `,"hooks":"./office.hooks.mjs"`, `,"service":{"port":3477}`, "", "Office (runs hooks and a local service that can read local files, including your agents' sessions)"},
		{"reads", "", `,"hooks":"./office.hooks.mjs"`, "", `,"permissions":["usage:summary"]`, "Office (reads usage:summary; runs hooks that can read local files, including your agents' sessions)"},
		{"service-reads", `,"main":"./service.mjs"`, "", `,"service":{"port":3477}`, `,"permissions":["usage:summary"]`, "Office (reads usage:summary; runs a local service that can read local files, including your agents' sessions)"},
		{"both-reads", `,"main":"./service.mjs"`, `,"hooks":"./office.hooks.mjs"`, `,"service":{"port":3477}`, `,"permissions":["usage:summary"]`, "Office (reads usage:summary; runs hooks and a local service that can read local files, including your agents' sessions)"},
		{"page-reads", "", "", "", `,"permissions":["usage:summary"]`, "Office (reads usage:summary)"},
		{"empty-hooks", "", `,"hooks":"  "`, "", "", "Office (reads nothing)"},
		{"page-only-service", "", "", `,"service":{"port":3477}`, "", "Office (reads nothing)"},
		{"invalid-service", `,"main":"./service.mjs"`, "", `,"service":{"port":0}`, "", "Office (reads nothing)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			pkg := `{"name":"office"` + c.main + `,"magpie":{"page":{"title":"Office","file":"index.html"` + c.service + `}` + c.hooks + c.permissions + `}}`
			for file, body := range map[string]string{"package.json": pkg, "index.html": "<p>Office</p>"} {
				if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			w, _ := plugin.Window(dir)
			if w == nil || w.Page == nil {
				t.Fatal("the page is missing")
			}
			if got := pageLine(w, w.Page); got != c.want {
				t.Fatalf("page disclosure = %q, want %q", got, c.want)
			}
		})
	}
}

func reinstallOffPage(t *testing.T) string {
	t.Helper()
	cliHome(t)
	t.Cleanup(plugin.Settle)
	dir := t.TempDir()
	for file, body := range map[string]string{
		"package.json": `{"name":"office","main":"./service.mjs","magpie":{"page":{"title":"Office","file":"index.html","service":{"port":3477}},"hooks":"./office.hooks.mjs"}}`,
		"index.html":   "<p>Office</p>",
	} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	b, err := json.Marshal(map[string]any{"plugins": []plugin.Entry{{Spec: dir, Off: true}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(appdir.Config(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appdir.Config(), "plugins.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	// run turns off the background provider refresh for one-shot commands.
	out, err := stdoutOf(t, func() error { return run([]string{"plugin", "install", dir}) })
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestPluginInstallPrintsPageLocalReaders(t *testing.T) {
	out := reinstallOffPage(t)
	want := "page  Office (runs hooks and a local service that can read local files, including your agents' sessions)"
	if !strings.Contains(out, want) || strings.Contains(out, "reads nothing") {
		t.Fatalf("install hides the plugin's local readers:\n%s", out)
	}
}

func TestPluginInstallOffPageStartsNoHost(t *testing.T) {
	t.Setenv("MAGPIE_BUN", testenv.Bun(t))
	reinstallOffPage(t)
	plugin.Refreshed()
	if plugin.Running() {
		t.Fatal("reinstalling a plugin switched off started the host")
	}
}

package gateway

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/artifact"
	"github.com/yetone/magpie/internal/provider"
)

func TestArtifactReadsAPIAndLiveEvents(t *testing.T) {
	h := artifacts(t)

	// Target artifact with db
	target, err := artifact.PublishPage(artifact.Publish{
		Page:         []byte("<!doctype html><title>Inventory</title><p>inv</p>"),
		Capabilities: artifact.Capabilities{"db": json.RawMessage(`{}`)},
	})
	if err != nil {
		t.Fatal(err)
	}
	who, err := artifact.LocalViewer()
	if err != nil {
		t.Fatal(err)
	}
	tdb, err := artifact.OpenDB(target.ID, 0, who)
	if err != nil {
		t.Fatal(err)
	}
	if err := tdb.Set("items/a", map[string]any{"name": "Apple", "qty": 10}); err != nil {
		t.Fatal(err)
	}
	if err := tdb.Set("items/b", map[string]any{"name": "Banana", "qty": 3}); err != nil {
		t.Fatal(err)
	}

	// Target without db (must be refused)
	noDB, err := artifact.PublishPage(artifact.Publish{
		Page: []byte("<!doctype html><title>Plain</title><p>plain</p>"),
	})
	if err != nil {
		t.Fatal(err)
	}

	// Reader artifact declaring reads capability
	reader, err := artifact.PublishPage(artifact.Publish{
		Page: []byte("<!doctype html><title>Dashboard</title><p>dash</p>"),
		Capabilities: artifact.Capabilities{
			"reads": json.RawMessage(`{"sources":{"inv":"` + target.ID + `","nodb":"` + noDB.ID + `"}}`),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	tok := pageToken(t, h, ArtifactPagePath+reader.ID+"/")

	postReads := func(body map[string]any) (int, map[string]any) {
		body["t"] = tok
		raw, _ := json.Marshal(body)
		r := httptest.NewRequest(http.MethodPost, ArtifactPagePath+reader.ID+"/_api/reads", strings.NewReader(string(raw)))
		r.RemoteAddr, r.Host = "127.0.0.1:50001", "127.0.0.1:3425"
		r.Header.Set("Origin", "null")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}

	// get
	code, out := postReads(map[string]any{"op": "get", "alias": "inv", "path": "items/a"})
	if code != 200 {
		t.Fatalf("reads get: %d %+v", code, out)
	}
	doc, _ := out["doc"].(map[string]any)
	data, _ := doc["data"].(map[string]any)
	if data["name"] != "Apple" {
		t.Fatalf("reads get data = %+v", out)
	}

	// query with filter + limit -> partial:true
	code, out = postReads(map[string]any{
		"op": "query", "alias": "inv", "collection": "items",
		"where":   []map[string]any{{"field": "qty", "op": ">=", "value": 3}},
		"orderBy": "qty", "desc": true, "limit": 1,
	})
	if code != 200 || out["partial"] != true {
		t.Fatalf("reads query: %d %+v", code, out)
	}
	docs, _ := out["docs"].([]any)
	if len(docs) != 1 || docs[0].(map[string]any)["id"] != "a" {
		t.Fatalf("reads query docs = %+v", docs)
	}

	// strictly read-only: write ops rejected
	code, out = postReads(map[string]any{"op": "set", "alias": "inv", "path": "items/c", "data": map[string]any{"x": 1}})
	if code != 400 || out["error"].(map[string]any)["code"] != "invalid_argument" {
		t.Fatalf("reads set should fail invalid_argument: %d %+v", code, out)
	}

	// undeclared alias refused
	code, out = postReads(map[string]any{"op": "get", "alias": "secret", "path": "items/a"})
	if code != 403 || out["error"].(map[string]any)["code"] != "not_granted" {
		t.Fatalf("undeclared alias should fail not_granted: %d %+v", code, out)
	}

	// target without db refused
	code, out = postReads(map[string]any{"op": "get", "alias": "nodb", "path": "items/a"})
	if code != 403 || out["error"].(map[string]any)["code"] != "not_granted" {
		t.Fatalf("nodb target should fail not_granted: %d %+v", code, out)
	}

	// live SSE stream notifies on target DB mutation
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+ArtifactPagePath+reader.ID+"/_api/reads/events?t="+tok+"&alias=inv", nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("reads SSE status = %d", res.StatusCode)
	}
	sc := bufio.NewScanner(res.Body)
	// wait for initial comment
	for sc.Scan() {
		if strings.HasPrefix(sc.Text(), ": magpie") {
			break
		}
	}
	if err := tdb.Set("items/a", map[string]any{"name": "Apricot", "qty": 12}); err != nil {
		t.Fatal(err)
	}
	gotEvent := false
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "data: ") && strings.Contains(line, `"items/a"`) && strings.Contains(line, `"alias":"inv"`) {
			gotEvent = true
			break
		}
	}
	if !gotEvent {
		t.Fatal("did not receive live reads SSE invalidation for items/a")
	}
}

func TestArtifactSessionAPIStreamingAndStop(t *testing.T) {
	fresh(t)
	var slowMode atomic.Bool
	release := make(chan struct{})
	var seenTurns atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if msgs, ok := body["messages"].([]any); ok {
			seenTurns.Store(int32(len(msgs)))
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		fl, _ := w.(http.Flusher)
		writeEv := func(ev, data string) {
			io.WriteString(w, "event: "+ev+"\ndata: "+data+"\n\n")
			if fl != nil {
				fl.Flush()
			}
		}
		writeEv("message_start", `{"type":"message_start","message":{"id":"m1","type":"message","role":"assistant","content":[],"model":"m1","usage":{"input_tokens":5,"output_tokens":0}}}`)
		writeEv("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`)
		writeEv("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hello "}}`)
		if slowMode.Load() {
			select {
			case <-r.Context().Done():
			case <-release:
			}
			return
		}
		writeEv("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"world!"}}`)
		writeEv("content_block_stop", `{"type":"content_block_stop","index":0}`)
		writeEv("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":4}}`)
		writeEv("message_stop", `{"type":"message_stop"}`)
	}))
	t.Cleanup(up.Close)
	defer close(release)

	if err := provider.Save(provider.Provider{
		ID: "fake", Name: "Fake", Key: "k", Anthropic: up.URL, Models: []string{"claude-sonnet-4"},
	}); err != nil {
		t.Fatal(err)
	}

	s := New()
	h := s.Handler()
	art, err := artifact.PublishPage(artifact.Publish{
		Page:         []byte("<!doctype html><title>Chat</title><p>chat</p>"),
		Capabilities: artifact.Capabilities{"session": json.RawMessage(`{"system":"Be helpful."}`)},
	})
	if err != nil {
		t.Fatal(err)
	}
	tok := pageToken(t, h, ArtifactPagePath+art.ID+"/")

	postSession := func(body map[string]any) (int, map[string]any) {
		body["t"] = tok
		raw, _ := json.Marshal(body)
		r := httptest.NewRequest(http.MethodPost, ArtifactPagePath+art.ID+"/_api/session", strings.NewReader(string(raw)))
		r.RemoteAddr, r.Host = "127.0.0.1:50001", "127.0.0.1:3425"
		r.Header.Set("Origin", "null")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}

	// warm succeeds
	code, out := postSession(map[string]any{"op": "warm"})
	if code != 200 || out["ok"] != true {
		t.Fatalf("warm: %d %+v", code, out)
	}

	// send turn 1 & wait via SSE for done
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(t.Context(), artifactSampleRound)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+ArtifactPagePath+art.ID+"/_api/session/events?t="+tok+"&thread=main", nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()

	sc := bufio.NewScanner(res.Body)
	for i, prompt := range []string{"Hi there", "Follow up"} {
		code, out := postSession(map[string]any{"op": "send", "thread": "main", "text": prompt})
		id, _ := out["id"].(string)
		if code != 200 || id == "" {
			t.Fatalf("send turn %d: %d %+v", i+1, code, out)
		}
		// Each event carries the whole thread. A previous assistant or
		// the new user message can already say done.
		for {
			if !sc.Scan() {
				t.Fatalf("session SSE ended before turn %d: %v", i+1, sc.Err())
			}
			data, ok := strings.CutPrefix(sc.Text(), "data: ")
			if !ok {
				continue
			}
			var event struct{ Messages []artifact.SessionMessage }
			if err := json.Unmarshal([]byte(data), &event); err != nil {
				t.Fatal(err)
			}
			msgs := event.Messages
			if len(msgs) == 0 || msgs[len(msgs)-1].ID != id {
				continue
			}
			last := msgs[len(msgs)-1]
			if last.Status == "streaming" {
				continue
			}
			if len(msgs) != 2*(i+1) || last.Role != "assistant" || last.Status != "done" || last.Text != "Hello world!" {
				t.Fatalf("turn %d: %d messages, last %+v", i+1, len(msgs), last)
			}
			break
		}
	}
	if seenTurns.Load() != 3 {
		t.Fatalf("expected 3 messages sent on turn 2, got %d", seenTurns.Load())
	}

	// stop cancels an in-flight slow turn
	slowMode.Store(true)
	code, out = postSession(map[string]any{"op": "send", "thread": "slow", "text": "Wait forever"})
	if code != 200 {
		t.Fatalf("send slow: %d", code)
	}
	msgID, _ := out["id"].(string)
	code, stopOut := postSession(map[string]any{"op": "stop", "thread": "slow", "id": msgID})
	if code != 200 || stopOut["stopped"] != true {
		t.Fatalf("stop: %d %+v", code, stopOut)
	}
	if still := artifactWork.wait(ctx); len(still) != 0 {
		t.Fatalf("after stop, still running: %v", still)
	}
	msgs, err := artifact.SessionMessages(art.ID, "slow")
	if err != nil || len(msgs) != 2 || msgs[1].ID != msgID || msgs[1].Status != "stopped" {
		t.Fatalf("after stop: %+v, %v", msgs, err)
	}
}

func TestArtifactCheckVerifyRecognizesPhase3ServedCaps(t *testing.T) {
	h := artifacts(t)
	html := `<!doctype html><html><head><title>P3</title></head><body><script>
	claude.use("paste"); claude.use("network"); claude.use("reads");
	claude.use("embed"); claude.use("ui"); claude.use("trace"); claude.use("session");
	</script></body></html>`
	said, isErr := artifactsCall(t, h, artifactPublishTool, map[string]any{
		"html": html,
		"capabilities": map[string]any{
			"paste":   map[string]any{},
			"network": map[string]any{"origins": []string{"https://api.example.com"}},
			"reads":   map[string]any{"aliases": []string{"inv"}},
			"embed":   map[string]any{"frames": true},
			"ui":      map[string]any{"composer": true},
			"trace":   map[string]any{},
			"session": map[string]any{},
			"camera":  map[string]any{},
		},
	})
	if isErr {
		t.Fatalf("publish: %s", said)
	}
	id := publishedID(t, said)
	chk, isErr := artifactsCall(t, h, artifactCheckTool, map[string]any{"id": id, "mode": "verify"})
	if isErr {
		t.Fatalf("check verify: %s", chk)
	}
	if strings.Contains(chk, "unserved_capability") || strings.Contains(chk, "undeclared_capability") {
		t.Fatalf("Phase 3 capabilities should be recognized as served & declared: %s", chk)
	}
}

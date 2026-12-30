package usage

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"

	"github.com/yetone/magpie/internal/edit"
	"github.com/yetone/magpie/internal/filelock"
)

// StartVideo ties the opaque id given back to the caller to the call
// already written. Only its digest is needed to recognize a later poll.
func StartVideo(id string, r Record) {
	saveVideo(id, videoCall{At: r.Time.UnixNano(), Route: r.RouteID})
}

// FinishVideo records the first price, including an explicit zero.
// A poll of a video started before the link was kept has no row to price.
func FinishVideo(id string, credits float64) {
	saveVideo(id, videoCall{Credits: &credits})
}

// Like Append, accounting never fails the request. A poll may reach a
// different process, and a video can outlive a rotation of usage.jsonl.
func saveVideo(id string, call videoCall) {
	path := Path() + ".videos"
	sum := sha256.Sum256([]byte(id))
	key := hex.EncodeToString(sum[:])
	unlock, held := filelock.Lock(path+".lock", filelock.Wait)
	if !held {
		return
	}
	defer unlock()
	calls := map[string]videoCall{}
	b, err := os.ReadFile(path)
	if err == nil {
		if json.Unmarshal(b, &calls) != nil || calls == nil {
			return
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return
	}
	prev, ok := calls[key]
	if call.Credits != nil {
		if !ok || prev.Credits != nil {
			return
		}
		call.At, call.Route = prev.At, prev.Route
	}
	calls[key] = call
	if b, err = json.Marshal(calls); err == nil {
		_ = edit.WritePrivate(path, b)
	}
}

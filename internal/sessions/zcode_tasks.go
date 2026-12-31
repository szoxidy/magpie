package sessions

import (
	"os"
	"path/filepath"
	"sync"

	"github.com/yetone/magpie/internal/appdir"
	"github.com/yetone/magpie/internal/provider"
)

// ZCode's desktop app names its sessions in an index of its own,
// ~/.zcode/v2/tasks-index.sqlite (in the data folder the user chose in its
// settings): a task per session, its task_id the CLI database's session id
// and its title the name the app shows, the user's own when they renamed it
// (title_overridden). The CLI database's title is the model's guess, or
// nothing at all (title_source "default"), so a session ZCode shows by name
// read as its first prompt here (Flandern1211 on X).

type zcodeTask struct {
	title   string
	updated int64
}

var zcodeTasks struct {
	sync.Mutex
	path  string
	stamp string
	byID  map[string]zcodeTask
}

func zcodeTasksPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(appdir.ZCodeDataIn(appdir.ZCodeHome(home)), ".zcode", "v2", "tasks-index.sqlite")
}

// zcodeTaskIndex is one snapshot for a whole listing, including the
// lookups of individual titles. A failed read keeps the last good index
// at this path.
func zcodeTaskIndex() map[string]zcodeTask {
	path := zcodeTasksPath()
	if path == "" {
		return nil
	}
	zcodeTasks.Lock()
	defer zcodeTasks.Unlock()
	stamp, fresh, ok := sqliteStamp(path)
	if zcodeTasks.path != path {
		zcodeTasks.path, zcodeTasks.stamp, zcodeTasks.byID = path, "", nil
	}
	if !ok {
		zcodeTasks.stamp = ""
	} else if zcodeTasks.stamp != stamp {
		if m, ok := readZCodeTasks(path); ok {
			zcodeTasks.byID = m
			if fresh {
				stamp = "" // read again, even if no later write shows
			}
			zcodeTasks.stamp = stamp
		}
	}
	return zcodeTasks.byID
}

var zcodeTasksReadHook func()

func readZCodeTasks(path string) (map[string]zcodeTask, bool) {
	if !fileExists(path) {
		return nil, false
	}
	if zcodeTasksReadHook != nil {
		zcodeTasksReadHook()
	}
	db, err := provider.OpenReadOnly(path)
	if err != nil {
		return nil, false
	}
	defer db.Close()
	rows, err := db.Query(`SELECT task_id, title, updated_at FROM tasks WHERE deleted = 0`)
	if err != nil {
		return nil, false
	}
	defer rows.Close()
	out := map[string]zcodeTask{}
	for rows.Next() {
		var id, title string
		var updated int64
		if rows.Scan(&id, &title, &updated) != nil {
			return nil, false
		}
		out[id] = zcodeTask{title, updated}
	}
	return out, rows.Err() == nil
}

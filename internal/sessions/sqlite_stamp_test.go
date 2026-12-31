package sessions

import (
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// writtenWithinATick has read see each value written over in place in
// the SQLite database at path, as another app writes it (values of one
// length, with no spaces): a write and a read, a second write of the same
// size and a read 1s later, then a third and a read 3s later. The files'
// times are put back after each write to what the first read saw, as
// writes within one tick leave them (Linux stamps files from a clock a few
// milliseconds coarse), and sqliteStamp's clock (stampNow) is set for each
// read: at the stamp, 1s past it (still fresh), and 3s past it (settled).
// The third read must see the third write though its stamp is settled
// and the same as the second read's: that read was made fresh. In WAL mode
// (wal) the writes go to the -wal alone: the log is grown first and
// started again from its top (a checkpoint), so the writes fall inside the
// extent it had and keep its size, and the database is stamped an hour
// old, so only the -wal tells them. Nothing here waits on the real clock.
func writtenWithinATick(t *testing.T, path string, wal bool, write func(db *sql.DB, v string) error, read func() string) {
	t.Helper()
	mode := ""
	if wal {
		mode = "?_pragma=journal_mode(WAL)"
	}
	db, err := sql.Open("sqlite", path+mode)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	put := func(v string) {
		t.Helper()
		if err := write(db, v); err != nil {
			t.Fatal(err)
		}
	}
	files := []string{path}
	if wal {
		for _, v := range []string{"grown-1", "grown-2", "grown-3", "grown-4"} {
			put(v)
		}
		if _, err := db.Exec(`PRAGMA wal_checkpoint(RESTART)`); err != nil {
			t.Fatal(err)
		}
		files = append(files, path+"-wal")
	}
	now := time.Now()
	t.Cleanup(func() { stampNow = time.Now })
	stamp := func() {
		t.Helper()
		for _, p := range files {
			at := now
			if wal && p == path {
				at = now.Add(-time.Hour)
			}
			if err := os.Chtimes(p, at, at); err != nil {
				t.Fatal(err)
			}
		}
	}
	sizes := func() (n []int64) {
		for _, p := range files {
			fi, err := os.Stat(p)
			if err != nil {
				t.Fatal(err)
			}
			n = append(n, fi.Size())
		}
		return n
	}
	var was []int64
	for i, step := range []struct {
		v     string
		after time.Duration
	}{{"first-written", 0}, {"again-written", time.Second}, {"third-written", 3 * time.Second}} {
		put(step.v)
		stamp()
		if i == 0 {
			was = sizes()
		} else if got := sizes(); !slices.Equal(got, was) {
			t.Fatalf("%s: sizes %v, were %v", step.v, got, was)
		}
		at := now.Add(step.after)
		stampNow = func() time.Time { return at }
		if got := read(); got != step.v {
			t.Fatalf("read %s after the stamp: %q, want %q", step.after, got, step.v)
		}
	}
}

// A listing made while the file was fresh can't be trusted even after
// the clock has moved on. Once settled the same stamp keeps the listing.
func TestListingsWrittenWithinATick(t *testing.T) {
	for _, wal := range []bool{false, true} {
		mode := map[bool]string{false: "rollback", true: "wal"}[wal]
		check := func(t *testing.T, path, schema, put string, read func() string) {
			t.Helper()
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			var writer *sql.DB
			writtenWithinATick(t, path, wal, func(db *sql.DB, v string) error {
				if writer == nil {
					writer = db
					if _, err := db.Exec(schema); err != nil {
						return err
					}
				}
				_, err := db.Exec(put, v)
				return err
			}, read)
			// Hide one more write behind the settled stamp to prove reuse.
			p := path
			if wal {
				p += "-wal"
			}
			fi, err := os.Stat(p)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := writer.Exec(put, "never-visible"); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(p, fi.ModTime(), fi.ModTime()); err != nil {
				t.Fatal(err)
			}
			if after, err := os.Stat(p); err != nil || after.Size() != fi.Size() {
				t.Fatal("settled write changed size", err)
			}
			if got := read(); got != "third-written" {
				t.Fatalf("settled listing read again: %q", got)
			}
		}
		t.Run("ZCode/"+mode, func(t *testing.T) {
			setup(t)
			check(t, zcodeTasksPath(), `CREATE TABLE tasks(task_id TEXT, title TEXT, updated_at INTEGER, deleted INTEGER);
				INSERT INTO tasks VALUES('sess_a','',1,0)`, `UPDATE tasks SET title=?`, func() string {
				return Titles([]string{"zcode:a"})["zcode:a"]
			})
		})
		t.Run("OpenCode/"+mode, func(t *testing.T) {
			setup(t)
			path := filepath.Join(t.TempDir(), "opencode.db")
			t.Setenv("OPENCODE_DB", path)
			t.Cleanup(resetOCCalls)
			check(t, path, `CREATE TABLE session(id TEXT,parent_id TEXT,time_updated INTEGER);
				CREATE TABLE message(id TEXT,session_id TEXT,time_updated INTEGER);
				INSERT INTO session VALUES('',NULL,1)`, `UPDATE session SET id=?`, func() string {
				fs := openCodeCallFiles()
				if len(fs) != 1 {
					t.Fatalf("got %d call sources", len(fs))
				}
				return fs[0].m().sid
			})
		})
		t.Run("Hermes/"+mode, func(t *testing.T) {
			setup(t)
			root := t.TempDir()
			t.Setenv("HERMES_HOME", root)
			t.Cleanup(forgetHermes)
			check(t, filepath.Join(root, "state.db"), `CREATE TABLE sessions(id TEXT,started_at INTEGER);
				INSERT INTO sessions VALUES('',1790000000)`, `UPDATE sessions SET id=?`, func() string {
				readHermesAhead()
				l, _ := hermesHeldOf(filepath.Join(HermesDirs()[0], "state.db"), "")
				if len(l.rows) != 1 {
					t.Fatalf("got %d sessions", len(l.rows))
				}
				return l.rows[0].sid
			})
		})
	}
}

func TestZCodeOneTaskReadPerListing(t *testing.T) {
	setupAgents(t)
	path := zcodeTasksPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE tasks(task_id TEXT,title TEXT,updated_at INTEGER,deleted INTEGER);
 INSERT INTO tasks VALUES ('ses_zcA','Renamed',1790496200000,0),('sess_extra','App only',1,0)`); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	stampNow = func() time.Time { return now }
	reads := 0
	zcodeTasksReadHook = func() { reads++ }
	t.Cleanup(func() { stampNow = time.Now; zcodeTasksReadHook = nil })
	keys := []string{"zcode:ses_zcA", "zcode:extra", "zcode:missing"}
	got := Titles(keys)
	if reads != 1 || got[keys[0]] != "Renamed" || got[keys[1]] != "App only" || got[keys[2]] != "" {
		t.Fatalf("%d reads for titles %v", reads, got)
	}
	reads = 0
	ListAgent("zcode")
	if reads != 1 {
		t.Fatalf("%d task reads in one listing", reads)
	}
}

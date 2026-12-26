//go:build !windows && !darwin

package proc

import (
	"context"
	"os"
	"runtime"
)

func osParents() ([]Kin, error) {
	rows, err := osResidents(0)
	if err != nil {
		return nil, err
	}
	all := make([]Kin, 0, len(rows))
	for _, r := range rows {
		all = append(all, Kin{PID: r.pid, PPID: r.ppid})
	}
	return all, nil
}

// osResidents lists every process this user can see with its parent and
// resident memory: Linux's /proc/<pid>/stat, one `ps -A` (through Ask)
// elsewhere.
func osResidents(int) ([]resident, error) {
	if runtime.GOOS == "linux" || runtime.GOOS == "android" {
		if rows, err := procResidents("/proc", int64(os.Getpagesize())); err == nil {
			return rows, nil
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), rssLongest)
	defer cancel()
	out, err := Ask(ctx, "ps", "-A", "-o", "pid=,ppid=,rss=")
	if err != nil {
		return nil, err
	}
	return parseResidents(string(out)), nil
}

// Package installer keeps interrupted build downloads across attempts.
package installer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/filelock"
	"github.com/yetone/magpie/internal/netproxy"
	"github.com/yetone/magpie/internal/stall"
)

// Build is one version of an executable or its compressed archive.
type Build struct {
	URL      string
	Limit    int64
	Stall    time.Duration
	Progress func(int64)
	Check    func(io.Reader) error
}

// Fetch keeps an interrupted transfer in part. Check reads the whole
// build before it goes to dst, or unpacks it itself when dst is empty.
func (b Build) Fetch(ctx context.Context, part, dst string) (err error) {
	f, err := openPart(part)
	if err != nil {
		return err
	}
	keep, err := b.fetch(ctx, f)
	// Keep the lock through the rename. Windows disallows renaming or
	// removing a file while any downloader has it open.
	closeFile := func() {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}
	if runtime.GOOS == "windows" {
		closeFile()
	} else {
		defer closeFile()
	}
	if err == nil && dst != "" {
		if err = os.Rename(f.Name(), dst); err == nil {
			return nil
		}
	}
	if !keep || f.Name() != part {
		os.Remove(f.Name())
	}
	return err
}

// A failed check after a resume can mean the saved prefix was wrong.
// Give the server one chance to supply the build whole.
func (b Build) fetch(ctx context.Context, f *os.File) (keep bool, err error) {
	have, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return false, err
	}
	restarted := false
	for tries := 0; ; tries++ {
		before := have
		var resumed bool
		err = netproxy.AgainOverHTTP1(ctx, func(ctx context.Context) (err error) {
			have, resumed, err = b.get(ctx, f, have)
			return err
		})
		var disk *os.PathError
		if err != nil {
			if have == 0 || have > b.Limit || errors.As(err, &disk) {
				return false, err
			}
			// As for Bun, keep trying while each round gains a megabyte.
			if ctx.Err() == nil && tries < 5 && have-before >= 1<<20 {
				continue
			}
			return true, err
		}
		if have == 0 {
			return false, errors.New("an empty download")
		}
		if b.Check == nil {
			return false, nil
		}
		err = b.Check(io.NewSectionReader(f, 0, have))
		if err == nil || !resumed || restarted || errors.As(err, &disk) {
			return false, err
		}
		restarted = true
		have = 0
	}
}

// A second magpie can still install while the first holds the part, but
// must neither append to it nor take it away.
func openPart(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if ok, err := filelock.TryLock(f); err == nil && ok {
		mine, err1 := f.Stat()
		now, err2 := os.Stat(path)
		if err1 == nil && err2 == nil && os.SameFile(mine, now) {
			return f, nil
		}
	}
	f.Close()
	return os.CreateTemp(filepath.Dir(path), filepath.Base(path)+"-*")
}

func (b Build) get(ctx context.Context, f *os.File, have int64) (size int64, resumed bool, err error) {
	ctx, watch := stall.Start(ctx, b.Stall)
	defer watch.Stop()
	defer func() { err = watch.Err(err) }()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.URL, nil)
	if err != nil {
		return have, false, err
	}
	// Offsets must always count the same bytes, including for a .gz.
	req.Header.Set("Accept-Encoding", "identity")
	if have > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", have))
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return have, false, err
	}
	var total int64
	if have > 0 {
		if res.StatusCode == http.StatusPartialContent {
			total = restOf(res, have)
		}
		if res.StatusCode == http.StatusRequestedRangeNotSatisfiable || res.StatusCode == http.StatusPartialContent && total == 0 {
			res.Body.Close()
			req.Header.Del("Range")
			res, err = http.DefaultClient.Do(req)
			if err != nil {
				return have, false, err
			}
		}
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusOK:
		if err := f.Truncate(0); err != nil {
			return 0, false, err
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return 0, false, err
		}
		have = 0
	case total > 0:
		resumed = true
	default:
		return have, false, fmt.Errorf("%s: %s", b.URL, res.Status)
	}
	var out io.Writer = f
	if b.Progress != nil {
		out = &progressWriter{f, have, b.Progress}
	}
	n, err := io.Copy(out, io.LimitReader(watch.Reader(res.Body), b.Limit+1-have))
	if have+n > b.Limit {
		return have + n, false, fmt.Errorf("%s: too large", b.URL)
	}
	if err == nil && resumed && have+n != total {
		err = io.ErrUnexpectedEOF
	}
	return have + n, resumed, err
}

func restOf(res *http.Response, have int64) int64 {
	v := res.Header.Get("Content-Range")
	_, size, _ := strings.Cut(v, "/")
	total, err := strconv.ParseInt(size, 10, 64)
	if err != nil || total <= have || v != fmt.Sprintf("bytes %d-%d/%d", have, total-1, total) ||
		res.ContentLength >= 0 && res.ContentLength != total-have {
		return 0
	}
	return total
}

type progressWriter struct {
	file *os.File
	done int64
	tell func(int64)
}

func (p *progressWriter) Write(b []byte) (int, error) {
	n, err := p.file.Write(b)
	p.done += int64(n)
	p.tell(p.done)
	return n, err
}

package check

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/bits"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

type DiskConfig struct {
	Path      string `json:"path"`
	Threshold int64  `json:"threshold"` // percent
}

func (c DiskConfig) target() string { return fmt.Sprintf("%s <= %d%%", c.Path, c.Threshold) }

// diskUsage is one statfs reading. The counts are in blocks.
type diskUsage struct {
	blockSize           uint64
	blocks, free, avail uint64 // avail is what unprivileged users can still write
	fsType              string // empty when not known
}

// percent is the Capacity column of df: used / (used + avail), rounded up. On ext4 this
// reaches 100 while the blocks reserved for root are still free. ok is false for a
// filesystem without a size, such as /proc.
func (u diskUsage) percent() (p int64, ok bool) {
	used := u.blocks - min(u.free, u.blocks)
	total := used + min(u.avail, math.MaxUint64-used) // no overflow
	if total == 0 {
		return 0, false
	}
	hi, lo := bits.Mul64(used, 100) // 128 bits: used*100 can overflow
	q, rem := bits.Div64(hi, lo, total)
	if rem > 0 {
		q++
	}
	return int64(q), true
}

func (u diskUsage) size(blocks uint64) string {
	n, unit := float64(blocks)*float64(u.blockSize)/(1<<20), "MiB"
	for _, next := range []string{"GiB", "TiB"} {
		if n < 1024 {
			break
		}
		n, unit = n/1024, next
	}
	return strings.TrimSuffix(strconv.FormatFloat(n, 'f', 1, 64), ".0") + " " + unit
}

// judge compares the printed, rounded-up percentage. For a whole-number threshold that
// gives the same answer as the exact value.
func (c DiskConfig) judge(u diskUsage) (ok bool, msg string) {
	if u.avail > u.blocks { // nonsense from the filesystem driver: do not report free space
		u.avail = 0
	}
	path := shortPath(c.Path)
	p, ok := u.percent()
	if !ok {
		return false, path + " is on a filesystem without a size"
	}
	msg = fmt.Sprintf("%s is %d%% full (limit %d%%), %s free of %s", path, p, c.Threshold, u.size(u.avail), u.size(u.blocks))
	if u.fsType != "" {
		msg += " (" + u.fsType + ")"
	}
	return p <= c.Threshold, msg
}

// shortPath cuts the middle out of a long path, so that the numbers after it stay in the
// message.
func shortPath(path string) string {
	r := []rune(path)
	if len(r) <= 60 {
		return path
	}
	return string(r[:29]) + "…" + string(r[len(r)-30:])
}

// Disk measures how full the filesystem at a path is.
type Disk struct {
	read    func(path string) (diskUsage, error)
	running sync.Map // path -> *diskReading
}

type diskReading struct {
	done  chan struct{}
	usage diskUsage
	err   error
}

// Check passes while the filesystem at the path is at most as full as the threshold. A path
// that cannot be measured fails.
func (d *Disk) Check(ctx context.Context, cfg DiskConfig, timeout time.Duration) Result {
	// statfs cannot be cancelled and hangs on a dead network mount. Checks of one path share
	// the reading in progress, so a hang holds one thread, not one more per check.
	r := &diskReading{done: make(chan struct{})}
	if prev, busy := d.running.LoadOrStore(cfg.Path, r); busy {
		r = prev.(*diskReading)
	} else {
		go func() {
			r.usage, r.err = d.read(cfg.Path)
			d.running.Delete(cfg.Path)
			close(r.done)
		}()
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	select {
	case <-ctx.Done():
		return Result{Message: fmt.Sprintf("%s did not answer: timeout after %s", shortPath(cfg.Path), timeout)}
	case <-r.done:
	}
	if r.err != nil {
		return Result{Message: clip(r.err.Error())}
	}
	ok, msg := cfg.judge(r.usage)
	return Result{OK: ok, Message: msg}
}

func readDisk(path string) (diskUsage, error) {
	info, err := os.Stat(path)
	if err != nil {
		return diskUsage{}, diskError(path, err)
	}
	if !info.IsDir() {
		return diskUsage{}, errors.New(shortPath(path) + " is not a directory")
	}
	u, err := statfs(path)
	if err != nil {
		return u, diskError(path, err)
	}
	return u, nil
}

func diskError(path string, err error) error {
	var pe *os.PathError
	if errors.As(err, &pe) {
		err = pe.Err
	}
	return fmt.Errorf("%s cannot be measured: %w", shortPath(path), err)
}

// Package memory samples how much memory the host and its containers use, and stores it.
package memory

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/docker"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

// HostSeries is the name the host's samples are stored under; no container can have it.
const HostSeries = ""

const (
	passTimeout = 30 * time.Second // well under the interval, so a slow Docker cannot pile up passes
	parallel    = 8                // stats requests at a time
	bucket10m   = 10 * time.Minute
)

// Host is the machine's memory in bytes. Used + Cache + Free = Total.
type Host struct {
	Total, Used        int64
	Cache              int64 // held for caches, given back when a program needs it
	Free               int64
	SwapTotal, SwapUse int64
}

type Container struct {
	Name, Project string
	Used          int64
	Limit         int64 // 0 = no limit of its own
	StartedAt     time.Time
}

// Snapshot is the result of the latest pass. It is never changed once published.
type Snapshot struct {
	Time       time.Time // zero before the first pass
	Host       *Host     // nil where /proc/meminfo does not exist (not Linux)
	Containers []Container
	DockerErr  error // set when the container list could not be read
}

type Collector struct {
	docker  *docker.Client // nil: host only
	st      *store.Store
	log     *slog.Logger
	meminfo string

	mu     sync.RWMutex
	latest Snapshot
}

func NewCollector(st *store.Store, dc *docker.Client, log *slog.Logger) *Collector {
	return &Collector{docker: dc, st: st, log: log, meminfo: "/proc/meminfo"}
}

func (c *Collector) Latest() Snapshot {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.latest
}

// Run samples now and then every interval until ctx ends.
func (c *Collector) Run(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if err := c.Sample(ctx, time.Now()); err != nil && ctx.Err() == nil {
			c.log.Warn("memory", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Sample reads everything once, publishes it and stores it. What could be read is kept
// even when the rest fails.
func (c *Collector) Sample(ctx context.Context, now time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, passTimeout)
	defer cancel()
	snap := Snapshot{Time: now}
	var errs []error
	host, err := readHost(c.meminfo)
	switch {
	case err == nil:
		snap.Host = &host
	case !errors.Is(err, os.ErrNotExist):
		errs = append(errs, err)
	}
	if c.docker != nil {
		list, err := c.docker.List(ctx)
		if err != nil {
			snap.DockerErr = err
			errs = append(errs, err)
		} else {
			snap.Containers, err = c.containers(ctx, list)
			errs = append(errs, err)
		}
	}
	c.mu.Lock()
	c.latest = snap
	c.mu.Unlock()
	return errors.Join(append(errs, c.save(ctx, snap))...)
}

// containers reads the running ones of list, in the order of list.
func (c *Collector) containers(ctx context.Context, list []docker.Container) ([]Container, error) {
	got := make([]*Container, len(list))
	fails := make([]error, len(list))
	slots := make(chan struct{}, parallel)
	var wg sync.WaitGroup
	for i, d := range list {
		if d.State != "running" && d.State != "paused" {
			continue
		}
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			st, err := c.docker.Inspect(ctx, d.Name)
			var used int64
			if err == nil {
				used, err = c.docker.Memory(ctx, d.Name)
			}
			switch {
			case err == nil:
				got[i] = &Container{Name: d.Name, Project: d.Project(), Used: used, Limit: st.MemoryLimit, StartedAt: st.StartedAt}
			case errors.Is(err, docker.ErrNotFound), errors.Is(err, docker.ErrNoMemoryStats): // stopped since the list was read
			default:
				fails[i] = fmt.Errorf("%s: %w", d.Name, err)
			}
		})
	}
	wg.Wait()
	out := make([]Container, 0, len(list))
	failed, first := 0, error(nil)
	for i := range list {
		if got[i] != nil {
			out = append(out, *got[i])
		}
		if fails[i] != nil {
			if failed++; first == nil {
				first = fails[i]
			}
		}
	}
	if failed > 0 { // one line in the log, not one per container
		return out, fmt.Errorf("%d containers not read: %w", failed, first)
	}
	return out, nil
}

func (c *Collector) save(ctx context.Context, s Snapshot) error {
	return c.st.Tx(ctx, func(q *store.Queries) error {
		add := func(name string, used int64) error {
			id, err := q.UpsertMemorySeries(ctx, name)
			if err != nil {
				return err
			}
			at := s.Time.UnixMilli()
			if err := q.InsertMemoryRaw(ctx, store.InsertMemoryRawParams{SeriesID: id, Time: at, UsedBytes: used}); err != nil {
				return err
			}
			return q.UpsertMemory10m(ctx, store.UpsertMemory10mParams{SeriesID: id, Bucket: at - at%bucket10m.Milliseconds(), Used: float64(used)})
		}
		if s.Host != nil {
			if err := add(HostSeries, s.Host.Used); err != nil {
				return err
			}
		}
		for _, x := range s.Containers {
			if err := add(x.Name, x.Used); err != nil {
				return err
			}
		}
		return nil
	})
}

func readHost(path string) (Host, error) {
	f, err := os.Open(path)
	if err != nil {
		return Host{}, err
	}
	defer func() { _ = f.Close() }()
	return parseMeminfo(f)
}

// parseMeminfo reads lines such as "MemTotal:       65830108 kB". Inside a container
// /proc/meminfo still describes the whole host.
func parseMeminfo(r io.Reader) (Host, error) {
	v := map[string]int64{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		key, rest, ok := strings.Cut(sc.Text(), ":")
		fields := strings.Fields(rest)
		if !ok || len(fields) == 0 {
			continue
		}
		if n, err := strconv.ParseInt(fields[0], 10, 64); err == nil {
			v[key] = n << 10
		}
	}
	if err := sc.Err(); err != nil {
		return Host{}, err
	}
	total, avail := v["MemTotal"], v["MemAvailable"]
	if total == 0 || avail == 0 || avail > total {
		return Host{}, errors.New("meminfo: no usable MemTotal and MemAvailable")
	}
	// MemAvailable leaves out a reserve, so it can be a little below MemFree.
	free := min(v["MemFree"], avail)
	return Host{Total: total, Used: total - avail, Cache: avail - free, Free: free,
		SwapTotal: v["SwapTotal"], SwapUse: v["SwapTotal"] - v["SwapFree"]}, nil
}

package check

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/memory"
)

// Units of MemoryConfig.Threshold.
const (
	Percent = "percent"
	MB      = "mb"
)

type MemoryConfig struct {
	Containers []string `json:"containers"` // null = the host
	Threshold  int64    `json:"threshold"`
	Unit       string   `json:"unit"`
}

func (c MemoryConfig) target() string {
	of, unit := "host", "%"
	if len(c.Containers) > 0 {
		of = strings.Join(c.Containers, ", ")
	}
	if c.Unit == MB {
		unit = " MB"
	}
	return fmt.Sprintf("RAM %s < %d%s", of, c.Threshold, unit)
}

// judge compares used bytes with the threshold; total is what a percentage is of.
func (c MemoryConfig) judge(used, total int64) (ok bool, msg string) {
	msg = formatBytes(used) + " used"
	if total > 0 {
		msg += fmt.Sprintf(", %d%% of %s", used*100/total, formatBytes(total))
	}
	if c.Unit == MB {
		return used < c.Threshold<<20, msg
	}
	if total <= 0 {
		return false, msg + ", but no total to compare with"
	}
	return used*100 < c.Threshold*total, msg
}

// Memory passes while the host, or every listed container, uses less than the threshold.
// It reads the collector's latest sample, so it adds no load of its own. Something that
// cannot be read fails: silence would look like low use.
func Memory(ctx context.Context, cfg MemoryConfig, latest func() memory.Snapshot, timeout time.Duration) Result {
	snap := latest()
	// Checks start together with the collector: wait for its first sample.
	for deadline := time.Now().Add(timeout); snap.Time.IsZero() && time.Now().Before(deadline) && ctx.Err() == nil; snap = latest() {
		time.Sleep(50 * time.Millisecond)
	}
	if snap.Time.IsZero() {
		return Result{Message: "no memory reading yet"}
	}
	var hostTotal int64
	if snap.Host != nil {
		hostTotal = snap.Host.Total
	}
	if len(cfg.Containers) == 0 {
		if snap.Host == nil {
			return Result{Message: "host memory could not be read (needs Linux)"}
		}
		ok, msg := cfg.judge(snap.Host.Used, hostTotal)
		return Result{OK: ok, Message: msg}
	}
	if snap.DockerErr != nil {
		return Result{Message: snap.DockerErr.Error()}
	}
	found := map[string]memory.Container{}
	for _, c := range snap.Containers {
		found[c.Name] = c
	}
	var failed []string
	var last string
	for _, name := range cfg.Containers {
		c, ok := found[name]
		if ok {
			total := c.Limit
			if total == 0 {
				total = hostTotal
			}
			ok, last = cfg.judge(c.Used, total)
		} else {
			last = "no memory reading (not running?)"
		}
		if !ok {
			failed = append(failed, name+": "+last)
		}
	}
	return Result{OK: len(failed) == 0, Message: groupMessage(len(cfg.Containers), failed, last, "below the threshold", "failed")}
}

func formatBytes(n int64) string {
	if n >= 1<<30 {
		return fmt.Sprintf("%.2f GB", float64(n)/(1<<30))
	}
	return fmt.Sprintf("%d MB", n>>20)
}

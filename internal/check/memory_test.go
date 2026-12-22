package check

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/memory"
)

func TestMemory(t *testing.T) {
	const mb, gb = 1 << 20, 1 << 30
	full := memory.Snapshot{
		Time: time.Now(),
		Host: &memory.Host{Total: 10 * gb, Used: 9 * gb},
		Containers: []memory.Container{
			{Name: "limited", Used: 450 * mb, Limit: 500 * mb},
			{Name: "free", Used: 2 * gb},
		},
	}
	noHost, dockerDown := full, full
	noHost.Host = nil
	dockerDown.DockerErr, dockerDown.Containers = errors.New("docker gone"), nil
	for _, tc := range []struct {
		name string
		snap memory.Snapshot
		cfg  MemoryConfig
		ok   bool
		msg  string // part of the message
	}{
		{"host below", full, MemoryConfig{Threshold: 91, Unit: Percent}, true, "9.00 GB used, 90% of 10.00 GB"},
		{"host at the threshold", full, MemoryConfig{Threshold: 90, Unit: Percent}, false, "90% of"},
		{"host in MB", full, MemoryConfig{Threshold: 9*1024 + 1, Unit: MB}, true, ""},
		{"no host reading", noHost, MemoryConfig{Threshold: 90, Unit: Percent}, false, "needs Linux"},
		{"percent of own limit", full, MemoryConfig{Containers: []string{"limited"}, Threshold: 90, Unit: Percent}, false, "450 MB used, 90% of 500 MB"},
		{"percent of host without a limit", full, MemoryConfig{Containers: []string{"free"}, Threshold: 21, Unit: Percent}, true, "20% of 10.00 GB"},
		{"nothing to take a percent of", noHost, MemoryConfig{Containers: []string{"free"}, Threshold: 99, Unit: Percent}, false, "no total"},
		{"MB needs no total", noHost, MemoryConfig{Containers: []string{"free"}, Threshold: 2049, Unit: MB}, true, "2.00 GB used"},
		{"group passes", full, MemoryConfig{Containers: []string{"limited", "free"}, Threshold: 95, Unit: Percent}, true, "all 2 containers below"},
		{"group names the one over", full, MemoryConfig{Containers: []string{"limited", "free"}, Threshold: 90, Unit: Percent}, false, "1 of 2 failed: limited: 450 MB"},
		{"stopped container", full, MemoryConfig{Containers: []string{"gone"}, Threshold: 90, Unit: Percent}, false, "not running"},
		{"docker down", dockerDown, MemoryConfig{Containers: []string{"free"}, Threshold: 90, Unit: Percent}, false, "docker gone"},
		{"host while docker is down", dockerDown, MemoryConfig{Threshold: 95, Unit: Percent}, true, ""},
	} {
		got := Memory(context.Background(), tc.cfg, func() memory.Snapshot { return tc.snap }, time.Second)
		if got.OK != tc.ok || !strings.Contains(got.Message, tc.msg) {
			t.Errorf("%s = %v %q, want %v %q", tc.name, got.OK, got.Message, tc.ok, tc.msg)
		}
	}

	// Right after a start the first sample may still be on its way.
	calls := 0
	late := func() memory.Snapshot {
		if calls++; calls < 3 {
			return memory.Snapshot{}
		}
		return full
	}
	if got := Memory(context.Background(), MemoryConfig{Threshold: 95, Unit: Percent}, late, time.Second); !got.OK {
		t.Errorf("late first sample = %q, want it to wait", got.Message)
	}
	if got := Memory(context.Background(), MemoryConfig{Threshold: 95, Unit: Percent}, func() memory.Snapshot { return memory.Snapshot{} }, 10*time.Millisecond); got.OK {
		t.Error("no sample at all must fail")
	}
}

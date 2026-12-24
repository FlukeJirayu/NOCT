package check

import (
	"context"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func diskCheck(u diskUsage, err error, threshold int64) Result {
	d := Disk{read: func(string) (diskUsage, error) { return u, err }}
	return d.Check(context.Background(), DiskConfig{Path: "/host", Threshold: threshold}, time.Second)
}

func TestDiskJudge(t *testing.T) {
	const gib = 1 << 18 // 4 KiB blocks
	for name, tc := range map[string]struct {
		u         diskUsage
		threshold int64
		ok        bool
		msg       string
	}{
		"above":               {diskUsage{4096, 160 * gib, 15 * gib, 15 * gib, "ext4"}, 85, false, "/host is 91% full (limit 85%), 15 GiB free of 160 GiB (ext4)"},
		"exactly at limit":    {diskUsage{4096, 100, 15, 15, ""}, 85, true, "/host is 85% full (limit 85%), 0.1 MiB free of 0.4 MiB"},
		"a block over limit":  {diskUsage{4096, 100000, 14999, 14999, ""}, 85, false, "/host is 86% full (limit 85%), 58.6 MiB free of 390.6 MiB"},
		"no float rounding":   {diskUsage{4096, 100, 93, 93, ""}, 7, true, "/host is 7% full (limit 7%), 0.4 MiB free of 0.4 MiB"},
		"empty":               {diskUsage{4096, gib, gib, gib, "xfs"}, 1, true, "/host is 0% full (limit 1%), 1 GiB free of 1 GiB (xfs)"},
		"full":                {diskUsage{4096, gib, 0, 0, ""}, 99, false, "/host is 100% full (limit 99%), 0 MiB free of 1 GiB"},
		"only reserved free":  {diskUsage{4096, 100 * gib, 5 * gib, 0, ""}, 99, false, "/host is 100% full (limit 99%), 0 MiB free of 100 GiB"},
		"reserved not usable": {diskUsage{4096, 100 * gib, 55 * gib, 50 * gib, ""}, 47, false, "/host is 48% full (limit 47%), 50 GiB free of 100 GiB"},
		"no size":             {diskUsage{4096, 0, 0, 0, ""}, 99, false, "/host is on a filesystem without a size"},
		"huge":                {diskUsage{1 << 20, math.MaxUint64, math.MaxUint64 / 2, math.MaxUint64 / 2, ""}, 50, false, "/host is 51% full (limit 50%), 8796093022208 TiB free of 17592186044416 TiB"},
		"avail above size":    {diskUsage{4096, 100, 50, math.MaxUint64 / 4096, ""}, 99, false, "/host is 100% full (limit 99%), 0 MiB free of 0.4 MiB"},
		"sum overflows":       {diskUsage{1, math.MaxUint64, 0, 2, ""}, 99, false, "/host is 100% full (limit 99%), 0 MiB free of 16777216 TiB"},
		"free above size":     {diskUsage{4096, gib, 2 * gib, gib, ""}, 1, true, "/host is 0% full (limit 1%), 1 GiB free of 1 GiB"},
	} {
		if r := diskCheck(tc.u, nil, tc.threshold); r.OK != tc.ok || r.Message != tc.msg {
			t.Errorf("%s: got %v %q, want %v %q", name, r.OK, r.Message, tc.ok, tc.msg)
		}
	}
	if r := diskCheck(diskUsage{}, errors.New("boom"), 50); r.OK || r.Message != "boom" {
		t.Errorf("read error = %+v", r)
	}
	if c, err := Decode("disk", `{"path":"/host","threshold":85}`); err != nil || c.Target() != "/host <= 85%" {
		t.Errorf("target = %q, %v", c.Target(), err)
	}
}

// A long path loses its middle, never the numbers.
func TestDiskLongPath(t *testing.T) {
	path := "/" + strings.Repeat("é", 300) + "/end"
	d := Disk{read: func(string) (diskUsage, error) { return diskUsage{4096, 100, 5, 5, "xfs"}, nil }}
	r := d.Check(context.Background(), DiskConfig{Path: path, Threshold: 85}, time.Second)
	want := "/" + strings.Repeat("é", 28) + "…" + strings.Repeat("é", 26) + "/end is 95% full (limit 85%), 0 MiB free of 0.4 MiB (xfs)"
	if r.Message != want {
		t.Errorf("message = %q, want %q", r.Message, want)
	}
	if p := "/" + strings.Repeat("a", 59); shortPath(p) != p {
		t.Errorf("60 characters were cut: %q", shortPath(p))
	}
}

// A dead network mount hangs statfs: checks time out and do not start a second reading.
func TestDiskHang(t *testing.T) {
	release, reads := make(chan struct{}), make(chan struct{}, 9)
	d := Disk{read: func(string) (diskUsage, error) {
		reads <- struct{}{}
		<-release
		return diskUsage{4096, 100, 50, 50, ""}, nil
	}}
	cfg := DiskConfig{Path: "/nfs", Threshold: 90}
	for range 3 {
		if r := d.Check(context.Background(), cfg, 10*time.Millisecond); r.OK || r.Message != "/nfs did not answer: timeout after 10ms" {
			t.Fatalf("hung = %+v", r)
		}
	}
	if len(reads) != 1 {
		t.Errorf("%d readings started, want 1", len(reads))
	}
	close(release)
	if r := d.Check(context.Background(), cfg, 5*time.Second); !r.OK {
		t.Errorf("after the mount answers = %+v", r)
	}
}

func TestDiskPath(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("statfs is only supported on Linux and macOS")
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	d := Disk{read: readDisk}
	for path, want := range map[string]string{
		dir:                          "% full (limit 99%)",
		file:                         shortPath(file) + " is not a directory",
		filepath.Join(dir, "absent"): shortPath(filepath.Join(dir, "absent")) + " cannot be measured: no such file or directory",
	} {
		r := d.Check(context.Background(), DiskConfig{Path: path, Threshold: 99}, 5*time.Second)
		if !strings.Contains(r.Message, want) || (path != dir && r.OK) {
			t.Errorf("%s = %+v, want %q", path, r, want)
		}
	}
}

func TestDiskMatchesDf(t *testing.T) {
	df, err := exec.LookPath("df")
	if err != nil || (runtime.GOOS != "linux" && runtime.GOOS != "darwin") {
		t.Skip("needs df on Linux or macOS")
	}
	dir := t.TempDir()
	out, err := exec.Command(df, "-P", dir).Output()
	if err != nil {
		t.Skipf("df: %v", err)
	}
	u, err := readDisk(dir)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := u.percent()
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	f := strings.Fields(lines[len(lines)-1]) // Filesystem blocks Used Available Capacity Mounted
	if !ok || len(f) < 6 {
		t.Skipf("nothing to compare: %+v, df: %s", u, out)
	}
	want, err := strconv.ParseInt(strings.TrimSuffix(f[4], "%"), 10, 64)
	if err != nil {
		t.Skipf("no capacity: %s", out)
	}
	if u.fsType == "apfs" {
		// APFS volumes share one pool of space. df counts only this volume as used, statfs all
		// of them, so compare with what df says is not available.
		blocks, _ := strconv.ParseFloat(f[1], 64)
		avail, _ := strconv.ParseFloat(f[3], 64)
		want = int64(math.Ceil((blocks - avail) / blocks * 100))
	}
	if got < want-1 || got > want+1 {
		t.Errorf("%d%% full, want %d%% within 1, df: %s", got, want, out)
	}
}

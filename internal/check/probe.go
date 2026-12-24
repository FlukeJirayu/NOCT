package check

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/docker"
	"github.com/FlukeJirayu/NOCT/internal/memory"
)

// Config is one monitor's check settings, decoded by type. Push has none: its signal
// comes in over the API instead.
type Config struct {
	Type   string
	HTTP   *HTTPConfig
	TCP    *TCPConfig
	Ping   *PingConfig
	DNS    *DNSConfig
	Docker *DockerConfig
	Memory *MemoryConfig
	Metric *MetricConfig
	Disk   *DiskConfig
}

// Decode reads a stored monitors.config for typ.
func Decode(typ, raw string) (Config, error) {
	c := Config{Type: typ}
	var dst any
	switch typ {
	case "http":
		c.HTTP = &HTTPConfig{}
		dst = c.HTTP
	case "tcp":
		c.TCP = &TCPConfig{}
		dst = c.TCP
	case "ping":
		c.Ping = &PingConfig{}
		dst = c.Ping
	case "dns":
		c.DNS = &DNSConfig{}
		dst = c.DNS
	case "docker":
		c.Docker = &DockerConfig{}
		dst = c.Docker
	case "memory":
		c.Memory = &MemoryConfig{}
		dst = c.Memory
	case "metric":
		c.Metric = &MetricConfig{}
		dst = c.Metric
	case "disk":
		c.Disk = &DiskConfig{}
		dst = c.Disk
	case "push":
		return c, nil
	default:
		return c, fmt.Errorf("unknown monitor type %q", typ)
	}
	if err := json.Unmarshal([]byte(raw), dst); err != nil {
		return c, fmt.Errorf("decode %s config: %w", typ, err)
	}
	return c, nil
}

// Target is the short text shown under a monitor's name and in alerts.
func (c Config) Target() string {
	switch {
	case c.HTTP != nil:
		return c.HTTP.URL
	case c.TCP != nil:
		return net.JoinHostPort(c.TCP.Host, strconv.Itoa(c.TCP.Port))
	case c.Ping != nil:
		return c.Ping.Host
	case c.DNS != nil:
		return c.DNS.RecordType + " " + c.DNS.Host
	case c.Docker != nil:
		return "container " + strings.Join(c.Docker.Containers, ", ")
	case c.Memory != nil:
		return c.Memory.target()
	case c.Metric != nil:
		return c.Metric.target()
	case c.Disk != nil:
		return c.Disk.target()
	default:
		return "push"
	}
}

// Checker runs the probe for each type. Its zero HTTP field is not usable: use NewChecker.
type Checker struct {
	HTTP   *HTTP
	Docker *Docker
	Memory func() memory.Snapshot // the latest readings
	Disk   *Disk
}

// NewChecker builds the probes; dc is nil when Docker is not configured.
func NewChecker(dc *docker.Client, mem func() memory.Snapshot) *Checker {
	return &Checker{HTTP: NewHTTP(), Docker: &Docker{Client: dc}, Memory: mem, Disk: &Disk{read: readDisk}}
}

// Probe checks once. Push is never probed; the runner handles its time window.
func (k *Checker) Probe(ctx context.Context, c Config, timeout time.Duration) Result {
	switch {
	case c.HTTP != nil:
		return k.HTTP.Check(ctx, *c.HTTP, timeout)
	case c.TCP != nil:
		return TCP(ctx, *c.TCP, timeout)
	case c.Ping != nil:
		return Ping(ctx, *c.Ping, timeout)
	case c.DNS != nil:
		return DNS(ctx, *c.DNS, timeout)
	case c.Docker != nil:
		return k.Docker.Check(ctx, *c.Docker, timeout)
	case c.Memory != nil:
		return Memory(ctx, *c.Memory, k.Memory, timeout)
	case c.Metric != nil:
		return k.HTTP.Metric(ctx, *c.Metric, timeout)
	case c.Disk != nil:
		return k.Disk.Check(ctx, *c.Disk, timeout)
	default:
		return Result{Message: "no probe for type " + c.Type}
	}
}

func elapsedMs(start time.Time) *int {
	ms := int(time.Since(start).Milliseconds())
	return &ms
}

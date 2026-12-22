package memory

import "time"

const (
	minGrowthBytes = 50 << 20
	minGrowthRatio = 0.2
	minWindow      = 24 * time.Hour
	warmUp         = time.Hour // use normally climbs right after a start
	blocks         = 4
)

// growthWindows are tried in turn. The long one finds slow leaks, the short one a leak that
// began in the last days.
var growthWindows = []time.Duration{7 * 24 * time.Hour, 48 * time.Hour}

// MaxGrowthWindow is how far back GrowthOf looks.
const MaxGrowthWindow = 7 * 24 * time.Hour

// Growth says that a container's lowest use kept rising: a hint of a leak, not proof.
type Growth struct {
	Since       time.Time
	Bytes       int64 // rise of the lowest use, first quarter of the window to the last
	BytesPerDay int64
}

// Minimum is the lowest use within one hour.
type Minimum struct {
	Hour  time.Time
	Bytes int64
}

// GrowthOf looks for steady growth since the container started. It splits the window into
// four and compares the lowest use of each part. Lows ignore spikes and the saw-tooth of a
// garbage collector, and a daily rhythm falls again within two days. It returns nil when
// nothing stands out or there is under a day of data.
func GrowthOf(mins []Minimum, startedAt, now time.Time) *Growth {
	for _, w := range growthWindows {
		since := now.Add(-w)
		if s := startedAt.Add(warmUp); s.After(since) {
			since = s
		}
		if len(mins) > 0 && mins[0].Hour.After(since) {
			since = mins[0].Hour
		}
		if now.Sub(since) < minWindow {
			return nil // the shorter windows hold no more data
		}
		if g := growthIn(mins, since, now); g != nil {
			return g
		}
	}
	return nil
}

func growthIn(mins []Minimum, since, now time.Time) *Growth {
	block := now.Sub(since) / blocks
	var low [blocks]int64
	for _, m := range mins {
		if m.Hour.Before(since) || !m.Hour.Before(now) {
			continue
		}
		i := min(int(m.Hour.Sub(since)/block), blocks-1)
		if low[i] == 0 || m.Bytes < low[i] {
			low[i] = m.Bytes
		}
	}
	for i := range low {
		if low[i] == 0 || (i > 0 && low[i] <= low[i-1]) {
			return nil // a part without data, or no rise
		}
	}
	rise := low[blocks-1] - low[0]
	if rise < minGrowthBytes || float64(rise) < minGrowthRatio*float64(low[0]) {
		return nil
	}
	days := (block * (blocks - 1)).Hours() / 24
	return &Growth{Since: since, Bytes: rise, BytesPerDay: int64(float64(rise) / days)}
}

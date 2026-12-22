package downloader

import (
	"sync"
	"time"
)

// Stats keeps an in-memory sliding window of transferred bytes per running
// task. It is never persisted: speed is a live observation, not queue state.
type Stats struct {
	mu    sync.Mutex
	tasks map[string]*taskRate
	now   func() time.Time
}

type rateSample struct {
	at    time.Time
	bytes int64
}

type taskRate struct {
	total   int64
	samples []rateSample
}

const (
	statsWindow         = 5 * time.Second
	statsSampleInterval = 250 * time.Millisecond
	statsStallAfter     = 3 * time.Second
)

func NewStats() *Stats {
	return &Stats{tasks: map[string]*taskRate{}, now: time.Now}
}

func (s *Stats) begin(id string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tasks[id] = &taskRate{samples: []rateSample{{at: s.now(), bytes: 0}}}
}

func (s *Stats) add(id string, n int64) {
	if s == nil || n <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.tasks[id]
	if t == nil {
		return
	}
	now := s.now()
	t.total += n
	last := &t.samples[len(t.samples)-1]
	if now.Sub(last.at) < statsSampleInterval && len(t.samples) > 1 {
		last.bytes = t.total
		last.at = now
	} else {
		t.samples = append(t.samples, rateSample{at: now, bytes: t.total})
	}
	cut := 0
	for cut < len(t.samples)-2 && now.Sub(t.samples[cut+1].at) > statsWindow {
		cut++
	}
	if cut > 0 {
		t.samples = append(t.samples[:0], t.samples[cut:]...)
	}
}

func (s *Stats) end(id string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.tasks, id)
}

func (s *Stats) speedLocked(t *taskRate, now time.Time) float64 {
	if len(t.samples) < 2 {
		return 0
	}
	last := t.samples[len(t.samples)-1]
	if now.Sub(last.at) > statsStallAfter {
		return 0
	}
	first := t.samples[0]
	for _, sample := range t.samples {
		if now.Sub(sample.at) <= statsWindow {
			first = sample
			break
		}
	}
	elapsed := now.Sub(first.at).Seconds()
	if elapsed < 0.2 {
		return 0
	}
	return float64(last.bytes-first.bytes) / elapsed
}

// Speeds returns bytes per second for every task currently transferring.
func (s *Stats) Speeds() map[string]float64 {
	out := map[string]float64{}
	if s == nil {
		return out
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for id, t := range s.tasks {
		out[id] = s.speedLocked(t, now)
	}
	return out
}

package gateway

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

const statisticsStateVersion = 1

type persistedBucket struct {
	Start time.Time   `json:"start"`
	Data  UsageBucket `json:"data"`
}

type persistedStatistics struct {
	Version      int               `json:"version"`
	SavedAt      time.Time         `json:"saved_at"`
	Value        Statistics        `json:"value"`
	DurationMS   float64           `json:"duration_ms"`
	FirstByteMS  float64           `json:"first_byte_ms"`
	FirstByteCnt uint64            `json:"first_byte_count"`
	Usage        []persistedBucket `json:"usage"`
}

type statisticsPersistence struct {
	path      string
	mu        sync.Mutex
	loaded    bool
	lastError string
	lastSaved time.Time
	blocked   bool
	dirty     atomic.Bool
	writeMu   sync.Mutex
	stop      chan struct{}
	done      chan struct{}
	stopOnce  sync.Once
}

func (g *Gateway) ConfigureStatistics(path string) error {
	if path == "" {
		return errors.New("statistics persistence path is empty")
	}
	p := &statisticsPersistence{path: path, stop: make(chan struct{}), done: make(chan struct{})}
	if err := p.load(&g.metrics); err != nil {
		p.lastError = err.Error()
		p.blocked = true // Never replace a corrupt/recoverable snapshot automatically.
	}
	g.metrics.mu.Lock()
	g.metrics.persistence = p
	g.metrics.mu.Unlock()
	go p.loop(&g.metrics)
	return nil
}

func (g *Gateway) FlushStatistics() error {
	p := g.metricsPersistence()
	if p == nil {
		return nil
	}
	return p.flush(&g.metrics)
}

func (g *Gateway) CloseStatistics() error {
	p := g.metricsPersistence()
	if p == nil {
		return nil
	}
	p.stopOnce.Do(func() { close(p.stop) })
	<-p.done
	return p.flush(&g.metrics)
}

func (g *Gateway) metricsPersistence() *statisticsPersistence {
	g.metrics.mu.Lock()
	defer g.metrics.mu.Unlock()
	return g.metrics.persistence
}

func (p *statisticsPersistence) loop(s *statistics) {
	t := time.NewTicker(5 * time.Second)
	defer func() { t.Stop(); close(p.done) }()
	for {
		select {
		case <-p.stop:
			return
		case <-t.C:
			_ = p.flush(s)
		}
	}
}

func (p *statisticsPersistence) load(s *statistics) error {
	f, err := os.Open(p.path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 32<<20+1))
	if err != nil {
		return err
	}
	if len(b) > 32<<20 {
		return errors.New("statistics persistence exceeds 32 MiB")
	}
	var state persistedStatistics
	if err := json.Unmarshal(b, &state); err != nil {
		return fmt.Errorf("decode statistics persistence: %w", err)
	}
	if state.Version != statisticsStateVersion {
		return fmt.Errorf("unsupported statistics persistence version %d", state.Version)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.value = state.Value
	s.duration = time.Duration(state.DurationMS * float64(time.Millisecond))
	s.firstByte = time.Duration(state.FirstByteMS * float64(time.Millisecond))
	s.firstByteCount = state.FirstByteCnt
	if s.value.Protocols == nil {
		s.value.Protocols = protocolMap()
	}
	for _, item := range state.Usage {
		minute := item.Start.Unix() / 60
		if minute == 0 {
			continue
		}
		s.usage[usageIndex(minute)] = usageBucket{minute: minute, UsageBucket: item.Data}
	}
	p.loaded = true
	return nil
}

func (p *statisticsPersistence) flush(s *statistics) error {
	p.mu.Lock()
	blocked := p.blocked
	p.mu.Unlock()
	if blocked || !p.dirty.Load() {
		return nil
	}
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	s.mu.Lock()
	state := persistedStatistics{Version: statisticsStateVersion, SavedAt: time.Now().UTC(), Value: s.value, DurationMS: float64(s.duration) / float64(time.Millisecond), FirstByteMS: float64(s.firstByte) / float64(time.Millisecond), FirstByteCnt: s.firstByteCount}
	if state.Value.Protocols != nil {
		state.Value.Protocols = cloneProtocolMap(state.Value.Protocols)
	}
	p.dirty.Store(false)
	for _, bucket := range s.usage {
		if bucket.minute == 0 || (bucket.UsageBucket.Requests == 0 && bucket.UsageBucket.TotalTokens == 0 && bucket.UsageBucket.UsageMissing == 0 && bucket.UsageBucket.LatencyCount == 0 && bucket.UsageBucket.StreamErrors == 0) {
			continue
		}
		state.Usage = append(state.Usage, persistedBucket{Start: bucket.Start, Data: bucket.UsageBucket})
	}
	s.mu.Unlock()
	b, err := json.Marshal(state)
	if err != nil {
		p.setError(err)
		p.dirty.Store(true)
		return err
	}
	if len(b) > 32<<20 {
		err := errors.New("statistics persistence exceeds 32 MiB")
		p.setError(err)
		p.dirty.Store(true)
		return err
	}
	if err = os.MkdirAll(filepath.Dir(p.path), 0700); err != nil {
		p.setError(err)
		p.dirty.Store(true)
		return err
	}
	tmp := p.path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err == nil {
		_, err = f.Write(b)
		if err == nil {
			err = f.Sync()
		}
		closeErr := f.Close()
		if err == nil {
			err = closeErr
		}
	}
	if err != nil {
		p.setError(err)
		p.dirty.Store(true)
		return err
	}
	if err = atomicReplace(tmp, p.path); err != nil {
		_ = os.Remove(tmp)
		p.setError(err)
		p.dirty.Store(true)
		return err
	}
	p.mu.Lock()
	p.loaded, p.lastSaved, p.lastError = true, state.SavedAt, ""
	p.mu.Unlock()
	return nil
}

func cloneProtocolMap(in map[string]ProtocolStatistics) map[string]ProtocolStatistics {
	out := make(map[string]ProtocolStatistics, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func (p *statisticsPersistence) setError(err error) {
	p.mu.Lock()
	p.lastError = err.Error()
	p.mu.Unlock()
}

func atomicReplace(tmp, path string) error {
	return os.Rename(tmp, path)
}

func (s *statistics) markPersistenceDirty() {
	if s.persistence != nil {
		s.persistence.dirty.Store(true)
	}
}

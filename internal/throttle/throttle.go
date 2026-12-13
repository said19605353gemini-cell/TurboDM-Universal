package throttle

import (
	"context"
	"math"
	"sync"
	"sync/atomic"
	"time"
)

type SpeedThrottler struct {
	bytesPerSec atomic.Int64
	mu          sync.Mutex
	lastTick    time.Time
	tokens      float64
}

func New(bps int64) *SpeedThrottler {
	t := &SpeedThrottler{lastTick: time.Now()}
	t.SetBytesPerSecond(bps)
	return t
}

func (t *SpeedThrottler) SetBytesPerSecond(bps int64) {
	if bps < 0 {
		bps = 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.bytesPerSec.Store(bps)
	t.lastTick = time.Now()
	if bps > 0 {
		t.tokens = math.Min(float64(bps), 65536.0)
	} else {
		t.tokens = 0
	}
}

func (t *SpeedThrottler) GetBytesPerSecond() int64 {
	return t.bytesPerSec.Load()
}

func (t *SpeedThrottler) Throttle(ctx context.Context, byteCount int) error {
	if byteCount <= 0 {
		return nil
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		rate := t.bytesPerSec.Load()
		if rate <= 0 {
			return nil
		}

		var sleepDur time.Duration
		t.mu.Lock()
		rate = t.bytesPerSec.Load()
		if rate <= 0 {
			t.mu.Unlock()
			return nil
		}
		now := time.Now()
		elapsed := now.Sub(t.lastTick).Seconds()
		if elapsed > 0 {
			t.tokens = math.Min(float64(rate), t.tokens+float64(rate)*elapsed)
			t.lastTick = now
		}

		if t.tokens >= float64(byteCount) || t.tokens >= float64(rate)*0.5 {
			t.tokens -= float64(byteCount)
			t.mu.Unlock()
			return nil
		}

		deficit := float64(byteCount) - t.tokens
		rawMs := math.Ceil(deficit / float64(rate) * 1000.0)
		if rawMs < 5 {
			rawMs = 5
		} else if rawMs > 200 {
			rawMs = 200
		}
		sleepDur = time.Duration(rawMs) * time.Millisecond
		t.mu.Unlock()

		timer := time.NewTimer(sleepDur)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

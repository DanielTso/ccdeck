package agy

import (
	"time"

	"github.com/DanielTso/ccdeck/internal/core"
)

const bucketSeconds = 15 * 60

// dayBuckets tracks token usage in 15-minute buckets (Unix seconds) -> model -> Usage.
// Bucket 0 holds usage from lines without a valid timestamp.
type dayBuckets map[int64]map[string]core.Usage

func (b dayBuckets) add(bucket int64, model string, u core.Usage) {
	if u == (core.Usage{}) {
		return
	}
	m := b[bucket]
	if m == nil {
		m = map[string]core.Usage{}
		b[bucket] = m
	}
	m[model] = m[model].Add(u)
}

func (b dayBuckets) record(at time.Time, model string, u core.Usage) {
	var bucket int64
	if !at.IsZero() {
		sec := at.Unix()
		bucket = sec - sec%bucketSeconds
	}
	b.add(bucket, model, u)
}

func (b dayBuckets) merge(o dayBuckets) {
	for bucket, models := range o {
		for model, u := range models {
			b.add(bucket, model, u)
		}
	}
}

type dayKey struct {
	y int
	m time.Month
	d int
}

func keyOf(t time.Time) dayKey {
	y, m, d := t.Date()
	return dayKey{y, m, d}
}

func estimateCost(prices map[string]Price, usage map[string]core.Usage) (float64, bool) {
	if len(prices) == 0 {
		return 0, false
	}
	const perM = 1e6
	var total float64
	var anyUsage bool
	for model, u := range usage {
		if u == (core.Usage{}) {
			continue
		}
		p, ok := prices[model]
		if !ok {
			return 0, false
		}
		total += (float64(u.Input)*p.Input +
			float64(u.Output)*p.Output +
			float64(u.CacheRead)*p.CacheRead +
			float64(u.CacheWrite5m)*p.CacheWrite5m +
			float64(u.CacheWrite1h)*p.CacheWrite1h) / perM
		anyUsage = true
	}
	return total, anyUsage
}

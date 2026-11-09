package monitor

import (
	"sync"
	"time"
)

// TSDBSampleSink is a pluggable contract allowing an external or MVC-integrated TSDB engine
// to receive high-resolution metric samples emitted by Monitor.
type TSDBSampleSink func(metric string, labels map[string]string, timestampMs int64, value float64)

var (
	tsdbSinkMu   sync.RWMutex
	defaultTSDB  TSDBSampleSink
)

// RegisterTSDBSampleSink registers a process-wide optional TSDBSampleSink.
func RegisterTSDBSampleSink(sink TSDBSampleSink) {
	tsdbSinkMu.Lock()
	defer tsdbSinkMu.Unlock()
	defaultTSDB = sink
}

// EmitTSDBSample forwards a time-series sample to the registered TSDBSampleSink (if any).
func EmitTSDBSample(metric string, labels map[string]string, timestampMs int64, value float64) {
	if timestampMs <= 0 {
		timestampMs = time.Now().UTC().UnixMilli()
	}
	tsdbSinkMu.RLock()
	sink := defaultTSDB
	tsdbSinkMu.RUnlock()
	if sink != nil {
		sink(metric, labels, timestampMs, value)
	}
}

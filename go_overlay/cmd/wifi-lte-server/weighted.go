package main

import (
	"math"
	"sync"
	"sync/atomic"

	quic "github.com/qoke/mp-quic-go"
)

// trafficShare is shared by the control plane and every connection scheduler.
// Path 0 is the Wi-Fi path used for the initial handshake; path 1 is LTE.
type trafficShare struct{ bits atomic.Uint64 }

func newTrafficShare(share float64) *trafficShare {
	s := &trafficShare{}
	s.Set(share)
	return s
}

func (s *trafficShare) Set(share float64) {
	s.bits.Store(math.Float64bits(share))
}

func (s *trafficShare) Get() float64 {
	return math.Float64frombits(s.bits.Load())
}

// weightedScheduler uses byte deficits, so its long-run data allocation follows
// the agent's continuous action even when packet sizes differ.
type weightedScheduler struct {
	mu    sync.Mutex
	share *trafficShare
	bytes map[quic.PathID]uint64
}

func newWeightedScheduler(share *trafficShare) *weightedScheduler {
	return &weightedScheduler{share: share, bytes: make(map[quic.PathID]uint64)}
}

func (s *weightedScheduler) SelectPath(paths []quic.SchedulerPathInfo, allowRetransmission bool) *quic.SchedulerPathInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	var selected *quic.SchedulerPathInfo
	best := math.Inf(1)
	wifiShare := s.share.Get()
	for pass := 0; pass < 2; pass++ {
		for i := range paths {
			p := &paths[i]
			if pass == 0 && p.Backup || p.PotentiallyFailed || !allowRetransmission && !p.SendingAllowed {
				continue
			}
			weight := 1 - wifiShare
			if p.PathID == 0 {
				weight = wifiShare
			}
			if weight == 0 {
				continue
			}
			score := float64(s.bytes[p.PathID]) / weight
			if score < best {
				best, selected = score, p
			}
		}
		if selected != nil {
			return selected
		}
	}
	// The weighted path may be unavailable. Keep the connection alive using any
	// eligible path, including a zero-weight path.
	for i := range paths {
		p := &paths[i]
		if !p.PotentiallyFailed && (allowRetransmission || p.SendingAllowed) {
			return p
		}
	}
	return nil
}

func (s *weightedScheduler) UpdateQuota(id quic.PathID, size quic.ByteCount) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if size > 0 {
		s.bytes[id] += uint64(size)
	}
}

func (s *weightedScheduler) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bytes = make(map[quic.PathID]uint64)
}

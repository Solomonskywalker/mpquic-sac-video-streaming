package main

import (
	"testing"

	quic "github.com/qoke/mp-quic-go"
)

func TestWeightedSchedulerTracksByteShare(t *testing.T) {
	share := newTrafficShare(0.7)
	s := newWeightedScheduler(share)
	paths := []quic.SchedulerPathInfo{{PathID: 0, SendingAllowed: true}, {PathID: 1, SendingAllowed: true}}
	for i := 0; i < 1000; i++ {
		p := s.SelectPath(paths, false)
		if p == nil {
			t.Fatal("no path selected")
		}
		s.UpdateQuota(p.PathID, 1200)
	}
	wifi := float64(s.bytes[0]) / float64(s.bytes[0]+s.bytes[1])
	if wifi < 0.695 || wifi > 0.705 {
		t.Fatalf("Wi-Fi byte share = %.3f, want about 0.7", wifi)
	}
	share.Set(0.2)
	s.Reset()
	for i := 0; i < 1000; i++ {
		p := s.SelectPath(paths, false)
		s.UpdateQuota(p.PathID, 1200)
	}
	wifi = float64(s.bytes[0]) / float64(s.bytes[0]+s.bytes[1])
	if wifi < 0.195 || wifi > 0.205 {
		t.Fatalf("Wi-Fi byte share = %.3f, want about 0.2", wifi)
	}
}

func TestWeightedSchedulerSkipsBlockedPath(t *testing.T) {
	s := newWeightedScheduler(newTrafficShare(1))
	paths := []quic.SchedulerPathInfo{{PathID: 0, SendingAllowed: false}, {PathID: 1, SendingAllowed: true}}
	if p := s.SelectPath(paths, false); p == nil || p.PathID != 1 {
		t.Fatalf("selected %v, want available LTE path", p)
	}
}

package main

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"syscall"
	"time"

	quic "github.com/qoke/mp-quic-go"
)

type experimentControl struct {
	mu         sync.RWMutex
	share      *trafficShare
	controller *quic.DefaultMultipathController
	generation uint64
	listener   net.Listener
	socket     string
	telemetry  chan struct{}
	done       chan struct{}
}

func newExperimentControl(share *trafficShare) *experimentControl {
	return &experimentControl{share: share}
}

func (c *experimentControl) setController(controller *quic.DefaultMultipathController) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.controller = controller
	c.generation++
}

func (c *experimentControl) snapshot() map[quic.PathID]quic.PathStatistics {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.controller == nil {
		return nil
	}
	return c.controller.GetStatistics()
}

type controlRequest struct {
	WiFiShare *float64 `json:"wifi_share,omitempty"`
}

type controlResponse struct {
	WiFiShare  float64                             `json:"wifi_share"`
	Generation uint64                              `json:"generation"`
	Paths      map[quic.PathID]quic.PathStatistics `json:"paths"`
	Error      string                              `json:"error,omitempty"`
}

func (c *experimentControl) listen(socket string) error {
	if err := os.MkdirAll(filepath.Dir(socket), 0755); err != nil {
		return err
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		return fmt.Errorf("control socket %s: %w", socket, err)
	}
	if err := os.Chmod(socket, 0666); err != nil {
		listener.Close()
		return err
	}
	c.listener, c.socket = listener, socket
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				if !errors.Is(err, net.ErrClosed) {
					log.Printf("Control socket: %v", err)
				}
				return
			}
			go c.handleControl(conn)
		}
	}()
	return nil
}

func (c *experimentControl) close() {
	if c.listener != nil {
		c.listener.Close()
		os.Remove(c.socket)
	}
}

func (c *experimentControl) handleControl(conn net.Conn) {
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	var req controlRequest
	if err := json.NewDecoder(conn).Decode(&req); err != nil {
		json.NewEncoder(conn).Encode(controlResponse{Error: err.Error()})
		return
	}
	if req.WiFiShare != nil {
		share := *req.WiFiShare
		if math.IsNaN(share) || math.IsInf(share, 0) || share < 0 || share > 1 {
			json.NewEncoder(conn).Encode(controlResponse{Error: "wifi_share must be between 0 and 1"})
			return
		}
		c.mu.Lock()
		c.share.Set(share)
		if c.controller != nil {
			c.controller.GetScheduler().Reset()
		}
		c.mu.Unlock()
	}
	c.mu.RLock()
	generation := c.generation
	c.mu.RUnlock()
	json.NewEncoder(conn).Encode(controlResponse{WiFiShare: c.share.Get(), Generation: generation, Paths: c.snapshot()})
}

func (c *experimentControl) startTelemetry(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	w := csv.NewWriter(f)
	if err := w.Write([]string{"timestamp", "path_id", "rtt_ms", "rtt_var_ms", "cwnd_bytes", "bytes_in_flight", "packets_sent", "bytes_sent", "packets_lost", "wire_send_mbps", "heap_alloc_bytes", "goroutines", "user_cpu_ms", "system_cpu_ms"}); err != nil {
		f.Close()
		return err
	}
	w.Flush()
	if err := w.Error(); err != nil {
		f.Close()
		return err
	}
	c.telemetry, c.done = make(chan struct{}), make(chan struct{})
	go func() {
		defer close(c.done)
		defer f.Close()
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		previous := make(map[quic.PathID]uint64)
		last := time.Now()
		for {
			select {
			case <-c.telemetry:
				w.Flush()
				if err := w.Error(); err != nil {
					log.Printf("Telemetry flush: %v", err)
				}
				return
			case now := <-ticker.C:
				elapsed := now.Sub(last).Seconds()
				var memory runtime.MemStats
				runtime.ReadMemStats(&memory)
				var usage syscall.Rusage
				if err := syscall.Getrusage(syscall.RUSAGE_SELF, &usage); err != nil {
					log.Printf("CPU usage: %v", err)
				}
				for id, s := range c.snapshot() {
					bytesSent := uint64(s.BytesSent)
					var rate float64
					if elapsed > 0 && bytesSent >= previous[id] {
						rate = float64(bytesSent-previous[id]) * 8 / elapsed / 1e6
					}
					previous[id] = bytesSent
					row := []string{now.Format(time.RFC3339Nano), strconv.FormatUint(uint64(id), 10),
						fmt.Sprintf("%.3f", s.SmoothedRTT.Seconds()*1e3), fmt.Sprintf("%.3f", s.RTTVar.Seconds()*1e3),
						strconv.FormatUint(uint64(s.CongestionWindow), 10), strconv.FormatUint(uint64(s.BytesInFlight), 10),
						strconv.FormatUint(s.PacketsSent, 10), strconv.FormatUint(bytesSent, 10),
						strconv.FormatUint(s.PacketsLost, 10), fmt.Sprintf("%.4f", rate),
						strconv.FormatUint(memory.Alloc, 10), strconv.Itoa(runtime.NumGoroutine()),
						strconv.FormatInt(usage.Utime.Sec*1000+usage.Utime.Usec/1000, 10),
						strconv.FormatInt(usage.Stime.Sec*1000+usage.Stime.Usec/1000, 10)}
					if err := w.Write(row); err != nil {
						log.Printf("Telemetry write: %v", err)
					}
				}
				w.Flush()
				last = now
			}
		}
	}()
	return nil
}

func (c *experimentControl) stopTelemetry() {
	if c.telemetry != nil {
		close(c.telemetry)
		<-c.done
	}
}

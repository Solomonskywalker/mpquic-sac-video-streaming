package main

import (
	"context"
	"crypto/tls"
	"encoding/csv"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	quic "github.com/qoke/mp-quic-go"
	"github.com/qoke/mp-quic-go/qlog"
)

const alpn = "wifi-lte-multipath"

const totalSegments = 184

func main() {
	quality := flag.String(
		"quality", "360p",
		"video quality: 360p, 480p or 534p",
	)

	segments := flag.Int(
		"segments", totalSegments,
		"number of sequential segments to download",
	)

	outputDir := flag.String(
		"output", "../../results/video_downloads",
		"video download directory",
	)
	realtime := flag.Bool("realtime", false, "pace downloads and record a four-second playback-buffer model")
	targetBuffer := flag.Float64("target-buffer", 8, "target modeled playback buffer in seconds")
	qlogDir := flag.String("qlog-dir", "", "write receiver packet and STREAM-frame events here")

	flag.Parse()

	if *quality != "360p" &&
		*quality != "480p" &&
		*quality != "534p" {
		log.Fatal("quality must be 360p, 480p or 534p")
	}

	if *segments < 1 || *segments > totalSegments {
		log.Fatalf("segments must be between 1 and %d", totalSegments)
	}

	ctx, cancel := context.WithTimeout(
		context.Background(),
		30*time.Minute,
	)
	defer cancel()

	if *targetBuffer < 0 {
		log.Fatal("target-buffer must be nonnegative")
	}
	if *qlogDir != "" {
		if err := os.MkdirAll(*qlogDir, 0755); err != nil {
			log.Fatal(err)
		}
		if err := os.Setenv("QLOGDIR", *qlogDir); err != nil {
			log.Fatal(err)
		}
	}
	if err := runClient(ctx, *quality, *segments, *outputDir, *realtime, *targetBuffer, *qlogDir != ""); err != nil {
		log.Fatal(err)
	}
}

func runClient(
	ctx context.Context,
	quality string,
	segments int,
	outputDir string,
	realtime bool,
	targetBuffer float64,
	trace bool,
) error {

	// 1. Create the UDP socket.
	udpConn, err := net.ListenUDP("udp", &net.UDPAddr{
		IP: net.IPv4zero,
	})
	if err != nil {
		return err
	}

	tr := &quic.Transport{Conn: udpConn}
	defer tr.Close()

	// 2. Configure the Round-Robin scheduler.
	controller := quic.NewDefaultMultipathController(
		quic.NewRoundRobinScheduler(),
	)

	if err := os.MkdirAll(outputDir, 0755); err != nil {
		return err
	}
	telemetryPath := filepath.Join(outputDir, "client_path_metrics.csv")

	telemetryFile, err := os.Create(telemetryPath)
	if err != nil {
		return err
	}
	defer telemetryFile.Close()

	telemetryWriter := csv.NewWriter(telemetryFile)
	defer telemetryWriter.Flush()

	// Create a telemetry CSV file
	header := []string{
		"timestamp",
		"path_id",
		"rtt_ms",
		"rtt_var_ms",
		"cwnd_bytes",
		"bytes_in_flight",
		"packets_sent",
		"bytes_sent",
		"packets_lost",
		"throughput_mbps",
	}

	if err := telemetryWriter.Write(header); err != nil {
		return err
	}

	// 3. Connect to the server over Wi-Fi.
	serverWiFi := &net.UDPAddr{
		IP:   net.ParseIP("10.10.1.1"),
		Port: 4242,
	}

	config := &quic.Config{
		MaxPaths:            2,
		MultipathController: controller,
	}
	if trace {
		config.Tracer = qlog.DefaultConnectionTracer
	}
	conn, err := tr.Dial(
		ctx,
		serverWiFi,
		&tls.Config{
			InsecureSkipVerify: true,
			NextProtos:         []string{alpn},
		},
		config,
	)
	if err != nil {
		return fmt.Errorf("Wi-Fi connection failed: %w", err)
	}
	defer conn.CloseWithError(0, "")

	if !conn.ConnectionState().SupportsMultipath {
		return fmt.Errorf("server does not support Multipath QUIC")
	}

	log.Printf("Connected over Wi-Fi: %s", serverWiFi)

	// 4. Establish the LTE path.
	lteLocal := &net.UDPAddr{
		IP: net.ParseIP("10.10.2.2"),
	}

	lteRemote := &net.UDPAddr{
		IP:   net.ParseIP("10.10.2.1"),
		Port: 4242,
	}

	path, err := conn.AddPathFromAddr(lteLocal, lteRemote)
	if err != nil {
		return fmt.Errorf("could not create LTE path: %w", err)
	}

	if err := path.Probe(ctx); err != nil {
		return fmt.Errorf("LTE path validation failed: %w", err)
	}

	pathID, _ := path.ID()
	log.Printf("LTE path validated: path %d", pathID)

	// Collect per-path measurements
	telemetryCtx, stopTelemetry := context.WithCancel(ctx)
	telemetryDone := make(chan struct{})
	defer func() {
		stopTelemetry()
		<-telemetryDone
	}()

	go func() {
		defer close(telemetryDone)
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()

		previousBytes := make(map[quic.PathID]uint64)
		previousTime := time.Now()

		for {
			select {
			case <-telemetryCtx.Done():
				return

			case now := <-ticker.C:

				stats := controller.GetStatistics()

				elapsed := now.Sub(previousTime).Seconds()

				for pathID, s := range stats {

					currentBytes := uint64(s.BytesSent)

					var throughput float64

					if elapsed > 0 {
						delta := currentBytes - previousBytes[pathID]

						throughput = float64(delta) * 8 /
							elapsed / 1_000_000
					}

					previousBytes[pathID] = currentBytes

					row := []string{
						now.Format(time.RFC3339Nano),
						strconv.FormatUint(uint64(pathID), 10),
						strconv.FormatFloat(
							float64(s.SmoothedRTT.Microseconds())/1000,
							'f', 3, 64,
						),
						strconv.FormatFloat(
							float64(s.RTTVar.Microseconds())/1000,
							'f', 3, 64,
						),
						strconv.FormatUint(uint64(s.CongestionWindow), 10),
						strconv.FormatUint(uint64(s.BytesInFlight), 10),
						strconv.FormatUint(s.PacketsSent, 10),
						strconv.FormatUint(currentBytes, 10),
						strconv.FormatUint(s.PacketsLost, 10),
						strconv.FormatFloat(throughput, 'f', 4, 64),
					}

					if err := telemetryWriter.Write(row); err != nil {
						log.Printf("Telemetry write error: %v", err)
					}
				}

				telemetryWriter.Flush()

				previousTime = now
			}
		}
	}()

	// 5. Prepare the output directory.
	qualityDir := filepath.Join(outputDir, quality)

	if err := os.MkdirAll(qualityDir, 0755); err != nil {
		return err
	}

	// 6. Create the CSV measurement file.
	csvPath := filepath.Join(qualityDir, "segment_metrics.csv")

	csvFile, err := os.Create(csvPath)
	if err != nil {
		return err
	}
	defer csvFile.Close()

	writer := csv.NewWriter(csvFile)
	defer writer.Flush()

	segmentHeader := []string{
		"segment",
		"quality",
		"bytes_received",
		"download_time_ms",
		"throughput_mbps",
		"completion_time",
		"modeled_buffer_seconds",
		"modeled_rebuffer_ms",
		"startup_ms",
	}

	if err := writer.Write(segmentHeader); err != nil {
		return err
	}

	writer.Flush()

	if err := writer.Error(); err != nil {
		return err
	}

	// 7. Download all requested segments sequentially.
	var totalBytes int64
	overallStart := time.Now()
	var bufferSeconds float64
	var lastBufferUpdate time.Time
	var totalRebuffer float64
	var startupMS float64

	for segment := 0; segment < segments; segment++ {
		if realtime && segment > 0 {
			if bufferSeconds > targetBuffer {
				wait := time.Duration((bufferSeconds - targetBuffer) * float64(time.Second))
				select {
				case <-time.After(wait):
					bufferSeconds = targetBuffer
					lastBufferUpdate = time.Now()
				case <-ctx.Done():
					return ctx.Err()
				}
			}
		}

		filename := fmt.Sprintf("segment_%04d.ts", segment)

		request := filepath.ToSlash(
			filepath.Join(quality, filename),
		)

		log.Printf(
			"Requesting segment %d/%d: %s",
			segment+1,
			segments,
			request,
		)

		segmentStart := time.Now()

		// Open a new stream on the existing QUIC connection.
		stream, err := conn.OpenStreamSync(ctx)
		if err != nil {
			return fmt.Errorf(
				"failed to open stream for segment %d: %w",
				segment,
				err,
			)
		}

		// Send the segment request to the server.
		if _, err := fmt.Fprintf(stream, "%s\n", request); err != nil {
			return fmt.Errorf(
				"failed to request segment %d: %w",
				segment,
				err,
			)
		}

		// Tell the server that the request is complete.
		if err := stream.Close(); err != nil {
			return err
		}

		// Create the local segment file.
		outputPath := filepath.Join(qualityDir, filename)

		file, err := os.Create(outputPath)
		if err != nil {
			return err
		}

		// Receive and save the video segment.
		received, copyErr := io.Copy(file, stream)
		closeErr := file.Close()

		if copyErr != nil {
			return fmt.Errorf(
				"failed to receive segment %d: %w",
				segment,
				copyErr,
			)
		}

		if closeErr != nil {
			return closeErr
		}

		if received == 0 {
			return fmt.Errorf(
				"segment %d was empty",
				segment,
			)
		}

		// Calculate segment delivery measurements.
		elapsed := time.Since(segmentStart)
		elapsedSeconds := elapsed.Seconds()
		var rebufferMS float64
		if realtime {
			if segment == 0 {
				startupMS = time.Since(overallStart).Seconds() * 1000
			} else {
				consumed := time.Since(lastBufferUpdate).Seconds()
				if consumed > bufferSeconds {
					rebufferMS = (consumed - bufferSeconds) * 1000
					bufferSeconds = 0
				} else {
					bufferSeconds -= consumed
				}
				totalRebuffer += rebufferMS
			}
			segmentDuration := 4.0
			if segment == totalSegments-1 {
				segmentDuration = 2.208333 // final EXTINF in all three prepared playlists
			}
			bufferSeconds += segmentDuration
			lastBufferUpdate = time.Now()
		}

		throughputMbps := float64(received*8) /
			elapsedSeconds / 1_000_000

		totalBytes += received

		// Write measurements to CSV.
		row := []string{
			strconv.Itoa(segment),
			quality,
			strconv.FormatInt(received, 10),
			strconv.FormatFloat(
				float64(elapsed.Milliseconds()),
				'f', 2, 64,
			),
			strconv.FormatFloat(
				throughputMbps,
				'f', 4, 64,
			),
			time.Now().Format(time.RFC3339Nano),
			strconv.FormatFloat(bufferSeconds, 'f', 3, 64),
			strconv.FormatFloat(rebufferMS, 'f', 3, 64),
			strconv.FormatFloat(startupMS, 'f', 3, 64),
		}

		if err := writer.Write(row); err != nil {
			return err
		}

		// Flush after every segment to preserve measurements.
		writer.Flush()

		if err := writer.Error(); err != nil {
			return err
		}

		log.Printf(
			"Downloaded %s | %d bytes | %s | %.3f Mbps",
			filename,
			received,
			elapsed.Round(time.Millisecond),
			throughputMbps,
		)
	}

	// 8. Display overall experiment results.
	totalDuration := time.Since(overallStart)

	overallThroughput := float64(totalBytes*8) /
		totalDuration.Seconds() / 1_000_000

	log.Println("===================================")
	log.Println("VIDEO DOWNLOAD COMPLETED")
	log.Println("===================================")

	log.Printf("Quality: %s", quality)
	log.Printf("Segments downloaded: %d", segments)
	log.Printf("Total bytes received: %d", totalBytes)
	log.Printf("Total download time: %s", totalDuration.Round(time.Millisecond))
	log.Printf("Overall throughput: %.3f Mbps", overallThroughput)
	if realtime {
		log.Printf("Modeled startup: %.1f ms; rebuffer: %.1f ms", startupMS, totalRebuffer)
	}
	log.Printf("Measurements saved to: %s", csvPath)

	// 9. Display active path information.
	for _, p := range conn.Paths() {
		log.Printf(
			"Path %d: %s -> %s (%s)",
			p.ID,
			p.LocalAddr,
			p.RemoteAddr,
			p.State,
		)
	}

	// 10. Display final scheduler statistics.
	stats := controller.GetStatistics()

	ids := make([]quic.PathID, 0, len(stats))

	for id := range stats {
		ids = append(ids, id)
	}

	slices.Sort(ids)

	for _, id := range ids {
		s := stats[id]

		log.Printf(
			"Path %d: sent=%d packets, bytes=%d, lost=%d, RTT=%s",
			id,
			s.PacketsSent,
			s.BytesSent,
			s.PacketsLost,
			s.SmoothedRTT,
		)
	}

	return nil
}

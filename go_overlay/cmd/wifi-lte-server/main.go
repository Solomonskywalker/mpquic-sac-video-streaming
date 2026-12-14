package main

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"flag"
	"io"
	"log"
	"math/big"
	"os"
	"path/filepath"
	"strings"

	quic "github.com/qoke/mp-quic-go"
)

const alpn = "wifi-lte-multipath"

func main() {
	videoDir := flag.String("video-dir", "datasets/video_segments", "directory containing quality folders")
	schedulerName := flag.String("scheduler", "round-robin", "round-robin, min-rtt, or weighted")
	controlSocket := flag.String("control-socket", "", "Unix socket for weighted actions and path statistics")
	telemetryPath := flag.String("telemetry", "", "server-side path telemetry CSV")
	flag.Parse()
	if *schedulerName != "round-robin" && *schedulerName != "min-rtt" && *schedulerName != "weighted" {
		log.Fatal("scheduler must be round-robin, min-rtt, or weighted")
	}
	if *schedulerName == "weighted" && *controlSocket == "" {
		log.Fatal("weighted scheduler requires -control-socket")
	}
	control := newExperimentControl(newTrafficShare(0.5))
	if *controlSocket != "" {
		if err := control.listen(*controlSocket); err != nil {
			log.Fatal(err)
		}
		defer control.close()
	}
	if *telemetryPath != "" {
		if err := control.startTelemetry(*telemetryPath); err != nil {
			log.Fatal(err)
		}
		defer control.stopTelemetry()
	}

	listener, err := quic.ListenAddr(
		"0.0.0.0:4242",
		generateTLSConfig(),
		&quic.Config{
			MultipathControllerFactory: func() quic.MultipathController {
				var scheduler quic.PathScheduler
				switch *schedulerName {
				case "min-rtt":
					scheduler = quic.NewMinRTTScheduler(1)
				case "weighted":
					scheduler = newWeightedScheduler(control.share)
				default:
					scheduler = quic.NewRoundRobinScheduler()
				}
				controller := quic.NewDefaultMultipathController(scheduler)
				control.setController(controller)
				return controller
			},
			MaxPaths: 2,
		},
	)
	if err != nil {
		log.Fatal(err)
	}
	defer listener.Close()

	log.Println("MPQUIC video server listening on 0.0.0.0:4242")
	log.Printf("Video directory: %s; scheduler: %s", *videoDir, *schedulerName)

	for {
		conn, err := listener.Accept(context.Background())
		if err != nil {
			log.Printf("Accept error: %v", err)
			return
		}

		log.Printf("Client connected: %s", conn.RemoteAddr())
		go handleConnection(conn, *videoDir)
	}
}

func handleConnection(conn *quic.Conn, videoDir string) {
	defer conn.CloseWithError(0, "")

	for {
		stream, err := conn.AcceptStream(context.Background())
		if err != nil {
			log.Printf("Connection closed: %v", err)
			return
		}

		go serveSegment(stream, videoDir)
	}
}

func serveSegment(stream *quic.Stream, videoDir string) {
	defer stream.Close()

	reader := bufio.NewReader(stream)

	request, err := reader.ReadString('\n')
	if err != nil {
		log.Printf("Could not read segment request: %v", err)
		return
	}

	request = strings.TrimSpace(request)

	// Accept only requests for the three prepared quality folders.
	parts := strings.Split(request, "/")
	if len(parts) != 2 ||
		(parts[0] != "360p" && parts[0] != "480p" && parts[0] != "534p") ||
		!strings.HasPrefix(parts[1], "segment_") ||
		!strings.HasSuffix(parts[1], ".ts") {
		log.Printf("Rejected invalid request: %q", request)
		return
	}

	filePath := filepath.Join(videoDir, parts[0], parts[1])

	file, err := os.Open(filePath)
	if err != nil {
		log.Printf("Cannot open %s: %v", filePath, err)
		return
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		log.Printf("Cannot inspect %s: %v", filePath, err)
		return
	}

	written, err := io.Copy(stream, file)
	if err != nil {
		log.Printf("Transfer failed for %s: %v", request, err)
		return
	}

	log.Printf("Sent %s (%d bytes)", request, written)

	if written != info.Size() {
		log.Printf("Warning: expected %d bytes, sent %d", info.Size(), written)
	}
}

func generateTLSConfig() *tls.Config {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		log.Fatal(err)
	}

	template := x509.Certificate{
		SerialNumber: big.NewInt(1),
	}

	certDER, err := x509.CreateCertificate(
		rand.Reader,
		&template,
		&template,
		priv.Public(),
		priv,
	)
	if err != nil {
		log.Fatal(err)
	}

	return &tls.Config{
		Certificates: []tls.Certificate{
			{
				Certificate: [][]byte{certDER},
				PrivateKey:  priv,
			},
		},
		NextProtos: []string{alpn},
	}
}

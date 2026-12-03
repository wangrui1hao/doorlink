package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"time"
)

func run(ctx context.Context, path string, check bool) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var cfg Config
	decoder := json.NewDecoder(bytes.NewReader(b))
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(&cfg); err != nil {
		return err
	}
	if err = decoder.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("configuration must contain one JSON object")
	}
	s, err := newStation(cfg)
	if err != nil {
		return err
	}
	if check {
		log.Printf("configuration valid: %d stations, control configured=%t", len(cfg.Device.Stations), s.controlReady())
		return nil
	}
	if cfg.DataDir != "" {
		s.archive, err = openArchive(cfg.DataDir, cfg.KeepRecordings)
		if err != nil {
			return err
		}
	}
	httpLn, err := net.Listen("tcp4", cfg.Listen.String())
	if err != nil {
		return err
	}
	defer httpLn.Close()
	sipDone, closeSIP, err := s.sipServer(ctx)
	if err != nil {
		return err
	}
	defer closeSIP()
	server := &http.Server{Handler: s, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 25 * time.Second, IdleTimeout: 15 * time.Second, MaxHeaderBytes: 8192}
	defer server.Close()
	done := make(chan error, 1)
	go func() { done <- server.Serve(httpLn) }()
	log.Printf("listening on %s, SIP monitor %s, %d configured stations, controls configured=%t", cfg.Listen, cfg.Device.SIP, len(cfg.Device.Stations), s.controlReady())
	select {
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return server.Shutdown(shutdown)
	case err = <-done:
		return fmt.Errorf("listener stopped: %w", err)
	case err = <-sipDone:
		return fmt.Errorf("SIP listener stopped: %v", err)
	}
}

func main() {
	showVersion := flag.Bool("version", false, "show version")
	path := flag.String("config", "/etc/doorlink/station.json", "station configuration")
	check := flag.Bool("check", false, "validate configuration without binding sockets")
	fieldVideo := flag.Bool("verify-video", false, "read one framed field video from stdin and write direct MP4 to stdout, offline")
	flag.Parse()
	if *showVersion {
		fmt.Printf("DoorLink 0.1.0 %s/%s\n", runtime.GOOS, runtime.GOARCH)
		return
	}
	if *fieldVideo {
		if err := verifyVideo(os.Stdin, os.Stdout); err != nil {
			log.Fatal(err)
		}
		return
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx, *path, *check); err != nil {
		log.Fatal(err)
	}
}

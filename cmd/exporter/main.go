package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"synology-hyperbackup-exporter/internal/collector"
	"synology-hyperbackup-exporter/internal/config"
	"synology-hyperbackup-exporter/internal/server"
	"synology-hyperbackup-exporter/internal/synology"
)

func main() {
	if err := run(); err != nil {
		slog.New(slog.NewJSONHandler(os.Stderr, nil)).Error("Exporter stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	logger := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: cfg.LogLevel}))
	dsm, err := synology.New(cfg.URL, cfg.Username, cfg.Password, cfg.CAFile, cfg.HTTPTimeout)
	if err != nil {
		return err
	}

	poller := collector.New(dsm, cfg.Location, cfg.Interval, cfg.HTTPTimeout, logger)
	registry := prometheus.NewRegistry()
	registry.MustRegister(poller)
	httpServer := server.New(registry, poller.Ready)
	listener, err := net.Listen("tcp", cfg.ListenAddress)
	if err != nil {
		return fmt.Errorf("HTTP listener: %w", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	done := make(chan struct{})
	go func() {
		defer close(done)
		poller.Run(ctx)
		logout, cancel := context.WithTimeout(context.Background(), min(cfg.HTTPTimeout, 5*time.Second))
		defer cancel()
		if err := dsm.Logout(logout); err != nil {
			logger.Warn("DSM logout failed", "error", err)
		}
	}()

	logger.Info("Exporter starting", "listen_address", listener.Addr().String(), "poll_interval", cfg.Interval.String())
	err = server.Run(ctx, httpServer, listener)
	stop()
	<-done
	if err != nil {
		return fmt.Errorf("HTTP server: %w", err)
	}
	return nil
}

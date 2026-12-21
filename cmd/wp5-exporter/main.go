package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"sync"
	"syscall"
	"time"

	"github.com/Plopli/witty-pi-5-exporter/internal/collector"
	"github.com/Plopli/witty-pi-5-exporter/internal/config"
	"github.com/Plopli/witty-pi-5-exporter/internal/logship"
	"github.com/Plopli/witty-pi-5-exporter/internal/server"
	"github.com/Plopli/witty-pi-5-exporter/internal/wp5rpc"
)

var version = "0.3.0"

func main() {
	cfg, err := config.Parse(os.Args[1:], os.Getenv)
	if err != nil {
		fmt.Fprintf(os.Stderr, "wp5-exporter: %v\n", err)
		os.Exit(2)
	}
	if cfg.ShowVersion {
		fmt.Printf("wp5-exporter %s (%s)\n", version, runtime.Version())
		return
	}

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: cfg.LogLevel}))
	client := wp5rpc.NewClient(cfg.SocketPath, cfg.RPCTimeout)

	var (
		shipper      *logship.Shipper
		logShipStats func() (uint64, uint64, float64)
	)
	if cfg.FirmwareLogFile != "" {
		logTimeout := cfg.RPCTimeout
		if logTimeout < 60*time.Second {
			logTimeout = 60 * time.Second
		}
		logClient := wp5rpc.NewClient(cfg.SocketPath, logTimeout)
		shipper = logship.New(logClient, logship.Options{
			LogFile:       cfg.FirmwareLogFile,
			StateFile:     cfg.FirmwareLogStateFile,
			Interval:      cfg.FirmwareLogInterval,
			TailKB:        cfg.FirmwareLogTailKB,
			DropPollNoise: cfg.FirmwareLogDropPollNoise,
			RPCTimeout:    logTimeout,
			Logger:        logger,
		})
		logShipStats = shipper.Stats
	}

	coll := collector.New(client, collector.Options{
		RPCTimeout:       cfg.RPCTimeout,
		CoalesceWindow:   cfg.CoalesceWindow,
		ConfigCacheTTL:   cfg.ConfigCacheTTL,
		IncludeConfig:    cfg.IncludeConfig,
		FirmwareCacheTTL: cfg.FirmwareCacheTTL,
		IncludeFirmware:  cfg.IncludeFirmware,
		Fresh:            cfg.Fresh,
		LogShipStats:     logShipStats,
		Logger:           logger,
	})
	srv := server.New(cfg.ListenAddr, coll, version, logger)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	var wg sync.WaitGroup
	if shipper != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			logger.Info("starting firmware log shipper",
				"log_file", cfg.FirmwareLogFile,
				"state_file", cfg.FirmwareLogStateFile,
				"interval", cfg.FirmwareLogInterval,
				"tail_kb", cfg.FirmwareLogTailKB,
				"drop_poll_noise", cfg.FirmwareLogDropPollNoise,
			)
			shipper.Run(ctx)
		}()
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("starting wp5-exporter",
			"version", version,
			"listen_addr", cfg.ListenAddr,
			"socket", cfg.SocketPath,
			"rpc_timeout", cfg.RPCTimeout,
			"coalesce_window", cfg.CoalesceWindow,
			"config_cache_ttl", cfg.ConfigCacheTTL,
			"include_config", cfg.IncludeConfig,
			"firmware_cache_ttl", cfg.FirmwareCacheTTL,
			"include_firmware", cfg.IncludeFirmware,
			"firmware_log_file", cfg.FirmwareLogFile,
			"fresh", cfg.Fresh,
		)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	select {
	case err := <-errCh:
		stop()
		wg.Wait()
		if err != nil {
			logger.Error("http server failed", "error", err)
			os.Exit(1)
		}
	case <-ctx.Done():
		logger.Info("shutting down wp5-exporter")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			logger.Error("graceful shutdown failed", "error", err)
			wg.Wait()
			os.Exit(1)
		}
		wg.Wait()
		if err := <-errCh; err != nil {
			logger.Error("http server exited with error", "error", err)
			os.Exit(1)
		}
	}
}

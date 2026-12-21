package config

import (
	"log/slog"
	"testing"
	"time"
)

func envFromMap(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestParseDefaults(t *testing.T) {
	cfg, err := Parse(nil, envFromMap(nil))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.ListenAddr != ":9185" {
		t.Fatalf("ListenAddr = %q, want :9185", cfg.ListenAddr)
	}
	if cfg.SocketPath != "/run/wp5d/wp5d.sock" {
		t.Fatalf("SocketPath = %q, want /run/wp5d/wp5d.sock", cfg.SocketPath)
	}
	if cfg.RPCTimeout != 3*time.Second {
		t.Fatalf("RPCTimeout = %s, want 3s", cfg.RPCTimeout)
	}
	if cfg.CoalesceWindow != 500*time.Millisecond {
		t.Fatalf("CoalesceWindow = %s, want 500ms", cfg.CoalesceWindow)
	}
	if cfg.ConfigCacheTTL != 60*time.Second {
		t.Fatalf("ConfigCacheTTL = %s, want 60s", cfg.ConfigCacheTTL)
	}
	if !cfg.IncludeConfig {
		t.Fatalf("IncludeConfig = false, want true")
	}
	if cfg.FirmwareCacheTTL != 60*time.Second {
		t.Fatalf("FirmwareCacheTTL = %s, want 60s", cfg.FirmwareCacheTTL)
	}
	if !cfg.IncludeFirmware {
		t.Fatalf("IncludeFirmware = false, want true")
	}
	if cfg.Fresh {
		t.Fatalf("Fresh = true, want false")
	}
	if cfg.LogLevel != slog.LevelInfo || cfg.LogLevelStr != "info" {
		t.Fatalf("LogLevel = %v (%q), want info", cfg.LogLevel, cfg.LogLevelStr)
	}
	if cfg.ShowVersion {
		t.Fatalf("ShowVersion = true, want false")
	}
}

func TestParseEnvOverrides(t *testing.T) {
	env := map[string]string{
		"WP5_EXPORTER_LISTEN_ADDR":      "127.0.0.1:9999",
		"WP5_EXPORTER_SOCKET":           "/tmp/test.sock",
		"WP5_EXPORTER_RPC_TIMEOUT":      "5s",
		"WP5_EXPORTER_COALESCE_WINDOW":  "0s",
		"WP5_EXPORTER_CONFIG_CACHE_TTL":   "2m",
		"WP5_EXPORTER_INCLUDE_CONFIG":     "0",
		"WP5_EXPORTER_FIRMWARE_CACHE_TTL": "3m",
		"WP5_EXPORTER_INCLUDE_FIRMWARE":   "0",
		"WP5_EXPORTER_FRESH":              "1",
		"WP5_EXPORTER_LOG_LEVEL":          "DEBUG",
	}
	cfg, err := Parse(nil, envFromMap(env))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.ListenAddr != "127.0.0.1:9999" || cfg.SocketPath != "/tmp/test.sock" {
		t.Fatalf("unexpected addresses: %+v", cfg)
	}
	if cfg.RPCTimeout != 5*time.Second || cfg.CoalesceWindow != 0 || cfg.ConfigCacheTTL != 2*time.Minute || cfg.FirmwareCacheTTL != 3*time.Minute {
		t.Fatalf("unexpected durations: %+v", cfg)
	}
	if cfg.IncludeConfig || cfg.IncludeFirmware || !cfg.Fresh {
		t.Fatalf("unexpected booleans: IncludeConfig=%v IncludeFirmware=%v Fresh=%v", cfg.IncludeConfig, cfg.IncludeFirmware, cfg.Fresh)
	}
	if cfg.LogLevel != slog.LevelDebug || cfg.LogLevelStr != "debug" {
		t.Fatalf("LogLevel = %v (%q), want debug", cfg.LogLevel, cfg.LogLevelStr)
	}
}

func TestParseCLIOverridesEnv(t *testing.T) {
	env := map[string]string{
		"WP5_EXPORTER_LISTEN_ADDR":     "127.0.0.1:9999",
		"WP5_EXPORTER_SOCKET":          "/tmp/env.sock",
		"WP5_EXPORTER_RPC_TIMEOUT":     "5s",
		"WP5_EXPORTER_COALESCE_WINDOW": "1s",
		"WP5_EXPORTER_INCLUDE_CONFIG":     "false",
		"WP5_EXPORTER_FIRMWARE_CACHE_TTL": "2m",
		"WP5_EXPORTER_INCLUDE_FIRMWARE":   "false",
		"WP5_EXPORTER_FRESH":              "true",
		"WP5_EXPORTER_LOG_LEVEL":          "debug",
	}
	args := []string{
		"--listen-addr=0.0.0.0:9186",
		"--socket=/tmp/cli.sock",
		"--rpc-timeout=2s",
		"--coalesce-window=250ms",
		"--config-cache-ttl=30s",
		"--include-config=true",
		"--firmware-cache-ttl=45s",
		"--include-firmware=true",
		"--fresh=false",
		"--log-level=error",
	}
	cfg, err := Parse(args, envFromMap(env))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.ListenAddr != "0.0.0.0:9186" || cfg.SocketPath != "/tmp/cli.sock" {
		t.Fatalf("CLI did not override addresses: %+v", cfg)
	}
	if cfg.RPCTimeout != 2*time.Second || cfg.CoalesceWindow != 250*time.Millisecond || cfg.ConfigCacheTTL != 30*time.Second || cfg.FirmwareCacheTTL != 45*time.Second {
		t.Fatalf("CLI did not override durations: %+v", cfg)
	}
	if !cfg.IncludeConfig || !cfg.IncludeFirmware || cfg.Fresh {
		t.Fatalf("CLI did not override booleans: IncludeConfig=%v IncludeFirmware=%v Fresh=%v", cfg.IncludeConfig, cfg.IncludeFirmware, cfg.Fresh)
	}
	if cfg.LogLevel != slog.LevelError || cfg.LogLevelStr != "error" {
		t.Fatalf("LogLevel = %v (%q), want error", cfg.LogLevel, cfg.LogLevelStr)
	}
}

func TestParseVersionFlag(t *testing.T) {
	cfg, err := Parse([]string{"--version"}, envFromMap(map[string]string{
		"WP5_EXPORTER_LOG_LEVEL": "bogus",
	}))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !cfg.ShowVersion {
		t.Fatalf("ShowVersion = false, want true")
	}
}

func TestParseValidationErrors(t *testing.T) {
	cases := []struct {
		name string
		args []string
		env  map[string]string
	}{
		{name: "empty listen addr", args: []string{"--listen-addr="}},
		{name: "empty socket", args: []string{"--socket="}},
		{name: "zero rpc timeout", args: []string{"--rpc-timeout=0s"}},
		{name: "negative rpc timeout", args: []string{"--rpc-timeout=-1s"}},
		{name: "negative coalesce window", args: []string{"--coalesce-window=-10ms"}},
		{name: "negative config cache ttl", args: []string{"--config-cache-ttl=-5s"}},
		{name: "negative firmware cache ttl", args: []string{"--firmware-cache-ttl=-5s"}},
		{name: "invalid log level", args: []string{"--log-level=trace"}},
		{name: "invalid env duration", env: map[string]string{"WP5_EXPORTER_RPC_TIMEOUT": "nope"}},
		{name: "invalid env coalesce", env: map[string]string{"WP5_EXPORTER_COALESCE_WINDOW": "nope"}},
		{name: "invalid env ttl", env: map[string]string{"WP5_EXPORTER_CONFIG_CACHE_TTL": "nope"}},
		{name: "invalid env firmware ttl", env: map[string]string{"WP5_EXPORTER_FIRMWARE_CACHE_TTL": "nope"}},
		{name: "invalid env include config", env: map[string]string{"WP5_EXPORTER_INCLUDE_CONFIG": "maybe"}},
		{name: "invalid env include firmware", env: map[string]string{"WP5_EXPORTER_INCLUDE_FIRMWARE": "maybe"}},
		{name: "invalid env fresh", env: map[string]string{"WP5_EXPORTER_FRESH": "maybe"}},
		{name: "unexpected positional arg", args: []string{"extra"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Parse(tc.args, envFromMap(tc.env)); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

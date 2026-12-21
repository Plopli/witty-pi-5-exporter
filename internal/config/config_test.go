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
	if cfg.FirmwareCacheTTL != 5*time.Minute {
		t.Fatalf("FirmwareCacheTTL = %s, want 5m", cfg.FirmwareCacheTTL)
	}
	if !cfg.IncludeFirmware {
		t.Fatalf("IncludeFirmware = false, want true")
	}
	if cfg.FirmwareLogFile != "" || cfg.FirmwareLogStateFile != "" {
		t.Fatalf("unexpected firmware log paths: file=%q state=%q", cfg.FirmwareLogFile, cfg.FirmwareLogStateFile)
	}
	if cfg.FirmwareLogInterval != 60*time.Second {
		t.Fatalf("FirmwareLogInterval = %s, want 60s", cfg.FirmwareLogInterval)
	}
	if cfg.FirmwareLogTailKB != 16 {
		t.Fatalf("FirmwareLogTailKB = %d, want 16", cfg.FirmwareLogTailKB)
	}
	if !cfg.FirmwareLogDropPollNoise {
		t.Fatalf("FirmwareLogDropPollNoise = false, want true")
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
		"WP5_EXPORTER_FIRMWARE_CACHE_TTL":          "3m",
		"WP5_EXPORTER_INCLUDE_FIRMWARE":            "0",
		"WP5_EXPORTER_FIRMWARE_LOG_FILE":           "/var/log/wp5-exporter/firmware.log",
		"WP5_EXPORTER_FIRMWARE_LOG_STATE_FILE":     "/var/lib/wp5-exporter/cursor.json",
		"WP5_EXPORTER_FIRMWARE_LOG_INTERVAL":       "30s",
		"WP5_EXPORTER_FIRMWARE_LOG_TAIL_KB":        "32",
		"WP5_EXPORTER_FIRMWARE_LOG_DROP_POLL_NOISE": "false",
		"WP5_EXPORTER_FRESH":                       "1",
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
	if cfg.IncludeConfig || cfg.IncludeFirmware || !cfg.Fresh || cfg.FirmwareLogDropPollNoise {
		t.Fatalf("unexpected booleans: IncludeConfig=%v IncludeFirmware=%v Fresh=%v DropPollNoise=%v", cfg.IncludeConfig, cfg.IncludeFirmware, cfg.Fresh, cfg.FirmwareLogDropPollNoise)
	}
	if cfg.FirmwareLogFile != "/var/log/wp5-exporter/firmware.log" || cfg.FirmwareLogStateFile != "/var/lib/wp5-exporter/cursor.json" {
		t.Fatalf("unexpected firmware log paths: %+v", cfg)
	}
	if cfg.FirmwareLogInterval != 30*time.Second || cfg.FirmwareLogTailKB != 32 {
		t.Fatalf("unexpected firmware log interval/tail: interval=%s tail=%d", cfg.FirmwareLogInterval, cfg.FirmwareLogTailKB)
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
		"WP5_EXPORTER_FIRMWARE_CACHE_TTL":          "2m",
		"WP5_EXPORTER_INCLUDE_FIRMWARE":            "false",
		"WP5_EXPORTER_FIRMWARE_LOG_FILE":           "/tmp/env.log",
		"WP5_EXPORTER_FIRMWARE_LOG_STATE_FILE":     "/tmp/env.json",
		"WP5_EXPORTER_FIRMWARE_LOG_INTERVAL":       "45s",
		"WP5_EXPORTER_FIRMWARE_LOG_TAIL_KB":        "24",
		"WP5_EXPORTER_FIRMWARE_LOG_DROP_POLL_NOISE": "false",
		"WP5_EXPORTER_FRESH":                       "true",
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
		"--firmware-log-file=/tmp/cli.log",
		"--firmware-log-state-file=/tmp/cli.json",
		"--firmware-log-interval=15s",
		"--firmware-log-tail-kb=8",
		"--firmware-log-drop-poll-noise=true",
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
	if !cfg.IncludeConfig || !cfg.IncludeFirmware || cfg.Fresh || !cfg.FirmwareLogDropPollNoise {
		t.Fatalf("CLI did not override booleans: IncludeConfig=%v IncludeFirmware=%v Fresh=%v DropPollNoise=%v", cfg.IncludeConfig, cfg.IncludeFirmware, cfg.Fresh, cfg.FirmwareLogDropPollNoise)
	}
	if cfg.FirmwareLogFile != "/tmp/cli.log" || cfg.FirmwareLogStateFile != "/tmp/cli.json" {
		t.Fatalf("CLI did not override firmware log paths: %+v", cfg)
	}
	if cfg.FirmwareLogInterval != 15*time.Second || cfg.FirmwareLogTailKB != 8 {
		t.Fatalf("CLI did not override firmware log interval/tail: interval=%s tail=%d", cfg.FirmwareLogInterval, cfg.FirmwareLogTailKB)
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

func TestParseStateDirectoryDefault(t *testing.T) {
	cfg, err := Parse([]string{"--firmware-log-file=/var/log/wp5-exporter/firmware.log"}, envFromMap(map[string]string{
		"STATE_DIRECTORY": "/var/lib/wp5-exporter:/var/lib/extra",
	}))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.FirmwareLogStateFile != "/var/lib/wp5-exporter/firmware_log_cursor.json" {
		t.Fatalf("FirmwareLogStateFile = %q, want /var/lib/wp5-exporter/firmware_log_cursor.json", cfg.FirmwareLogStateFile)
	}

	// Explicit state file overrides STATE_DIRECTORY.
	cfg, err = Parse([]string{
		"--firmware-log-file=/var/log/wp5-exporter/firmware.log",
		"--firmware-log-state-file=/tmp/custom.json",
	}, envFromMap(map[string]string{
		"STATE_DIRECTORY": "/var/lib/wp5-exporter",
	}))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.FirmwareLogStateFile != "/tmp/custom.json" {
		t.Fatalf("FirmwareLogStateFile = %q, want /tmp/custom.json", cfg.FirmwareLogStateFile)
	}

	// Disabled log file leaves state file empty even when STATE_DIRECTORY is set.
	cfg, err = Parse(nil, envFromMap(map[string]string{
		"STATE_DIRECTORY": "/var/lib/wp5-exporter",
	}))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.FirmwareLogStateFile != "" {
		t.Fatalf("FirmwareLogStateFile = %q, want empty", cfg.FirmwareLogStateFile)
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
		{name: "firmware log interval too short", args: []string{"--firmware-log-interval=4s"}},
		{name: "firmware log tail kb zero", args: []string{"--firmware-log-tail-kb=0"}},
		{name: "firmware log tail kb too large", args: []string{"--firmware-log-tail-kb=65"}},
		{name: "invalid log level", args: []string{"--log-level=trace"}},
		{name: "invalid env duration", env: map[string]string{"WP5_EXPORTER_RPC_TIMEOUT": "nope"}},
		{name: "invalid env coalesce", env: map[string]string{"WP5_EXPORTER_COALESCE_WINDOW": "nope"}},
		{name: "invalid env ttl", env: map[string]string{"WP5_EXPORTER_CONFIG_CACHE_TTL": "nope"}},
		{name: "invalid env firmware ttl", env: map[string]string{"WP5_EXPORTER_FIRMWARE_CACHE_TTL": "nope"}},
		{name: "invalid env firmware log interval", env: map[string]string{"WP5_EXPORTER_FIRMWARE_LOG_INTERVAL": "nope"}},
		{name: "invalid env firmware log tail kb", env: map[string]string{"WP5_EXPORTER_FIRMWARE_LOG_TAIL_KB": "abc"}},
		{name: "invalid env firmware log drop poll noise", env: map[string]string{"WP5_EXPORTER_FIRMWARE_LOG_DROP_POLL_NOISE": "maybe"}},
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

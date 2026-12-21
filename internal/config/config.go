package config

import (
	"flag"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultListenAddr     = ":9185"
	DefaultSocketPath     = "/run/wp5d/wp5d.sock"
	DefaultRPCTimeout     = 3 * time.Second
	DefaultCoalesceWindow = 500 * time.Millisecond
	DefaultConfigCacheTTL   = 60 * time.Second
	DefaultIncludeConfig    = true
	DefaultFirmwareCacheTTL = 60 * time.Second
	DefaultIncludeFirmware  = true
	DefaultFresh            = false
	DefaultLogLevel         = "info"
)

// Config holds runtime configuration for wp5-exporter.
type Config struct {
	ListenAddr       string
	SocketPath       string
	RPCTimeout       time.Duration
	CoalesceWindow   time.Duration
	ConfigCacheTTL   time.Duration
	IncludeConfig    bool
	FirmwareCacheTTL time.Duration
	IncludeFirmware  bool
	Fresh            bool
	LogLevelStr      string
	LogLevel         slog.Level
	ShowVersion      bool
}

// Parse parses CLI flags with WP5_EXPORTER_* environment variable fallbacks.
// Precedence: CLI flag > environment variable > default.
func Parse(args []string, getenv func(string) string) (Config, error) {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}

	cfg := Config{
		ListenAddr:       DefaultListenAddr,
		SocketPath:       DefaultSocketPath,
		RPCTimeout:       DefaultRPCTimeout,
		CoalesceWindow:   DefaultCoalesceWindow,
		ConfigCacheTTL:   DefaultConfigCacheTTL,
		IncludeConfig:    DefaultIncludeConfig,
		FirmwareCacheTTL: DefaultFirmwareCacheTTL,
		IncludeFirmware:  DefaultIncludeFirmware,
		Fresh:            DefaultFresh,
		LogLevelStr:      DefaultLogLevel,
	}

	if v := strings.TrimSpace(getenv("WP5_EXPORTER_LISTEN_ADDR")); v != "" {
		cfg.ListenAddr = v
	}
	if v := strings.TrimSpace(getenv("WP5_EXPORTER_SOCKET")); v != "" {
		cfg.SocketPath = v
	}
	if v := strings.TrimSpace(getenv("WP5_EXPORTER_RPC_TIMEOUT")); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return Config{}, fmt.Errorf("invalid WP5_EXPORTER_RPC_TIMEOUT %q: %w", v, err)
		}
		cfg.RPCTimeout = d
	}
	if v := strings.TrimSpace(getenv("WP5_EXPORTER_COALESCE_WINDOW")); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return Config{}, fmt.Errorf("invalid WP5_EXPORTER_COALESCE_WINDOW %q: %w", v, err)
		}
		cfg.CoalesceWindow = d
	}
	if v := strings.TrimSpace(getenv("WP5_EXPORTER_CONFIG_CACHE_TTL")); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return Config{}, fmt.Errorf("invalid WP5_EXPORTER_CONFIG_CACHE_TTL %q: %w", v, err)
		}
		cfg.ConfigCacheTTL = d
	}
	if v := strings.TrimSpace(getenv("WP5_EXPORTER_INCLUDE_CONFIG")); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return Config{}, fmt.Errorf("invalid WP5_EXPORTER_INCLUDE_CONFIG %q: %w", v, err)
		}
		cfg.IncludeConfig = b
	}
	if v := strings.TrimSpace(getenv("WP5_EXPORTER_FIRMWARE_CACHE_TTL")); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return Config{}, fmt.Errorf("invalid WP5_EXPORTER_FIRMWARE_CACHE_TTL %q: %w", v, err)
		}
		cfg.FirmwareCacheTTL = d
	}
	if v := strings.TrimSpace(getenv("WP5_EXPORTER_INCLUDE_FIRMWARE")); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return Config{}, fmt.Errorf("invalid WP5_EXPORTER_INCLUDE_FIRMWARE %q: %w", v, err)
		}
		cfg.IncludeFirmware = b
	}
	if v := strings.TrimSpace(getenv("WP5_EXPORTER_FRESH")); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return Config{}, fmt.Errorf("invalid WP5_EXPORTER_FRESH %q: %w", v, err)
		}
		cfg.Fresh = b
	}
	if v := strings.TrimSpace(getenv("WP5_EXPORTER_LOG_LEVEL")); v != "" {
		cfg.LogLevelStr = v
	}

	fs := flag.NewFlagSet("wp5-exporter", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	fs.StringVar(&cfg.ListenAddr, "listen-addr", cfg.ListenAddr, "HTTP listen address (env: WP5_EXPORTER_LISTEN_ADDR)")
	fs.StringVar(&cfg.SocketPath, "socket", cfg.SocketPath, "Path to wp5d Unix socket (env: WP5_EXPORTER_SOCKET)")
	fs.DurationVar(&cfg.RPCTimeout, "rpc-timeout", cfg.RPCTimeout, "Timeout for wp5d RPC calls (env: WP5_EXPORTER_RPC_TIMEOUT)")
	fs.DurationVar(&cfg.CoalesceWindow, "coalesce-window", cfg.CoalesceWindow, "Scrape coalescing window; 0 disables (env: WP5_EXPORTER_COALESCE_WINDOW)")
	fs.DurationVar(&cfg.ConfigCacheTTL, "config-cache-ttl", cfg.ConfigCacheTTL, "Cache TTL for config.get; 0 disables caching (env: WP5_EXPORTER_CONFIG_CACHE_TTL)")
	fs.BoolVar(&cfg.IncludeConfig, "include-config", cfg.IncludeConfig, "Export cached config.get threshold metrics (env: WP5_EXPORTER_INCLUDE_CONFIG)")
	fs.DurationVar(&cfg.FirmwareCacheTTL, "firmware-cache-ttl", cfg.FirmwareCacheTTL, "Cache TTL for firmware.info; 0 disables caching (env: WP5_EXPORTER_FIRMWARE_CACHE_TTL)")
	fs.BoolVar(&cfg.IncludeFirmware, "include-firmware", cfg.IncludeFirmware, "Export cached firmware.info A/B slot and TBYB metrics (env: WP5_EXPORTER_INCLUDE_FIRMWARE)")
	fs.BoolVar(&cfg.Fresh, "fresh", cfg.Fresh, "Request fresh=true on status.get (env: WP5_EXPORTER_FRESH)")
	fs.StringVar(&cfg.LogLevelStr, "log-level", cfg.LogLevelStr, "Log level: debug|info|warn|error (env: WP5_EXPORTER_LOG_LEVEL)")
	fs.BoolVar(&cfg.ShowVersion, "version", false, "Print version and exit")

	if err := fs.Parse(args); err != nil {
		return Config{}, err
	}
	if fs.NArg() > 0 {
		return Config{}, fmt.Errorf("unexpected positional arguments: %v", fs.Args())
	}

	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Validate checks configuration invariants and resolves LogLevel.
func (c *Config) Validate() error {
	if c.ShowVersion {
		return nil
	}
	c.ListenAddr = strings.TrimSpace(c.ListenAddr)
	c.SocketPath = strings.TrimSpace(c.SocketPath)
	if c.ListenAddr == "" {
		return fmt.Errorf("listen-addr must not be empty")
	}
	if c.SocketPath == "" {
		return fmt.Errorf("socket must not be empty")
	}
	if c.RPCTimeout <= 0 {
		return fmt.Errorf("rpc-timeout must be > 0, got %s", c.RPCTimeout)
	}
	if c.CoalesceWindow < 0 {
		return fmt.Errorf("coalesce-window must be >= 0, got %s", c.CoalesceWindow)
	}
	if c.ConfigCacheTTL < 0 {
		return fmt.Errorf("config-cache-ttl must be >= 0, got %s", c.ConfigCacheTTL)
	}
	if c.FirmwareCacheTTL < 0 {
		return fmt.Errorf("firmware-cache-ttl must be >= 0, got %s", c.FirmwareCacheTTL)
	}

	lvl, norm, err := parseLogLevel(c.LogLevelStr)
	if err != nil {
		return err
	}
	c.LogLevel = lvl
	c.LogLevelStr = norm
	return nil
}

func parseLogLevel(s string) (slog.Level, string, error) {
	norm := strings.ToLower(strings.TrimSpace(s))
	switch norm {
	case "debug":
		return slog.LevelDebug, norm, nil
	case "info":
		return slog.LevelInfo, norm, nil
	case "warn", "warning":
		return slog.LevelWarn, "warn", nil
	case "error":
		return slog.LevelError, norm, nil
	default:
		return 0, "", fmt.Errorf("invalid log-level %q (expected debug|info|warn|error)", s)
	}
}

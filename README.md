# Witty Pi 5 Prometheus Exporter (`wp5-exporter`)

Standalone, zero-dependency Go Prometheus exporter for UUGear Witty Pi 5 hardware.
It reads exclusively from `wp5d`'s read-only NDJSON Unix socket (`/run/wp5d/wp5d.sock`) and serves Prometheus metrics on `:9185` (`/metrics` and `/healthz`).

- **Zero direct I2C access** (never opens `/dev/i2c-1` or takes `/var/lock/wittypi5_i2c.lock`).
- **Zero source coupling** to `witty-pi-5-software`.
- **Pure Go standard library** (zero external dependencies in `go.mod`, static `CGO_ENABLED=0` `arm64` binary).

---

## Architecture

```text
+------------------+     /run/wp5d/wp5d.sock     +-------------------+     HTTP :9185     +--------------------+
|  Witty Pi 5 HAT  | <---> wp5d (I2C owner) ---> |   wp5-exporter    | -----------------> |   Prometheus HA    |
|  (0x51, FW >=1.8 |       daemon.ping           |   (DynamicUser)   |   /metrics         |  (single or HA)    |
|   or extended)   |       status.get (cached)   |   500ms coalesce  |   /healthz         |  coalesced scrape  |
|                  |       config.get (60s TTL)  |                   +--------------------+--------------------+
|                  |       firmware.info (5m)    |                   |   JSONL (optional) +--------------------+
|                  |       log.live / log.tail   |   append & close  | -----------------> |   Alloy -> Loki    |
+------------------+                             +-------------------+   firmware.log     +--------------------+
```

- **Single-connection snapshots:** Each uncoalesced scrape opens one `AF_UNIX` connection to `wp5d` and runs `daemon.ping`, `status.get` (`fresh: false` by default), optional `config.get`, and optional `firmware.info` (when `ext_caps & 0x08 != 0`).
- **Scrape coalescing:** Concurrent scrapes (e.g., HA Prometheus peers) within `--coalesce-window` (default `500ms`) share a single `wp5d` round-trip.
- **Config & firmware TTL caches:** `config.get` is cached for `--config-cache-ttl` (default `60s`) and `firmware.info` for `--firmware-cache-ttl` (default `5m`). Both automatically invalidate if `wp5d` disconnects/reconnects, `ext_caps` changes, or `fw_version` changes (for `firmware.info`). Transient errors increment `wp5_scrape_errors_total{reason="config"|"firmware"}` while keeping `wp5_up 1`; `ENOSYS` on `firmware.info` is silently omitted.
- **Optional RP2350 firmware JSONL log shipping:** When `--firmware-log-file` is set, a background goroutine runs catch-up (`log.tail` + `log.live`) on startup/reconnect and polls `log.live` every `--firmware-log-interval` (default `60s`), deduplicating across wraps and restarts with a persisted 64-hash overlap window, appending compact JSONL records, and closing the file descriptor after each batch so external `logrotate` never needs `SIGHUP` or `copytruncate`.
- **Always HTTP 200 on `/metrics`:** Even when `wp5d` is unreachable or reports `connected: false`, `/metrics` returns `200 OK` with `wp5_up 0`, `wp5_scrape_duration_seconds`, and `wp5_scrape_errors_total{reason=...}` (no stale sensor gauges).

---

## Quickstart

```bash
# Build native & arm64 binaries (requires Go 1.27+)
make vet test build build-arm64

# Run locally against a live wp5d socket
./build/wp5-exporter-native --listen-addr=:9185 --socket=/run/wp5d/wp5d.sock

# Check endpoints
curl -fsS http://127.0.0.1:9185/healthz
curl -fsS http://127.0.0.1:9185/metrics | head -n 40
```

---

## Configuration (CLI Flags & Environment Variables)

Precedence: **CLI flag > `WP5_EXPORTER_*` environment variable > default**.

| Flag | Environment Variable | Default | Description |
| :--- | :--- | :--- | :--- |
| `--listen-addr` | `WP5_EXPORTER_LISTEN_ADDR` | `:9185` | HTTP listen address for `/metrics` and `/healthz` |
| `--socket` | `WP5_EXPORTER_SOCKET` | `/run/wp5d/wp5d.sock` | Path to `wp5d` read-only NDJSON Unix socket |
| `--rpc-timeout` | `WP5_EXPORTER_RPC_TIMEOUT` | `3s` | Timeout for `wp5d` Unix socket RPC calls |
| `--coalesce-window` | `WP5_EXPORTER_COALESCE_WINDOW` | `500ms` | Scrape coalescing window (`0` disables) |
| `--config-cache-ttl` | `WP5_EXPORTER_CONFIG_CACHE_TTL` | `60s` | Cache TTL for `config.get` (`0` disables caching) |
| `--include-config` | `WP5_EXPORTER_INCLUDE_CONFIG` | `true` | Export cached `config.get` threshold metrics |
| `--firmware-cache-ttl` | `WP5_EXPORTER_FIRMWARE_CACHE_TTL` | `5m` | Cache TTL for `firmware.info` (`0` disables caching) |
| `--include-firmware` | `WP5_EXPORTER_INCLUDE_FIRMWARE` | `true` | Export cached `firmware.info` A/B slot and TBYB metrics |
| `--firmware-log-file` | `WP5_EXPORTER_FIRMWARE_LOG_FILE` | `""` | Path to JSONL output file for RP2350 firmware logs (`""` disables) |
| `--firmware-log-state-file` | `WP5_EXPORTER_FIRMWARE_LOG_STATE_FILE` | `""` | Path to persisted SHA-256 cursor JSON (auto-defaults to `$STATE_DIRECTORY/firmware_log_cursor.json` when log file is enabled) |
| `--firmware-log-interval` | `WP5_EXPORTER_FIRMWARE_LOG_INTERVAL` | `60s` | Polling interval for `log.live` (minimum `5s`) |
| `--firmware-log-tail-kb` | `WP5_EXPORTER_FIRMWARE_LOG_TAIL_KB` | `16` | KiB to request from `log.tail` on startup, reconnect, or wrap (`1..64`) |
| `--firmware-log-drop-poll-noise` | `WP5_EXPORTER_FIRMWARE_LOG_DROP_POLL_NOISE` | `true` | Drop routine read-only polling admin noise (failures are always kept) |
| `--fresh` | `WP5_EXPORTER_FRESH` | `false` | Request `fresh=true` on `status.get` (keep `false` to use `wp5d`'s 1 s cache) |
| `--log-level` | `WP5_EXPORTER_LOG_LEVEL` | `info` | Structured log level (`debug\|info\|warn\|error`) |
| `--version` | — | — | Print version and Go runtime version, then exit `0` |

---

## Security Model

The packaged `wp5-exporter.service` runs under strict systemd least-privilege sandboxing:

- `DynamicUser=yes` (never `root`, never `i2c`, never `wittypi` write group)
- `NoNewPrivileges=yes`, `CapabilityBoundingSet=`, `AmbientCapabilities=`
- `ProtectSystem=strict`, `ProtectHome=yes`, `PrivateTmp=yes`, `PrivateDevices=yes`
- `ProtectKernelTunables=yes`, `ProtectKernelModules=yes`, `ProtectControlGroups=yes`
- `LockPersonality=yes`, `MemoryDenyWriteExecute=yes`
- `RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6`
- `SystemCallFilter=@system-service`

Because `wp5d` exposes its socket with mode `0666` and gates all mutating RPCs via `SO_PEERCRED`, the exporter can only ever invoke read-only methods (`daemon.ping`, `status.get`, `config.get`, `firmware.info`, `log.live`, `log.tail`). When optional firmware log shipping is enabled, systemd provides isolated writable paths via `LogsDirectory=wp5-exporter` (`/var/log/wp5-exporter`, mode `0755`) and `StateDirectory=wp5-exporter` (`/var/lib/wp5-exporter`, mode `0750`).

---

## Stock v1.8 vs Extended / OTA Firmware Compatibility

- **Stock Witty Pi 5 v1.8 (`ext_caps: 0`, `ext_telemetry: null`):**
  Exports all health, metadata (`ext_caps="0x00"`), power, thermal, state, RTC, DST, alarm, reason, and supported config metrics. Extended telemetry, extended config keys (`low_voltage_debounce`, `early_power_cut`), and `wp5_firmware_*` metrics are cleanly omitted (and `firmware.info` is never called).
- **Pre-OTA extended firmware (`ext_caps: 0x07`, non-null `ext_telemetry`):**
  Additionally exports `wp5_rpi_3v3_present`, `wp5_hw_watchdog_reboot`, `wp5_vin_recoverable`, `wp5_usb_msc_mounted`, `wp5_power_failovers`, `wp5_watchdog_resets`, `wp5_config_low_voltage_debounce_seconds`, and `wp5_config_early_power_cut`. `firmware.info` is not called.
- **OTA-capable firmware (`ext_caps: 0x0f`, `WP5_CAP_OTA_EXT = 0x08`):**
  Additionally queries read-only `firmware.info` and exports `wp5_firmware_partitioned`, `wp5_firmware_active_slot`, `wp5_firmware_target_slot`, `wp5_firmware_tbyb_pending`, `wp5_firmware_slot_size_bytes`, and `wp5_firmware_ota_state_info{state="..."}`. Older `wp5d` builds returning `ENOSYS` are silently ignored with `0` scrape errors.

---

## Debian Package (`arm64`) Build & Install

```bash
# Build static arm64 binary and .deb archive
make debpkg

# Install on Raspberry Pi (Debian / Raspberry Pi OS arm64)
sudo dpkg -i build/wp5-exporter_0.3.0-1_arm64.deb
sudo systemctl status wp5-exporter.service
```

Default settings can be overridden in `/etc/default/wp5-exporter`, and log rotation for `/var/log/wp5-exporter/*.log` is configured in `/etc/logrotate.d/wp5-exporter` (both marked as Debian conffiles so upgrades preserve local edits).

---

## Companion Repositories

- [Witty-Pi-5-Firmware (`@Plopli` fork)](https://github.com/Plopli/Witty-Pi-5-Firmware) — RP2350 firmware hardening, A/B live I2C OTA (`0xB065–0xB66B`), and backwards-compatible I2C protocol extensions (`0x39–0x3A`, `0x48–0x4F`, `0xA661–0xA964`).
- [Witty-Pi-5-Software (`@Plopli` fork)](https://github.com/Plopli/Witty-Pi-5-Software) — `wp5d` NDJSON Unix-socket daemon, `wp5ctl` CLI, NTP-aware RTC sync, and extended firmware auto-detection.

## AI-Assisted Development Disclosure

This project was developed via an **AI-assisted, human-directed workflow** (Gemini / Antigravity) under the technical direction of a human engineer (`@Plopli`):
- **Human-owned:** architecture, security model, metric schema, code review, and live physical testing on Raspberry Pi + Witty Pi 5 hardware.
- **AI-assisted:** implementation drafting, Go unit/race test generation, packaging scaffolding, and documentation.

## Documentation

- [docs/METRICS.md](./docs/METRICS.md) — Complete metric schema, Prometheus scrape config, and Alertmanager rules.

## License

BSD-3-Clause — see [LICENSE](./LICENSE).

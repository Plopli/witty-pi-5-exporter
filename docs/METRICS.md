# Metrics Reference & Prometheus Integration

`wp5-exporter` exposes metrics in Prometheus text exposition format `0.0.4` at `GET /metrics` (default `:9185`).

---

## 1. Metric Reference

### 1.1 Exporter Health & Metadata

| Metric | Type | Labels | Unit / Values | Availability |
| :--- | :--- | :--- | :--- | :--- |
| `wp5_up` | `gauge` | — | `1` if `daemon.ping` + `status.get` succeeded and `connected == true`, else `0` | Always |
| `wp5_scrape_duration_seconds` | `gauge` | — | seconds | Always |
| `wp5_scrape_errors_total` | `counter` | `reason="config\|connect\|decode\|disconnected\|firmware\|rpc\|timeout"` | count | Always |
| `wp5_daemon_connected` | `gauge` | — | `0\|1` | When `daemon.ping` succeeds |
| `wp5_daemon_ntp_synced` | `gauge` | — | `0\|1` | When `daemon.ping` succeeds |
| `wp5_daemon_last_rtc_sync_timestamp_seconds` | `gauge` | — | Unix seconds | When non-null |
| `wp5_info` | `gauge` | `model`, `fw_version`, `daemon_version`, `ext_caps` (`"0x0f"` / `"0x07"` / `"0x00"`) | `1` | When `daemon.ping` succeeds |

### 1.2 Core Power, Thermal, State & RTC (`wp5_up == 1`)

| Metric | Type | Labels | Unit / Values | Availability |
| :--- | :--- | :--- | :--- | :--- |
| `wp5_voltage_volts` | `gauge` | `rail="vusb"\|"vin"\|"vout"` | volts | Stock & Extended |
| `wp5_current_amperes` | `gauge` | `rail="iout"` | amperes | Stock & Extended |
| `wp5_power_watts` | `gauge` | — | watts (`vout_v * iout_a`) | Stock & Extended |
| `wp5_power_mode` | `gauge` | — | `0=VUSB`, `1=VIN`, `255=NONE` | Stock & Extended |
| `wp5_temperature_celsius` | `gauge` | — | °C | Stock & Extended |
| `wp5_rpi_state` | `gauge` | — | `0=OFF`, `1=STARTING`, `2=ON`, `3=STOPPING` | Stock & Extended |
| `wp5_script_in_use` | `gauge` | — | `0\|1` | Stock & Extended |
| `wp5_rtc_valid` | `gauge` | — | `0\|1` | Stock & Extended |
| `wp5_rtc_timestamp_seconds` | `gauge` | — | Unix seconds (local RTC wall clock) | When `rtc_valid == true` |
| `wp5_rtc_offset_seconds` | `gauge` | — | seconds (`system - rtc`) | When `rtc_valid == true` |
| `wp5_dst_enabled` | `gauge` | — | `0\|1` | When `dst != null` |
| `wp5_dst_applied` | `gauge` | — | `0\|1` | When `dst != null` |
| `wp5_dst_offset_seconds` | `gauge` | — | seconds (`offset_minutes * 60`) | When `dst != null` |
| `wp5_startup_alarm_configured` | `gauge` | — | `0\|1` | Stock & Extended |
| `wp5_shutdown_alarm_configured` | `gauge` | — | `0\|1` | Stock & Extended |
| `wp5_startup_reason_info` | `gauge` | `reason="<text>"` | `1` | Stock & Extended |
| `wp5_shutdown_reason_info` | `gauge` | `reason="<text>"` | `1` | Stock & Extended |

### 1.3 Extended Firmware Telemetry (`ext_telemetry != null`)

| Metric | Type | Labels | Unit / Values | Availability |
| :--- | :--- | :--- | :--- | :--- |
| `wp5_rpi_3v3_present` | `gauge` | — | `0\|1` | Extended only |
| `wp5_hw_watchdog_reboot` | `gauge` | — | `0\|1` (RP2350 MCU boot triggered by hardware watchdog) | Extended only |
| `wp5_vin_recoverable` | `gauge` | — | `0\|1` | Extended only |
| `wp5_usb_msc_mounted` | `gauge` | — | `0\|1` | Extended only |
| `wp5_power_failovers` | `gauge` | — | `0..255` (8-bit saturating Vusb/Vin power failover count, persisted across hibernation) | Extended only |
| `wp5_watchdog_resets` | `gauge` | — | `0..255` (8-bit saturating Raspberry Pi missed-heartbeat watchdog power-cycle count, persisted across hibernation) | Extended only |

### 1.4 Cached Config Thresholds (`--include-config=true`, cached 60 s)

| Metric | Type | Source `config.get` Key | Availability |
| :--- | :--- | :--- | :--- |
| `wp5_config_low_voltage_threshold_volts` | `gauge` | `low_voltage_threshold` | If key present |
| `wp5_config_recovery_voltage_threshold_volts` | `gauge` | `recovery_voltage_threshold` | If key present |
| `wp5_config_over_temp_celsius` | `gauge` | `over_temp_point` | If key present |
| `wp5_config_over_temp_action` | `gauge` | `over_temp_action` (`0=none, 1=startup, 2=shutdown`) | If key present |
| `wp5_config_below_temp_celsius` | `gauge` | `below_temp_point` | If key present |
| `wp5_config_below_temp_action` | `gauge` | `below_temp_action` (`0=none, 1=startup, 2=shutdown`) | If key present |
| `wp5_config_power_cut_delay_seconds` | `gauge` | `power_cut_delay` | If key present |
| `wp5_config_pulse_interval_seconds` | `gauge` | `pulse_interval` (POWMAN hibernation wake pulse interval) | If key present |
| `wp5_config_ps_priority` | `gauge` | `ps_priority` (`0=USB, 1=Vin`) | If key present |
| `wp5_config_watchdog_missed_limit` | `gauge` | `watchdog` | If key present |
| `wp5_config_log_to_file` | `gauge` | `log_to_file` (`0\|1`) | If key present |
| `wp5_config_vin_hot_standby` | `gauge` | `vin_hot_standby` (`0\|1`) | FW >= 1.5, non-Mini |
| `wp5_config_voltage_confirm_samples` | `gauge` | `voltage_confirm_count` (extra ADC confirmation re-read samples, `0..5`) | FW >= 1.8 |
| `wp5_config_low_voltage_debounce_seconds` | `gauge` | `low_voltage_debounce` | Extended only |
| `wp5_config_early_power_cut` | `gauge` | `early_power_cut` | Extended only |

### 1.5 Firmware A/B Slot & OTA Status (`--include-firmware=true`, `ext_caps & 0x08 != 0`, cached 5 m)

| Metric | Type | Labels | Unit / Values | Availability |
| :--- | :--- | :--- | :--- | :--- |
| `wp5_firmware_partitioned` | `gauge` | — | `0\|1` | OTA firmware & `wp5d` supporting `firmware.info` |
| `wp5_firmware_active_slot` | `gauge` | — | `0=A`, `1=B` | When `partitioned == true` |
| `wp5_firmware_target_slot` | `gauge` | — | `0=A`, `1=B` | When `partitioned == true` |
| `wp5_firmware_tbyb_pending` | `gauge` | — | `0\|1` (uncommitted Try-Before-You-Buy boot) | OTA firmware & `wp5d` supporting `firmware.info` |
| `wp5_firmware_slot_size_bytes` | `gauge` | — | bytes | When `partitioned == true` |
| `wp5_firmware_ota_state_info` | `gauge` | `state="idle\|receiving\|verified"` | `1` | When `ota_state != ""` |

On stock v1.8 (`ext_caps=0x00`) and pre-OTA extended firmware (`ext_caps=0x07`), `firmware.info` is never called and all `wp5_firmware_*` metrics are omitted. If an older `wp5d` returns `ENOSYS`, metrics are silently omitted without incrementing `wp5_scrape_errors_total{reason="firmware"}`.

### 1.6 Firmware Log Shipper Self-Metrics (when `--firmware-log-file != ""`)

| Metric | Type | Labels | Unit / Values | Availability |
| :--- | :--- | :--- | :--- | :--- |
| `wp5_firmware_log_lines_exported_total` | `counter` | — | count | When `--firmware-log-file` is set (always emitted, even if `wp5_up == 0`) |
| `wp5_firmware_log_sync_errors_total` | `counter` | — | count | When `--firmware-log-file` is set |
| `wp5_firmware_log_last_sync_timestamp_seconds` | `gauge` | — | Unix seconds (`0` until first sync) | When `--firmware-log-file` is set |

#### JSONL Output Schema (`/var/log/wp5-exporter/firmware.log`)

Each exported line is a self-contained JSON object flushed via `O_CREATE|O_WRONLY|O_APPEND` (`0644`) and closed immediately (safe with standard `logrotate` rename + create without `SIGHUP` or `copytruncate`):

```json
{"ts":"2026-12-21T18:09:30.500Z","hat_ts":"12-21 19:09:30.500","hat_ts_valid":true,"source":"live","level":"info","event":"ota","msg":"OTA verify OK: slot=1 size=183464"}
```

- `ts`: UTC RFC 3339 millisecond timestamp (uses `now.UTC()` when `hat_ts_valid == false`, e.g., pre-RTC `01-01 00:00:` lines or >24 h clock skew).
- `hat_ts`: Original `[MM-DD HH:MM:SS.mmm]` timestamp emitted by the RP2350 firmware.
- `hat_ts_valid`: `true` if `hat_ts` resolved cleanly within ±24 h of host `now`.
- `source`: `"tail"` (flash catch-up / wrap recovery) or `"live"` (RAM ring buffer).
- `level`: `"error"`, `"warn"`, or `"info"`.
- `event`: Low-cardinality category (`warm_reboot`, `ota`, `temp_alert`, `hibernate`, `rtc_alarm`, `button`, `schedule`, `config`, `power`, `admin`, `general`).
- **Deduplication:** An ordered 64-entry window of raw-line SHA-256 hashes is persisted atomically to `--firmware-log-state-file` (auto-defaulting to `$STATE_DIRECTORY/firmware_log_cursor.json` under systemd). Routine read-only polling noise (`Admin CMD: Log RAM Snapshot|Log Tail|OTA Info`, `Chunk: N bytes...`, `Admin CMD: File Download Next`, `Download complete`) is dropped before hashing when `--firmware-log-drop-poll-noise=true`; error/failure lines are always preserved.

#### Grafana Alloy Pipeline Snippet (Loki)

```hcl
loki.write "default" {
  endpoint {
    url = "http://loki:3100/loki/api/v1/push"
  }
}

local.file_match "wp5_firmware_logs" {
  path_targets = [{
    __path__ = "/var/log/wp5-exporter/firmware.log",
    job      = "witty_pi_5_firmware",
    host     = constants.hostname,
  }]
}

loki.source.file "wp5_firmware_logs" {
  targets    = local.file_match.wp5_firmware_logs.targets
  forward_to = [loki.process.wp5_firmware_logs.receiver]
}

loki.process "wp5_firmware_logs" {
  forward_to = [loki.write.default.receiver]

  stage.json {
    expressions = {
      ts     = "ts",
      level  = "level",
      event  = "event",
      source = "source",
    }
  }

  stage.labels {
    values = {
      level  = "",
      event  = "",
      source = "",
    }
  }

  stage.timestamp {
    source = "ts"
    format = "RFC3339Nano"
  }
}

local.file_match "wp5d_logs" {
  path_targets = [{
    __path__ = "/var/log/wp5d.log",
    job      = "wp5d",
    host     = constants.hostname,
  }]
}

loki.source.file "wp5d_logs" {
  targets    = local.file_match.wp5d_logs.targets
  forward_to = [loki.write.default.receiver]
}
```

---

## 2. Prometheus Scrape Job

```yaml
scrape_configs:
  - job_name: "witty_pi_5"
    scrape_interval: 15s
    scrape_timeout: 5s
    static_configs:
      - targets: ["<pi-host-1>:9185"]
        labels: { instance: "rpi-node-01" }
      - targets: ["<pi-host-2>:9185"]
        labels: { instance: "rpi-node-02" }
```

Ensure TCP `9185` is reachable from your Prometheus scraper(s).

---

## 3. Recommended Alertmanager Rules

```yaml
groups:
  - name: witty_pi_5_alerts
    rules:
      - alert: Wp5ExporterDown
        expr: (up{job="witty_pi_5"} == 0) or (wp5_up{job="witty_pi_5"} == 0)
        for: 2m
        labels:
          severity: warning
        annotations:
          summary: "Witty Pi 5 exporter down or wp5d unreachable on {{ $labels.instance }}"

      - alert: Wp5SupplyVoltageLow
        expr: wp5_voltage_volts{job="witty_pi_5",rail="vout"} < 4.75
        for: 2m
        labels:
          severity: critical
        annotations:
          summary: "Witty Pi 5 Vout below 4.75V on {{ $labels.instance }} ({{ $value }}V)"

      - alert: Wp5RtcDriftHigh
        expr: abs(wp5_rtc_offset_seconds{job="witty_pi_5"}) > 10
        for: 5m
        labels:
          severity: warning
        annotations:
          summary: "Witty Pi 5 RTC drift > 10s on {{ $labels.instance }} ({{ $value }}s)"

      - alert: Wp5HwWatchdogReboot
        expr: wp5_hw_watchdog_reboot{job="witty_pi_5"} == 1
        for: 1m
        labels:
          severity: warning
        annotations:
          summary: "Witty Pi 5 RP2350 MCU last boot was triggered by hardware watchdog on {{ $labels.instance }}"

      - alert: Wp5PowerFailover
        expr: changes(wp5_power_failovers{job="witty_pi_5"}[15m]) > 0
        for: 0m
        labels:
          severity: warning
        annotations:
          summary: "Witty Pi 5 power failover count changed on {{ $labels.instance }}"

      - alert: Wp5WatchdogReset
        expr: changes(wp5_watchdog_resets{job="witty_pi_5"}[15m]) > 0
        for: 0m
        labels:
          severity: critical
        annotations:
          summary: "Witty Pi 5 Pi missed-heartbeat watchdog reset count incremented on {{ $labels.instance }}"

      - alert: Wp5TemperatureHigh
        expr: wp5_temperature_celsius{job="witty_pi_5"} > 55
        for: 5m
        labels:
          severity: warning
        annotations:
          summary: "Witty Pi 5 board temperature > 55C on {{ $labels.instance }} ({{ $value }}C)"

      - alert: Wp5FirmwareTbybPending
        expr: wp5_firmware_tbyb_pending{job="witty_pi_5"} == 1
        for: 1m
        labels:
          severity: warning
        annotations:
          summary: "Witty Pi 5 firmware TBYB boot uncommitted on {{ $labels.instance }}"
```

*(Note: `wp5_power_failovers` and `wp5_watchdog_resets` are 8-bit saturating gauges `0..255`, so `changes(...[15m]) > 0` reliably catches events without false positives on reboot.)*

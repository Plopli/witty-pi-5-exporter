package collector

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/Plopli/witty-pi-5-exporter/internal/promtext"
	"github.com/Plopli/witty-pi-5-exporter/internal/wp5rpc"
)

// Session defines the minimal wp5d RPC session operations used by Collector.
type Session interface {
	Ping() (wp5rpc.PingResult, error)
	Status(fresh bool) (wp5rpc.StatusResult, error)
	ConfigAll() (map[string]float64, error)
	FirmwareInfo() (wp5rpc.FirmwareInfoResult, error)
	Close() error
}

// Opener opens a wp5d RPC session.
type Opener interface {
	Open(ctx context.Context) (Session, error)
}

type wp5rpcAdapter struct {
	client *wp5rpc.Client
}

func (a wp5rpcAdapter) Open(ctx context.Context) (Session, error) {
	return a.client.Open(ctx)
}

// Options configures Collector behavior.
type Options struct {
	RPCTimeout       time.Duration
	CoalesceWindow   time.Duration
	ConfigCacheTTL   time.Duration
	IncludeConfig    bool
	FirmwareCacheTTL time.Duration
	IncludeFirmware  bool
	Fresh            bool
	LogShipStats     func() (linesExported uint64, syncErrors uint64, lastSyncUnix float64)
	Now              func() time.Time
	Location         *time.Location
	Logger           *slog.Logger
}

var errorReasons = []string{
	"config",
	"connect",
	"decode",
	"disconnected",
	"firmware",
	"rpc",
	"timeout",
}

type configMetricSpec struct {
	key    string
	metric string
	help   string
}

var configMetrics = []configMetricSpec{
	{"low_voltage_threshold", "wp5_config_low_voltage_threshold_volts", "Configured low-voltage shutdown threshold in volts."},
	{"recovery_voltage_threshold", "wp5_config_recovery_voltage_threshold_volts", "Configured recovery voltage threshold in volts."},
	{"over_temp_point", "wp5_config_over_temp_celsius", "Configured over-temperature action threshold in degrees Celsius."},
	{"over_temp_action", "wp5_config_over_temp_action", "Configured over-temperature action (0=none, 1=startup, 2=shutdown)."},
	{"below_temp_point", "wp5_config_below_temp_celsius", "Configured below-temperature action threshold in degrees Celsius."},
	{"below_temp_action", "wp5_config_below_temp_action", "Configured below-temperature action (0=none, 1=startup, 2=shutdown)."},
	{"power_cut_delay", "wp5_config_power_cut_delay_seconds", "Configured delay before cutting power after shutdown in seconds."},
	{"pulse_interval", "wp5_config_pulse_interval_seconds", "Configured POWMAN hibernation wake pulse interval in seconds."},
	{"ps_priority", "wp5_config_ps_priority", "Configured power source priority (0=USB, 1=Vin)."},
	{"watchdog", "wp5_config_watchdog_missed_limit", "Configured watchdog missed heartbeat limit."},
	{"log_to_file", "wp5_config_log_to_file", "Whether firmware file logging is enabled (0=no, 1=yes)."},
	{"vin_hot_standby", "wp5_config_vin_hot_standby", "Whether Vin hot-standby mode is enabled (0=no, 1=yes)."},
	{"voltage_confirm_count", "wp5_config_voltage_confirm_samples", "Configured extra ADC confirmation re-read samples before voltage threshold actions (0..5)."},
	{"low_voltage_debounce", "wp5_config_low_voltage_debounce_seconds", "Configured low-voltage debounce window in seconds."},
	{"early_power_cut", "wp5_config_early_power_cut", "Whether early power cut is enabled (0=no, 1=yes)."},
}

type scrapeFlight struct {
	done chan struct{}
	body []byte
}

// Collector scrapes wp5d, coalesces concurrent requests, caches config.get,
// and renders Prometheus text exposition output.
type Collector struct {
	opener Opener
	opts   Options
	logger *slog.Logger
	nowFn  func() time.Time
	loc    *time.Location

	mu               sync.Mutex
	inFlight         *scrapeFlight
	lastScrape       []byte
	lastScrapeAt     time.Time
	errCounts        map[string]uint64
	cachedConfig     map[string]float64
	configCachedAt   time.Time
	configExtCaps    int
	cachedFirmware   *wp5rpc.FirmwareInfoResult
	firmwareCachedAt time.Time
	firmwareExtCaps  int
	firmwareVersion  string
	wasConnected     bool
}

// New constructs a Collector backed by a *wp5rpc.Client.
func New(client *wp5rpc.Client, opts Options) *Collector {
	return NewWithOpener(wp5rpcAdapter{client: client}, opts)
}

// NewWithOpener constructs a Collector using a custom Opener (useful for testing).
func NewWithOpener(opener Opener, opts Options) *Collector {
	if opts.RPCTimeout <= 0 {
		opts.RPCTimeout = 3 * time.Second
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	loc := opts.Location
	if loc == nil {
		loc = time.Local
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}

	errCounts := make(map[string]uint64, len(errorReasons))
	for _, r := range errorReasons {
		errCounts[r] = 0
	}

	return &Collector{
		opener:    opener,
		opts:      opts,
		logger:    logger,
		nowFn:     nowFn,
		loc:       loc,
		errCounts: errCounts,
	}
}

// Collect returns the Prometheus exposition payload for the current scrape.
// Concurrent calls share a single in-flight wp5d round-trip, and calls within
// CoalesceWindow reuse the last rendered snapshot.
func (c *Collector) Collect(ctx context.Context) []byte {
	now := c.nowFn()

	c.mu.Lock()
	if c.opts.CoalesceWindow > 0 && len(c.lastScrape) > 0 && now.Sub(c.lastScrapeAt) >= 0 && now.Sub(c.lastScrapeAt) < c.opts.CoalesceWindow {
		body := make([]byte, len(c.lastScrape))
		copy(body, c.lastScrape)
		c.mu.Unlock()
		return body
	}
	if c.inFlight != nil {
		flight := c.inFlight
		c.mu.Unlock()
		select {
		case <-flight.done:
			body := make([]byte, len(flight.body))
			copy(body, flight.body)
			return body
		case <-ctx.Done():
			return c.renderCancelled()
		}
	}
	flight := &scrapeFlight{done: make(chan struct{})}
	c.inFlight = flight
	c.mu.Unlock()

	scrapeCtx, cancel := context.WithTimeout(context.Background(), c.opts.RPCTimeout)
	body := c.scrapeOnce(scrapeCtx)
	cancel()

	c.mu.Lock()
	flight.body = body
	c.lastScrape = body
	c.lastScrapeAt = c.nowFn()
	c.inFlight = nil
	close(flight.done)
	c.mu.Unlock()

	out := make([]byte, len(body))
	copy(out, body)
	return out
}

func (c *Collector) scrapeOnce(ctx context.Context) []byte {
	start := c.nowFn()

	var (
		ping      *wp5rpc.PingResult
		status    *wp5rpc.StatusResult
		fwInfo    *wp5rpc.FirmwareInfoResult
		cfgMap    map[string]float64
		up        bool
		scrapeErr string
	)

	sess, err := c.opener.Open(ctx)
	if err != nil {
		scrapeErr = string(wp5rpc.ClassifyError(err))
		c.logger.Warn("wp5d connect failed", "reason", scrapeErr, "error", err)
		c.invalidateOnDisconnect(scrapeErr)
	} else {
		defer func() { _ = sess.Close() }()

		p, err := sess.Ping()
		if err != nil {
			scrapeErr = string(wp5rpc.ClassifyError(err))
			c.logger.Warn("wp5d daemon.ping failed", "reason", scrapeErr, "error", err)
			c.invalidateOnDisconnect(scrapeErr)
		} else {
			ping = &p
			if !p.Connected {
				scrapeErr = "disconnected"
				c.logger.Warn("wp5d reports device disconnected")
				c.invalidateOnDisconnect(scrapeErr)
			} else {
				st, err := sess.Status(c.opts.Fresh)
				if err != nil {
					scrapeErr = string(wp5rpc.ClassifyError(err))
					c.logger.Warn("wp5d status.get failed", "reason", scrapeErr, "error", err)
					c.invalidateOnDisconnect(scrapeErr)
				} else {
					status = &st
					up = true
					extCaps := st.ExtCaps
					if extCaps == 0 {
						extCaps = p.ExtCaps
					}
					fwVersion := ""
					if st.FWVersion != nil && *st.FWVersion != "" {
						fwVersion = *st.FWVersion
					} else if p.FWVersion != nil && *p.FWVersion != "" {
						fwVersion = *p.FWVersion
					}
					cfgMap = c.resolveConfig(sess, extCaps)
					fwInfo = c.resolveFirmware(sess, (extCaps&wp5rpc.CapOTAExt) != 0, extCaps, fwVersion)
					c.mu.Lock()
					c.wasConnected = true
					c.mu.Unlock()
				}
			}
		}
	}

	duration := c.nowFn().Sub(start).Seconds()
	if duration < 0 {
		duration = 0
	}

	errSnapshot := c.snapshotErrCounts()
	return c.render(up, duration, errSnapshot, ping, status, fwInfo, cfgMap, c.nowFn())
}

func (c *Collector) invalidateOnDisconnect(reason string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if reason != "" {
		c.errCounts[reason]++
	}
	c.wasConnected = false
	c.cachedConfig = nil
	c.configCachedAt = time.Time{}
	c.configExtCaps = 0
	c.cachedFirmware = nil
	c.firmwareCachedAt = time.Time{}
	c.firmwareExtCaps = 0
	c.firmwareVersion = ""
}

func (c *Collector) resolveConfig(sess Session, extCaps int) map[string]float64 {
	if !c.opts.IncludeConfig {
		return nil
	}

	now := c.nowFn()
	c.mu.Lock()
	sameEpoch := c.wasConnected && c.configExtCaps == extCaps && c.cachedConfig != nil
	freshEnough := sameEpoch && c.opts.ConfigCacheTTL > 0 && now.Sub(c.configCachedAt) >= 0 && now.Sub(c.configCachedAt) < c.opts.ConfigCacheTTL
	var cachedCopy map[string]float64
	if sameEpoch {
		cachedCopy = cloneConfig(c.cachedConfig)
	}
	c.mu.Unlock()

	if freshEnough {
		return cachedCopy
	}

	cfg, err := sess.ConfigAll()
	if err != nil {
		c.logger.Warn("wp5d config.get failed", "error", err)
		c.mu.Lock()
		c.errCounts["config"]++
		c.mu.Unlock()
		return cachedCopy
	}

	c.mu.Lock()
	c.cachedConfig = cloneConfig(cfg)
	c.configCachedAt = c.nowFn()
	c.configExtCaps = extCaps
	c.mu.Unlock()
	return cfg
}

func (c *Collector) resolveFirmware(sess Session, otaSupported bool, extCaps int, fwVersion string) *wp5rpc.FirmwareInfoResult {
	if !c.opts.IncludeFirmware || !otaSupported {
		c.mu.Lock()
		c.cachedFirmware = nil
		c.firmwareCachedAt = time.Time{}
		c.firmwareExtCaps = extCaps
		c.firmwareVersion = fwVersion
		c.mu.Unlock()
		return nil
	}

	now := c.nowFn()
	c.mu.Lock()
	sameEpoch := c.wasConnected &&
		c.firmwareExtCaps == extCaps &&
		c.firmwareVersion == fwVersion &&
		c.cachedFirmware != nil
	freshEnough := sameEpoch &&
		c.opts.FirmwareCacheTTL > 0 &&
		now.Sub(c.firmwareCachedAt) >= 0 &&
		now.Sub(c.firmwareCachedAt) < c.opts.FirmwareCacheTTL
	var cachedCopy *wp5rpc.FirmwareInfoResult
	if sameEpoch {
		cp := *c.cachedFirmware
		cachedCopy = &cp
	}
	c.mu.Unlock()

	if freshEnough {
		return cachedCopy
	}

	fw, err := sess.FirmwareInfo()
	if err != nil {
		var rpcErr *wp5rpc.RPCError
		if errors.As(err, &rpcErr) && rpcErr.Code == "ENOSYS" {
			c.mu.Lock()
			c.cachedFirmware = nil
			c.firmwareCachedAt = time.Time{}
			c.firmwareExtCaps = extCaps
			c.firmwareVersion = fwVersion
			c.mu.Unlock()
			return nil
		}
		c.logger.Warn("wp5d firmware.info failed", "error", err)
		c.mu.Lock()
		c.errCounts["firmware"]++
		c.mu.Unlock()
		return cachedCopy
	}

	cp := fw
	c.mu.Lock()
	c.cachedFirmware = &cp
	c.firmwareCachedAt = c.nowFn()
	c.firmwareExtCaps = extCaps
	c.firmwareVersion = fwVersion
	c.mu.Unlock()
	return &fw
}

func (c *Collector) snapshotErrCounts() map[string]uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[string]uint64, len(c.errCounts))
	for k, v := range c.errCounts {
		out[k] = v
	}
	return out
}

func (c *Collector) renderCancelled() []byte {
	c.mu.Lock()
	errSnapshot := make(map[string]uint64, len(c.errCounts))
	for k, v := range c.errCounts {
		errSnapshot[k] = v
	}
	c.mu.Unlock()
	return c.render(false, 0, errSnapshot, nil, nil, nil, nil, c.nowFn())
}

func (c *Collector) render(
	up bool,
	durationSec float64,
	errCounts map[string]uint64,
	ping *wp5rpc.PingResult,
	status *wp5rpc.StatusResult,
	fwInfo *wp5rpc.FirmwareInfoResult,
	cfg map[string]float64,
	now time.Time,
) []byte {
	w := promtext.NewWriter()

	must(w.WriteGauge("wp5_up", "1 if wp5d daemon.ping and status.get succeeded with a connected device.", boolToFloat(up)))
	must(w.WriteGauge("wp5_scrape_duration_seconds", "Duration of the last wp5d scrape in seconds.", durationSec))
	for _, reason := range errorReasons {
		must(w.WriteCounter("wp5_scrape_errors_total", "Total number of wp5d scrape errors by reason.", float64(errCounts[reason]), promtext.Label{Name: "reason", Value: reason}))
	}

	if c.opts.LogShipStats != nil {
		linesExported, syncErrors, lastSyncUnix := c.opts.LogShipStats()
		must(w.WriteCounter("wp5_firmware_log_lines_exported_total", "Total number of RP2350 firmware log lines exported to JSONL.", float64(linesExported)))
		must(w.WriteCounter("wp5_firmware_log_sync_errors_total", "Total number of errors encountered while syncing RP2350 firmware logs.", float64(syncErrors)))
		must(w.WriteGauge("wp5_firmware_log_last_sync_timestamp_seconds", "Unix timestamp of the last successful RP2350 firmware log sync.", lastSyncUnix))
	}

	if ping != nil {
		must(w.WriteGauge("wp5_daemon_connected", "1 if wp5d reports an attached Witty Pi 5 device.", boolToFloat(ping.Connected)))
		must(w.WriteGauge("wp5_daemon_ntp_synced", "1 if wp5d reports the host clock is NTP-synchronized.", boolToFloat(ping.NTPSynced)))
		if ping.LastRTCSyncEpoch != nil {
			must(w.WriteGauge("wp5_daemon_last_rtc_sync_timestamp_seconds", "Unix timestamp of the last RTC sync performed by wp5d.", float64(*ping.LastRTCSyncEpoch)))
		}

		model := ping.Model
		fwVersion := "unknown"
		if ping.FWVersion != nil && *ping.FWVersion != "" {
			fwVersion = *ping.FWVersion
		}
		extCaps := ping.ExtCaps
		if status != nil {
			if status.Model != "" {
				model = status.Model
			}
			if status.FWVersion != nil && *status.FWVersion != "" {
				fwVersion = *status.FWVersion
			}
			if status.ExtCaps != 0 {
				extCaps = status.ExtCaps
			}
		}
		must(w.WriteGauge(
			"wp5_info",
			"Static metadata about the Witty Pi 5 hardware, firmware, and wp5d daemon.",
			1,
			promtext.Label{Name: "model", Value: model},
			promtext.Label{Name: "fw_version", Value: fwVersion},
			promtext.Label{Name: "daemon_version", Value: ping.Version},
			promtext.Label{Name: "ext_caps", Value: fmt.Sprintf("0x%02x", extCaps)},
		))
	}

	if !up || status == nil {
		return w.Bytes()
	}

	must(w.WriteGauge("wp5_voltage_volts", "Witty Pi 5 measured voltage by rail in volts.", status.VusbV, promtext.Label{Name: "rail", Value: "vusb"}))
	must(w.WriteGauge("wp5_voltage_volts", "Witty Pi 5 measured voltage by rail in volts.", status.VinV, promtext.Label{Name: "rail", Value: "vin"}))
	must(w.WriteGauge("wp5_voltage_volts", "Witty Pi 5 measured voltage by rail in volts.", status.VoutV, promtext.Label{Name: "rail", Value: "vout"}))
	must(w.WriteGauge("wp5_current_amperes", "Witty Pi 5 measured current by rail in amperes.", status.IoutA, promtext.Label{Name: "rail", Value: "iout"}))
	must(w.WriteGauge("wp5_power_watts", "Derived Witty Pi 5 output power (vout_v * iout_a) in watts.", status.VoutV*status.IoutA))
	must(w.WriteGauge("wp5_power_mode", "Active power input mode (0=VUSB, 1=VIN, 255=NONE).", float64(status.PowerMode)))
	must(w.WriteGauge("wp5_temperature_celsius", "Witty Pi 5 board temperature in degrees Celsius.", status.TemperatureC))
	must(w.WriteGauge("wp5_rpi_state", "Raspberry Pi power state reported by Witty Pi 5 (0=OFF, 1=STARTING, 2=ON, 3=STOPPING).", float64(status.RPiState)))
	must(w.WriteGauge("wp5_script_in_use", "1 if a Witty Pi 5 schedule script is currently active.", boolToFloat(status.ScriptInUse)))
	must(w.WriteGauge("wp5_rtc_valid", "1 if the Witty Pi 5 RTC reports a valid date and time.", boolToFloat(status.RTCValid)))

	if status.RTCValid && status.RTCTime != nil {
		rt := status.RTCTime
		rtcWall := time.Date(rt.Year, time.Month(rt.Month), rt.Day, rt.Hour, rt.Minute, rt.Second, 0, c.loc)
		must(w.WriteGauge("wp5_rtc_timestamp_seconds", "Witty Pi 5 RTC wall clock expressed as a Unix timestamp.", float64(rtcWall.Unix())))
		must(w.WriteGauge("wp5_rtc_offset_seconds", "System clock minus Witty Pi 5 RTC wall clock in seconds.", now.Sub(rtcWall).Seconds()))
	}

	if status.DST != nil {
		must(w.WriteGauge("wp5_dst_enabled", "1 if DST rule adjustment is enabled in Witty Pi 5.", boolToFloat(status.DST.Enabled)))
		must(w.WriteGauge("wp5_dst_applied", "1 if DST offset is currently applied to the Witty Pi 5 RTC.", boolToFloat(status.DST.Applied)))
		must(w.WriteGauge("wp5_dst_offset_seconds", "Configured DST offset in seconds.", float64(status.DST.OffsetMinutes*60)))
	}

	must(w.WriteGauge("wp5_startup_alarm_configured", "1 if a startup alarm is currently configured.", boolToFloat(status.StartupAlarm.Valid)))
	must(w.WriteGauge("wp5_shutdown_alarm_configured", "1 if a shutdown alarm is currently configured.", boolToFloat(status.ShutdownAlarm.Valid)))
	must(w.WriteGauge("wp5_startup_reason_info", "Most recent startup reason reported by Witty Pi 5.", 1, promtext.Label{Name: "reason", Value: status.StartupReason}))
	must(w.WriteGauge("wp5_shutdown_reason_info", "Most recent shutdown reason reported by Witty Pi 5.", 1, promtext.Label{Name: "reason", Value: status.ShutdownReason}))

	if ext := status.ExtTelemetry; ext != nil {
		must(w.WriteGauge("wp5_rpi_3v3_present", "1 if the Raspberry Pi 3.3V rail is present (extended firmware).", boolToFloat(ext.RPi3V3Present)))
		must(w.WriteGauge("wp5_hw_watchdog_reboot", "1 if the last RP2350 MCU boot was triggered by the hardware watchdog (extended firmware).", boolToFloat(ext.HWWdogReboot)))
		must(w.WriteGauge("wp5_vin_recoverable", "1 if Vin is flagged recoverable after a low-voltage cut (extended firmware).", boolToFloat(ext.VinRecoverable)))
		must(w.WriteGauge("wp5_usb_msc_mounted", "1 if Witty Pi 5 USB mass storage is currently mounted (extended firmware).", boolToFloat(ext.USBMscMounted)))
		must(w.WriteGauge("wp5_power_failovers", "8-bit saturating Vusb/Vin power failover count persisted across hibernation (0..255).", float64(ext.FailoverCount)))
		must(w.WriteGauge("wp5_watchdog_resets", "8-bit saturating Raspberry Pi missed-heartbeat watchdog power-cycle count persisted across hibernation (0..255).", float64(ext.WatchdogResets)))
	}

	if fwInfo != nil {
		must(w.WriteGauge("wp5_firmware_partitioned", "1 if the RP2350 flash uses an A/B OTA partition table.", boolToFloat(fwInfo.Partitioned)))
		if fwInfo.Partitioned {
			must(w.WriteGauge("wp5_firmware_active_slot", "Active RP2350 A/B firmware partition slot (0=A, 1=B).", float64(fwInfo.ActiveSlot)))
			must(w.WriteGauge("wp5_firmware_target_slot", "Target RP2350 A/B firmware partition slot for next OTA update (0=A, 1=B).", float64(fwInfo.TargetSlot)))
		}
		must(w.WriteGauge("wp5_firmware_tbyb_pending", "1 if the active firmware boot is an uncommitted Try-Before-You-Buy image.", boolToFloat(fwInfo.TBYBPending)))
		if fwInfo.Partitioned {
			must(w.WriteGauge("wp5_firmware_slot_size_bytes", "Size of each RP2350 A/B firmware slot in bytes.", float64(fwInfo.SlotSize)))
		}
		if fwInfo.OTAState != "" {
			must(w.WriteGauge("wp5_firmware_ota_state_info", "Current firmware OTA session state.", 1, promtext.Label{Name: "state", Value: fwInfo.OTAState}))
		}
	}

	if c.opts.IncludeConfig && cfg != nil {
		for _, spec := range configMetrics {
			if val, ok := cfg[spec.key]; ok {
				must(w.WriteGauge(spec.metric, spec.help, val))
			}
		}
	}

	return w.Bytes()
}

func cloneConfig(src map[string]float64) map[string]float64 {
	if src == nil {
		return nil
	}
	dst := make(map[string]float64, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func boolToFloat(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

func must(err error) {
	if err != nil {
		panic(fmt.Sprintf("promtext write error: %v", err))
	}
}

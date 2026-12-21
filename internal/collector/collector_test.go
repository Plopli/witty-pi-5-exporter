package collector

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Plopli/witty-pi-5-exporter/internal/wp5rpc"
)

type fakeSession struct {
	pingFn     func() (wp5rpc.PingResult, error)
	statusFn   func(fresh bool) (wp5rpc.StatusResult, error)
	configFn   func() (map[string]float64, error)
	firmwareFn func() (wp5rpc.FirmwareInfoResult, error)
}

func (f *fakeSession) Ping() (wp5rpc.PingResult, error)              { return f.pingFn() }
func (f *fakeSession) Status(fresh bool) (wp5rpc.StatusResult, error) { return f.statusFn(fresh) }
func (f *fakeSession) ConfigAll() (map[string]float64, error)         { return f.configFn() }
func (f *fakeSession) FirmwareInfo() (wp5rpc.FirmwareInfoResult, error) {
	if f.firmwareFn != nil {
		return f.firmwareFn()
	}
	return wp5rpc.FirmwareInfoResult{}, &wp5rpc.RPCError{Code: "ENOSYS", Message: "unsupported"}
}
func (f *fakeSession) Close() error { return nil }

type fakeOpener struct {
	openFn func(ctx context.Context) (Session, error)
}

func (o *fakeOpener) Open(ctx context.Context) (Session, error) {
	return o.openFn(ctx)
}

func strPtr(s string) *string { return &s }
func i64Ptr(v int64) *int64   { return &v }

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func assertValidPromText(t *testing.T, body string) {
	t.Helper()
	if strings.Contains(body, "NaN") || strings.Contains(body, "+Inf") || strings.Contains(body, "-Inf") {
		t.Fatalf("found non-finite value in exposition:\n%s", body)
	}
	helpSeen := make(map[string]int)
	typeSeen := make(map[string]int)
	lineRe := regexp.MustCompile(`^[a-zA-Z_:][a-zA-Z0-9_:]*(\{[a-zA-Z_][a-zA-Z0-9_]*="([^"\\]|\\.)*"(,[a-zA-Z_][a-zA-Z0-9_]*="([^"\\]|\\.)*")*\})? [-+]?[0-9]*\.?[0-9]+([eE][-+]?[0-9]+)?$`)

	for _, line := range strings.Split(body, "\n") {
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "# HELP ") {
			parts := strings.SplitN(line, " ", 4)
			if len(parts) < 4 {
				t.Fatalf("malformed HELP line: %q", line)
			}
			helpSeen[parts[2]]++
			if helpSeen[parts[2]] > 1 {
				t.Fatalf("duplicate HELP for %s", parts[2])
			}
			continue
		}
		if strings.HasPrefix(line, "# TYPE ") {
			parts := strings.Split(line, " ")
			if len(parts) != 4 {
				t.Fatalf("malformed TYPE line: %q", line)
			}
			mname, mtype := parts[2], parts[3]
			typeSeen[mname]++
			if typeSeen[mname] > 1 {
				t.Fatalf("duplicate TYPE for %s", mname)
			}
			if mtype == "gauge" {
				for _, badSuffix := range []string{"_count", "_sum", "_bucket", "_total"} {
					if strings.HasSuffix(mname, badSuffix) {
						t.Fatalf("gauge metric %q must not end in %q", mname, badSuffix)
					}
				}
			}
			continue
		}
		if !lineRe.MatchString(line) {
			t.Fatalf("invalid metric sample line: %q", line)
		}
	}
	for k := range helpSeen {
		if typeSeen[k] != 1 {
			t.Fatalf("missing TYPE for %s", k)
		}
	}
	for k := range typeSeen {
		if helpSeen[k] != 1 {
			t.Fatalf("missing HELP for %s", k)
		}
	}
}

func fullExtConfig() map[string]float64 {
	return map[string]float64{
		"low_voltage_threshold":      11.5,
		"recovery_voltage_threshold": 12.2,
		"over_temp_point":            55,
		"over_temp_action":           2,
		"below_temp_point":           -10,
		"below_temp_action":          0,
		"power_cut_delay":            5,
		"pulse_interval":             8,
		"ps_priority":                1,
		"watchdog":                   2,
		"log_to_file":                1,
		"vin_hot_standby":            1,
		"voltage_confirm_count":      3,
		"low_voltage_debounce":       10,
		"early_power_cut":            1,
		"adj_vusb":                   0,
	}
}

func TestCollectExtendedFirmware(t *testing.T) {
	loc := time.UTC
	rtcWall := time.Date(2026, 12, 20, 10, 0, 0, 0, loc)
	now := rtcWall.Add(2500 * time.Millisecond)

	opener := &fakeOpener{openFn: func(context.Context) (Session, error) {
		return &fakeSession{
			pingFn: func() (wp5rpc.PingResult, error) {
				return wp5rpc.PingResult{
					Version:          "5.4.0",
					PID:              842,
					Connected:        true,
					Model:            "Witty Pi 5",
					FWVersion:        strPtr("1.8"),
					ExtCaps:          7,
					NTPSynced:        true,
					LastRTCSyncEpoch: i64Ptr(1797764400),
				}, nil
			},
			statusFn: func(bool) (wp5rpc.StatusResult, error) {
				return wp5rpc.StatusResult{
					Model:          "Witty Pi 5",
					FWVersion:      strPtr("1.8"),
					TemperatureC:   24.5,
					PowerMode:      0,
					VusbV:          5.0,
					VinV:           12.0,
					VoutV:          5.0,
					IoutA:          0.5,
					RPiState:       2,
					StartupReason:  "Button",
					ShutdownReason: "None",
					ScriptInUse:    true,
					RTCValid:       true,
					RTCTime:        &wp5rpc.RTCTime{Year: 2026, Month: 12, Day: 20, Hour: 10, Minute: 0, Second: 0},
					DST:            &wp5rpc.DSTState{Enabled: true, OffsetMinutes: 60, Applied: true},
					StartupAlarm:   wp5rpc.AlarmState{Valid: true, Day: 21, Hour: 6},
					ShutdownAlarm:  wp5rpc.AlarmState{Valid: false},
					ExtCaps:        7,
					ExtTelemetry: &wp5rpc.ExtTelemetry{
						RPi3V3Present:  true,
						HWWdogReboot:   true,
						VinRecoverable: false,
						USBMscMounted:  true,
						FailoverCount:  3,
						WatchdogResets: 1,
					},
				}, nil
			},
			configFn: func() (map[string]float64, error) {
				return fullExtConfig(), nil
			},
			firmwareFn: func() (wp5rpc.FirmwareInfoResult, error) {
				t.Fatal("firmware.info must not be called when ext_caps=0x07")
				return wp5rpc.FirmwareInfoResult{}, nil
			},
		}, nil
	}}

	c := NewWithOpener(opener, Options{
		RPCTimeout:       time.Second,
		CoalesceWindow:   0,
		ConfigCacheTTL:   time.Minute,
		IncludeConfig:    true,
		FirmwareCacheTTL: time.Minute,
		IncludeFirmware:  true,
		Now:              func() time.Time { return now },
		Location:         loc,
		Logger:           discardLogger(),
	})

	body := string(c.Collect(context.Background()))
	assertValidPromText(t, body)

	wantLines := []string{
		"wp5_up 1",
		"wp5_daemon_connected 1",
		"wp5_daemon_ntp_synced 1",
		"wp5_daemon_last_rtc_sync_timestamp_seconds 1.7977644e+09",
		`wp5_info{model="Witty Pi 5",fw_version="1.8",daemon_version="5.4.0",ext_caps="0x07"} 1`,
		`wp5_voltage_volts{rail="vusb"} 5`,
		`wp5_voltage_volts{rail="vin"} 12`,
		`wp5_voltage_volts{rail="vout"} 5`,
		`wp5_current_amperes{rail="iout"} 0.5`,
		"wp5_power_watts 2.5",
		"wp5_power_mode 0",
		"wp5_temperature_celsius 24.5",
		"wp5_rpi_state 2",
		"wp5_script_in_use 1",
		"wp5_rtc_valid 1",
		"wp5_rtc_timestamp_seconds " + strconv.FormatFloat(float64(rtcWall.Unix()), 'g', -1, 64),
		"wp5_rtc_offset_seconds 2.5",
		"wp5_dst_enabled 1",
		"wp5_dst_applied 1",
		"wp5_dst_offset_seconds 3600",
		"wp5_startup_alarm_configured 1",
		"wp5_shutdown_alarm_configured 0",
		`wp5_startup_reason_info{reason="Button"} 1`,
		`wp5_shutdown_reason_info{reason="None"} 1`,
		"wp5_rpi_3v3_present 1",
		"# HELP wp5_hw_watchdog_reboot 1 if the last RP2350 MCU boot was triggered by the hardware watchdog (extended firmware).",
		"wp5_hw_watchdog_reboot 1",
		"wp5_vin_recoverable 0",
		"wp5_usb_msc_mounted 1",
		"# HELP wp5_power_failovers 8-bit saturating Vusb/Vin power failover count persisted across hibernation (0..255).",
		"wp5_power_failovers 3",
		"# HELP wp5_watchdog_resets 8-bit saturating Raspberry Pi missed-heartbeat watchdog power-cycle count persisted across hibernation (0..255).",
		"wp5_watchdog_resets 1",
		"wp5_config_low_voltage_threshold_volts 11.5",
		"wp5_config_recovery_voltage_threshold_volts 12.2",
		"wp5_config_over_temp_celsius 55",
		"wp5_config_over_temp_action 2",
		"wp5_config_below_temp_celsius -10",
		"wp5_config_below_temp_action 0",
		"wp5_config_power_cut_delay_seconds 5",
		"# HELP wp5_config_pulse_interval_seconds Configured POWMAN hibernation wake pulse interval in seconds.",
		"wp5_config_pulse_interval_seconds 8",
		"wp5_config_ps_priority 1",
		"wp5_config_watchdog_missed_limit 2",
		"wp5_config_log_to_file 1",
		"wp5_config_vin_hot_standby 1",
		"# HELP wp5_config_voltage_confirm_samples Configured extra ADC confirmation re-read samples before voltage threshold actions (0..5).",
		"wp5_config_voltage_confirm_samples 3",
		"wp5_config_low_voltage_debounce_seconds 10",
		"wp5_config_early_power_cut 1",
	}
	for _, line := range wantLines {
		if !strings.Contains(body, line+"\n") {
			t.Errorf("missing line %q in:\n%s", line, body)
		}
	}
	if strings.Contains(body, "wp5_firmware_") {
		t.Errorf("expected wp5_firmware_* to be absent when ext_caps=0x07:\n%s", body)
	}
}

func TestCollectStockV18OmitsExtendedMetrics(t *testing.T) {
	opener := &fakeOpener{openFn: func(context.Context) (Session, error) {
		return &fakeSession{
			pingFn: func() (wp5rpc.PingResult, error) {
				return wp5rpc.PingResult{
					Version:   "5.4.0",
					Connected: true,
					Model:     "Witty Pi 5",
					ExtCaps:   0,
				}, nil
			},
			statusFn: func(bool) (wp5rpc.StatusResult, error) {
				return wp5rpc.StatusResult{
					Model:          "Witty Pi 5",
					TemperatureC:   20.0,
					VusbV:          5.1,
					VinV:           0.2,
					VoutV:          5.0,
					IoutA:          0.4,
					RPiState:       2,
					StartupReason:  "Power",
					ShutdownReason: "None",
					RTCValid:       false,
					ExtCaps:        0,
					ExtTelemetry:   nil,
				}, nil
			},
			configFn: func() (map[string]float64, error) {
				return map[string]float64{
					"low_voltage_threshold": 0,
					"power_cut_delay":       5,
				}, nil
			},
			firmwareFn: func() (wp5rpc.FirmwareInfoResult, error) {
				t.Fatal("firmware.info must not be called on stock v1.8")
				return wp5rpc.FirmwareInfoResult{}, nil
			},
		}, nil
	}}

	c := NewWithOpener(opener, Options{
		IncludeConfig:   true,
		IncludeFirmware: true,
		Logger:          discardLogger(),
	})

	body := string(c.Collect(context.Background()))
	assertValidPromText(t, body)

	if !strings.Contains(body, "wp5_up 1\n") {
		t.Fatalf("expected wp5_up 1:\n%s", body)
	}
	if !strings.Contains(body, `ext_caps="0x00"`) {
		t.Fatalf("expected ext_caps=\"0x00\":\n%s", body)
	}
	absent := []string{
		"wp5_rpi_3v3_present",
		"wp5_hw_watchdog_reboot",
		"wp5_vin_recoverable",
		"wp5_usb_msc_mounted",
		"wp5_power_failovers",
		"wp5_watchdog_resets",
		"wp5_config_voltage_confirm_samples",
		"wp5_config_low_voltage_debounce_seconds",
		"wp5_config_early_power_cut",
		"wp5_rtc_timestamp_seconds",
		"wp5_rtc_offset_seconds",
		"wp5_daemon_last_rtc_sync_timestamp_seconds",
		"wp5_firmware_",
	}
	for _, m := range absent {
		if strings.Contains(body, m) {
			t.Errorf("expected %s to be absent on stock v1.8:\n%s", m, body)
		}
	}
}

func TestCollectUnreachableAndDisconnected(t *testing.T) {
	var mode atomic.Int32
	opener := &fakeOpener{openFn: func(context.Context) (Session, error) {
		if mode.Load() == 0 {
			return nil, &wp5rpc.ClientError{Kind: wp5rpc.ErrConnect, Err: errors.New("no such file")}
		}
		return &fakeSession{
			pingFn: func() (wp5rpc.PingResult, error) {
				return wp5rpc.PingResult{Version: "5.4.0", Connected: false, Model: "Unknown"}, nil
			},
			statusFn: func(bool) (wp5rpc.StatusResult, error) {
				t.Fatal("status.get should not be called when connected=false")
				return wp5rpc.StatusResult{}, nil
			},
			configFn: func() (map[string]float64, error) { return nil, nil },
		}, nil
	}}

	c := NewWithOpener(opener, Options{Logger: discardLogger()})

	body1 := string(c.Collect(context.Background()))
	assertValidPromText(t, body1)
	if !strings.Contains(body1, "wp5_up 0\n") {
		t.Fatalf("expected wp5_up 0:\n%s", body1)
	}
	if !strings.Contains(body1, `wp5_scrape_errors_total{reason="connect"} 1`+"\n") {
		t.Fatalf("expected connect error counter 1:\n%s", body1)
	}
	if strings.Contains(body1, "wp5_voltage_volts") {
		t.Fatalf("must not emit stale voltage gauges:\n%s", body1)
	}

	mode.Store(1)
	body2 := string(c.Collect(context.Background()))
	assertValidPromText(t, body2)
	if !strings.Contains(body2, "wp5_up 0\n") || !strings.Contains(body2, "wp5_daemon_connected 0\n") {
		t.Fatalf("expected wp5_up 0 and wp5_daemon_connected 0:\n%s", body2)
	}
	if !strings.Contains(body2, `wp5_scrape_errors_total{reason="disconnected"} 1`+"\n") {
		t.Fatalf("expected disconnected error counter 1:\n%s", body2)
	}
	if strings.Contains(body2, "wp5_voltage_volts") {
		t.Fatalf("must not emit sensor gauges when disconnected:\n%s", body2)
	}
}

func TestCollectConcurrentCoalescing(t *testing.T) {
	var rpcCalls atomic.Int64
	gate := make(chan struct{})
	opener := &fakeOpener{openFn: func(context.Context) (Session, error) {
		rpcCalls.Add(1)
		<-gate
		return &fakeSession{
			pingFn: func() (wp5rpc.PingResult, error) {
				return wp5rpc.PingResult{Version: "5.4.0", Connected: true, Model: "Witty Pi 5"}, nil
			},
			statusFn: func(bool) (wp5rpc.StatusResult, error) {
				return wp5rpc.StatusResult{Model: "Witty Pi 5", VoutV: 5.0, IoutA: 0.5, StartupReason: "Button", ShutdownReason: "None"}, nil
			},
			configFn: func() (map[string]float64, error) { return map[string]float64{}, nil },
		}, nil
	}}

	c := NewWithOpener(opener, Options{
		CoalesceWindow: 500 * time.Millisecond,
		IncludeConfig:  false,
		Logger:         discardLogger(),
	})

	const n = 10
	var wg sync.WaitGroup
	results := make([]string, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx] = string(c.Collect(context.Background()))
		}(i)
	}

	// Wait until the single in-flight RPC call enters, then release it.
	time.Sleep(40 * time.Millisecond)
	close(gate)
	wg.Wait()

	if got := rpcCalls.Load(); got != 1 {
		t.Fatalf("rpcCalls = %d, want 1", got)
	}
	for i, res := range results {
		if !strings.Contains(res, "wp5_up 1\n") {
			t.Fatalf("goroutine %d missing wp5_up 1:\n%s", i, res)
		}
	}

	// Another scrape immediately inside CoalesceWindow must reuse cached payload.
	_ = c.Collect(context.Background())
	if got := rpcCalls.Load(); got != 1 {
		t.Fatalf("expected cached scrape inside coalesce window, got rpcCalls=%d", got)
	}
}

func TestCollectConfigCacheAndInvalidation(t *testing.T) {
	var mu sync.Mutex
	now := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
	extCaps := 0
	connected := true
	cfgErr := error(nil)
	cfgVal := 5.0
	var cfgCalls int

	opener := &fakeOpener{openFn: func(context.Context) (Session, error) {
		mu.Lock()
		c, ec, ce, cv := connected, extCaps, cfgErr, cfgVal
		mu.Unlock()
		return &fakeSession{
			pingFn: func() (wp5rpc.PingResult, error) {
				return wp5rpc.PingResult{Version: "5.4.0", Connected: c, Model: "Witty Pi 5", ExtCaps: ec}, nil
			},
			statusFn: func(bool) (wp5rpc.StatusResult, error) {
				return wp5rpc.StatusResult{Model: "Witty Pi 5", ExtCaps: ec, StartupReason: "Button", ShutdownReason: "None"}, nil
			},
			configFn: func() (map[string]float64, error) {
				mu.Lock()
				cfgCalls++
				mu.Unlock()
				if ce != nil {
					return nil, ce
				}
				return map[string]float64{"power_cut_delay": cv}, nil
			},
		}, nil
	}}

	c := NewWithOpener(opener, Options{
		CoalesceWindow: 0,
		ConfigCacheTTL: 60 * time.Second,
		IncludeConfig:  true,
		Now:            func() time.Time { mu.Lock(); defer mu.Unlock(); return now },
		Logger:         discardLogger(),
	})

	// 1. Initial scrape fetches config.
	b1 := string(c.Collect(context.Background()))
	if !strings.Contains(b1, "wp5_config_power_cut_delay_seconds 5\n") {
		t.Fatalf("expected power_cut_delay 5:\n%s", b1)
	}
	if cfgCalls != 1 {
		t.Fatalf("cfgCalls = %d, want 1", cfgCalls)
	}

	// 2. Within TTL, returns cached config without calling config.get.
	mu.Lock()
	now = now.Add(30 * time.Second)
	cfgVal = 9.0
	mu.Unlock()
	b2 := string(c.Collect(context.Background()))
	if !strings.Contains(b2, "wp5_config_power_cut_delay_seconds 5\n") {
		t.Fatalf("expected cached value 5:\n%s", b2)
	}
	if cfgCalls != 1 {
		t.Fatalf("cfgCalls = %d, want 1", cfgCalls)
	}

	// 3. Past TTL, transient error increments config error counter and keeps wp5_up 1.
	mu.Lock()
	now = now.Add(35 * time.Second)
	cfgErr = errors.New("temporary error")
	mu.Unlock()
	b3 := string(c.Collect(context.Background()))
	if !strings.Contains(b3, "wp5_up 1\n") || !strings.Contains(b3, `wp5_scrape_errors_total{reason="config"} 1`+"\n") {
		t.Fatalf("expected wp5_up 1 and config error 1:\n%s", b3)
	}
	if !strings.Contains(b3, "wp5_config_power_cut_delay_seconds 5\n") {
		t.Fatalf("expected stale cached config retained on transient error:\n%s", b3)
	}
	if cfgCalls != 2 {
		t.Fatalf("cfgCalls = %d, want 2", cfgCalls)
	}

	// 4. ext_caps change invalidates cache immediately even before TTL.
	mu.Lock()
	cfgErr = nil
	extCaps = 7
	cfgVal = 12.0
	mu.Unlock()
	b4 := string(c.Collect(context.Background()))
	if !strings.Contains(b4, "wp5_config_power_cut_delay_seconds 12\n") {
		t.Fatalf("expected refreshed value 12 after ext_caps change:\n%s", b4)
	}
	if cfgCalls != 3 {
		t.Fatalf("cfgCalls = %d, want 3", cfgCalls)
	}

	// 5. Disconnect clears cache; reconnect fetches fresh config immediately.
	mu.Lock()
	connected = false
	mu.Unlock()
	_ = c.Collect(context.Background())

	mu.Lock()
	connected = true
	cfgVal = 20.0
	mu.Unlock()
	b5 := string(c.Collect(context.Background()))
	if !strings.Contains(b5, "wp5_config_power_cut_delay_seconds 20\n") {
		t.Fatalf("expected refreshed value 20 after reconnect:\n%s", b5)
	}
	if cfgCalls != 4 {
		t.Fatalf("cfgCalls = %d, want 4", cfgCalls)
	}
}

func TestCollectFirmwareOTAMetrics(t *testing.T) {
	t.Run("partitioned ext_caps=0x0f emits all 6 metrics", func(t *testing.T) {
		opener := &fakeOpener{openFn: func(context.Context) (Session, error) {
			return &fakeSession{
				pingFn: func() (wp5rpc.PingResult, error) {
					return wp5rpc.PingResult{Version: "5.4.0", Connected: true, Model: "Witty Pi 5", FWVersion: strPtr("1.8"), ExtCaps: 0x0f}, nil
				},
				statusFn: func(bool) (wp5rpc.StatusResult, error) {
					return wp5rpc.StatusResult{Model: "Witty Pi 5", FWVersion: strPtr("1.8"), ExtCaps: 0x0f, StartupReason: "Button", ShutdownReason: "None"}, nil
				},
				configFn: func() (map[string]float64, error) { return map[string]float64{}, nil },
				firmwareFn: func() (wp5rpc.FirmwareInfoResult, error) {
					return wp5rpc.FirmwareInfoResult{
						Partitioned: true,
						ActiveSlot:  1,
						TargetSlot:  0,
						TBYBPending: true,
						SlotSize:    1011712,
						ProductID:   81,
						OTAState:    "idle",
						ExtCaps:     0x0f,
					}, nil
				},
			}, nil
		}}

		c := NewWithOpener(opener, Options{IncludeFirmware: true, FirmwareCacheTTL: time.Minute, Logger: discardLogger()})
		body := string(c.Collect(context.Background()))
		assertValidPromText(t, body)

		for _, line := range []string{
			`wp5_info{model="Witty Pi 5",fw_version="1.8",daemon_version="5.4.0",ext_caps="0x0f"} 1`,
			"wp5_firmware_partitioned 1",
			"wp5_firmware_active_slot 1",
			"wp5_firmware_target_slot 0",
			"wp5_firmware_tbyb_pending 1",
			"wp5_firmware_slot_size_bytes 1.011712e+06",
			`wp5_firmware_ota_state_info{state="idle"} 1`,
		} {
			if !strings.Contains(body, line+"\n") {
				t.Errorf("missing line %q in:\n%s", line, body)
			}
		}
	})

	t.Run("unpartitioned omits slot and slot_size gauges", func(t *testing.T) {
		opener := &fakeOpener{openFn: func(context.Context) (Session, error) {
			return &fakeSession{
				pingFn: func() (wp5rpc.PingResult, error) {
					return wp5rpc.PingResult{Version: "5.4.0", Connected: true, Model: "Witty Pi 5", FWVersion: strPtr("1.8"), ExtCaps: 0x0f}, nil
				},
				statusFn: func(bool) (wp5rpc.StatusResult, error) {
					return wp5rpc.StatusResult{Model: "Witty Pi 5", FWVersion: strPtr("1.8"), ExtCaps: 0x0f, StartupReason: "Power", ShutdownReason: "None"}, nil
				},
				firmwareFn: func() (wp5rpc.FirmwareInfoResult, error) {
					return wp5rpc.FirmwareInfoResult{
						Partitioned: false,
						ActiveSlot:  -1,
						TargetSlot:  -1,
						TBYBPending: false,
						SlotSize:    0,
						OTAState:    "idle",
						ExtCaps:     0x0f,
					}, nil
				},
			}, nil
		}}

		c := NewWithOpener(opener, Options{IncludeFirmware: true, FirmwareCacheTTL: time.Minute, Logger: discardLogger()})
		body := string(c.Collect(context.Background()))
		assertValidPromText(t, body)

		for _, line := range []string{
			"wp5_firmware_partitioned 0",
			"wp5_firmware_tbyb_pending 0",
			`wp5_firmware_ota_state_info{state="idle"} 1`,
		} {
			if !strings.Contains(body, line+"\n") {
				t.Errorf("missing line %q in:\n%s", line, body)
			}
		}
		for _, absent := range []string{"wp5_firmware_active_slot", "wp5_firmware_target_slot", "wp5_firmware_slot_size_bytes"} {
			if strings.Contains(body, absent) {
				t.Errorf("expected %s to be absent when unpartitioned:\n%s", absent, body)
			}
		}
	})

	t.Run("empty ota_state omits info metric", func(t *testing.T) {
		opener := &fakeOpener{openFn: func(context.Context) (Session, error) {
			return &fakeSession{
				pingFn: func() (wp5rpc.PingResult, error) {
					return wp5rpc.PingResult{Version: "5.4.0", Connected: true, Model: "Witty Pi 5", FWVersion: strPtr("1.8"), ExtCaps: 0x0f}, nil
				},
				statusFn: func(bool) (wp5rpc.StatusResult, error) {
					return wp5rpc.StatusResult{Model: "Witty Pi 5", FWVersion: strPtr("1.8"), ExtCaps: 0x0f, StartupReason: "Power", ShutdownReason: "None"}, nil
				},
				firmwareFn: func() (wp5rpc.FirmwareInfoResult, error) {
					return wp5rpc.FirmwareInfoResult{Partitioned: true, ActiveSlot: 0, TargetSlot: 1, SlotSize: 1011712, OTAState: ""}, nil
				},
			}, nil
		}}

		c := NewWithOpener(opener, Options{IncludeFirmware: true, Logger: discardLogger()})
		body := string(c.Collect(context.Background()))
		assertValidPromText(t, body)
		if strings.Contains(body, "wp5_firmware_ota_state_info") {
			t.Fatalf("expected wp5_firmware_ota_state_info omitted when empty:\n%s", body)
		}
	})

	t.Run("ENOSYS silently omitted and EIO increments firmware error", func(t *testing.T) {
		var mode int
		opener := &fakeOpener{openFn: func(context.Context) (Session, error) {
			return &fakeSession{
				pingFn: func() (wp5rpc.PingResult, error) {
					return wp5rpc.PingResult{Version: "5.4.0", Connected: true, Model: "Witty Pi 5", FWVersion: strPtr("1.8"), ExtCaps: 0x0f}, nil
				},
				statusFn: func(bool) (wp5rpc.StatusResult, error) {
					return wp5rpc.StatusResult{Model: "Witty Pi 5", FWVersion: strPtr("1.8"), ExtCaps: 0x0f, StartupReason: "Power", ShutdownReason: "None"}, nil
				},
				firmwareFn: func() (wp5rpc.FirmwareInfoResult, error) {
					if mode == 0 {
						return wp5rpc.FirmwareInfoResult{}, &wp5rpc.ClientError{
							Kind:   wp5rpc.ErrRPC,
							Method: "firmware.info",
							Err:    &wp5rpc.RPCError{Code: "ENOSYS", Message: "Unknown method"},
						}
					}
					return wp5rpc.FirmwareInfoResult{}, &wp5rpc.ClientError{
						Kind:   wp5rpc.ErrRPC,
						Method: "firmware.info",
						Err:    &wp5rpc.RPCError{Code: "EIO", Message: "I2C read failed"},
					}
				},
			}, nil
		}}

		c := NewWithOpener(opener, Options{IncludeFirmware: true, FirmwareCacheTTL: time.Minute, Logger: discardLogger()})
		b1 := string(c.Collect(context.Background()))
		assertValidPromText(t, b1)
		if !strings.Contains(b1, "wp5_up 1\n") || !strings.Contains(b1, `wp5_scrape_errors_total{reason="firmware"} 0`+"\n") {
			t.Fatalf("expected wp5_up 1 and firmware errors 0 on ENOSYS:\n%s", b1)
		}
		if strings.Contains(b1, "wp5_firmware_") {
			t.Fatalf("expected wp5_firmware_* omitted on ENOSYS:\n%s", b1)
		}

		mode = 1
		b2 := string(c.Collect(context.Background()))
		assertValidPromText(t, b2)
		if !strings.Contains(b2, "wp5_up 1\n") || !strings.Contains(b2, `wp5_scrape_errors_total{reason="firmware"} 1`+"\n") {
			t.Fatalf("expected wp5_up 1 and firmware errors 1 on EIO:\n%s", b2)
		}
	})
}

func TestCollectFirmwareCacheAndInvalidation(t *testing.T) {
	var mu sync.Mutex
	now := time.Date(2026, 12, 21, 18, 0, 0, 0, time.UTC)
	connected := true
	fwVer := "1.8"
	activeSlot := 0
	var fwCalls int

	opener := &fakeOpener{openFn: func(context.Context) (Session, error) {
		mu.Lock()
		c, fv, slot := connected, fwVer, activeSlot
		mu.Unlock()
		return &fakeSession{
			pingFn: func() (wp5rpc.PingResult, error) {
				return wp5rpc.PingResult{Version: "5.4.0", Connected: c, Model: "Witty Pi 5", FWVersion: strPtr(fv), ExtCaps: 0x0f}, nil
			},
			statusFn: func(bool) (wp5rpc.StatusResult, error) {
				return wp5rpc.StatusResult{Model: "Witty Pi 5", FWVersion: strPtr(fv), ExtCaps: 0x0f, StartupReason: "Power", ShutdownReason: "None"}, nil
			},
			firmwareFn: func() (wp5rpc.FirmwareInfoResult, error) {
				mu.Lock()
				fwCalls++
				mu.Unlock()
				return wp5rpc.FirmwareInfoResult{Partitioned: true, ActiveSlot: slot, TargetSlot: 1 - slot, SlotSize: 1011712, OTAState: "idle"}, nil
			},
		}, nil
	}}

	c := NewWithOpener(opener, Options{
		IncludeFirmware:  true,
		FirmwareCacheTTL: 60 * time.Second,
		Now:              func() time.Time { mu.Lock(); defer mu.Unlock(); return now },
		Logger:           discardLogger(),
	})

	// 1. Initial scrape fetches firmware.info.
	b1 := string(c.Collect(context.Background()))
	if !strings.Contains(b1, "wp5_firmware_active_slot 0\n") || fwCalls != 1 {
		t.Fatalf("expected slot 0 and fwCalls=1, got fwCalls=%d:\n%s", fwCalls, b1)
	}

	// 2. Within TTL, returns cached value without calling firmware.info.
	mu.Lock()
	now = now.Add(30 * time.Second)
	activeSlot = 1
	mu.Unlock()
	b2 := string(c.Collect(context.Background()))
	if !strings.Contains(b2, "wp5_firmware_active_slot 0\n") || fwCalls != 1 {
		t.Fatalf("expected cached slot 0 and fwCalls=1, got fwCalls=%d:\n%s", fwCalls, b2)
	}

	// 3. fw_version change invalidates cache immediately before TTL.
	mu.Lock()
	fwVer = "1.9"
	mu.Unlock()
	b3 := string(c.Collect(context.Background()))
	if !strings.Contains(b3, "wp5_firmware_active_slot 1\n") || fwCalls != 2 {
		t.Fatalf("expected slot 1 and fwCalls=2 after fw_version change, got fwCalls=%d:\n%s", fwCalls, b3)
	}

	// 4. Disconnect clears cache; reconnect fetches fresh firmware.info immediately.
	mu.Lock()
	connected = false
	mu.Unlock()
	_ = c.Collect(context.Background())

	mu.Lock()
	connected = true
	activeSlot = 0
	mu.Unlock()
	b4 := string(c.Collect(context.Background()))
	if !strings.Contains(b4, "wp5_firmware_active_slot 0\n") || fwCalls != 3 {
		t.Fatalf("expected slot 0 and fwCalls=3 after reconnect, got fwCalls=%d:\n%s", fwCalls, b4)
	}
}

func TestCollectFirmwareLogSelfMetrics(t *testing.T) {
	t.Run("emitted when enabled even when wp5_up=0", func(t *testing.T) {
		opener := &fakeOpener{openFn: func(context.Context) (Session, error) {
			return nil, &wp5rpc.ClientError{Kind: wp5rpc.ErrConnect, Err: errors.New("socket missing")}
		}}
		c := NewWithOpener(opener, Options{
			LogShipStats: func() (uint64, uint64, float64) {
				return 42, 3, 1797876000
			},
			Logger: discardLogger(),
		})
		body := string(c.Collect(context.Background()))
		assertValidPromText(t, body)
		for _, line := range []string{
			"wp5_up 0",
			"wp5_firmware_log_lines_exported_total 42",
			"wp5_firmware_log_sync_errors_total 3",
			"wp5_firmware_log_last_sync_timestamp_seconds 1.797876e+09",
		} {
			if !strings.Contains(body, line+"\n") {
				t.Errorf("missing line %q in:\n%s", line, body)
			}
		}
	})

	t.Run("omitted when disabled", func(t *testing.T) {
		opener := &fakeOpener{openFn: func(context.Context) (Session, error) {
			return nil, &wp5rpc.ClientError{Kind: wp5rpc.ErrConnect, Err: errors.New("socket missing")}
		}}
		c := NewWithOpener(opener, Options{Logger: discardLogger()})
		body := string(c.Collect(context.Background()))
		assertValidPromText(t, body)
		if strings.Contains(body, "wp5_firmware_log_") {
			t.Fatalf("expected wp5_firmware_log_* omitted when disabled:\n%s", body)
		}
	})
}

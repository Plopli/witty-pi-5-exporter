package wp5rpc

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func shortSocketPath(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "wp5rpc-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "wp5d.sock")
}

type mockHandler func(method string, params json.RawMessage) string

func startMockServer(t *testing.T, handler mockHandler) (string, *atomic.Int64, *atomic.Int64) {
	t.Helper()
	sockPath := shortSocketPath(t)
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}

	var conns atomic.Int64
	var calls atomic.Int64
	done := make(chan struct{})

	go func() {
		defer close(done)
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			conns.Add(1)
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				sc := bufio.NewScanner(c)
				sc.Buffer(make([]byte, 0, 16*1024), 1024*1024)
				for sc.Scan() {
					var req struct {
						ID     json.RawMessage `json:"id"`
						Method string          `json:"method"`
						Params json.RawMessage `json:"params"`
					}
					if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
						_, _ = c.Write([]byte(`{"id":null,"ok":false,"error":{"code":"EINVAL","message":"bad json"}}` + "\n"))
						continue
					}
					calls.Add(1)
					resp := handler(req.Method, req.Params)
					if !strings.HasSuffix(resp, "\n") {
						resp += "\n"
					}
					if _, err := c.Write([]byte(resp)); err != nil {
						return
					}
				}
			}(conn)
		}
	}()

	t.Cleanup(func() {
		_ = ln.Close()
		<-done
	})

	return sockPath, &conns, &calls
}

func TestExtendedFirmwareSnapshotSingleConn(t *testing.T) {
	const pingJSON = `{"id":1,"ok":true,"result":{"version":"5.4.0","pid":842,"connected":true,"model":"Witty Pi 5","fw_version":"1.8","ext_caps":7,"ntp_synced":true,"last_rtc_sync_epoch":1797764400}}`
	const statusJSON = `{"id":2,"ok":true,"result":{"model":"Witty Pi 5","model_id":1,"fw_version":"1.8","temperature_c":24.5,"power_mode":0,"vusb_v":5.02,"vin_v":12.01,"vout_v":5.05,"iout_a":0.48,"rpi_state":2,"startup_reason":"Button","shutdown_reason":"None","script_in_use":true,"rtc_valid":true,"rtc_time":{"year":2026,"month":12,"day":20,"hour":10,"minute":0,"second":0,"wday":0},"dst":{"enabled":true,"offset_minutes":60,"fixed_date":false,"applied":false,"begin":{"month":3,"week":0,"weekday":0,"hour":2,"minute":0},"end":{"month":10,"week":0,"weekday":0,"hour":3,"minute":0}},"startup_alarm":{"valid":true,"day":21,"hour":6,"minute":0,"second":0},"shutdown_alarm":{"valid":false,"day":0,"hour":0,"minute":0,"second":0},"ext_caps":7,"ext_telemetry":{"rpi_3v3_present":true,"hw_watchdog_reboot":true,"vin_recoverable":false,"usb_msc_mounted":true,"failover_count":3,"watchdog_resets":1}}}`
	const configJSON = `{"id":3,"ok":true,"result":{"default_state":1,"power_cut_delay":5,"pulse_interval":8,"led_pulse_width":100,"dummy_load_width":0,"adj_vusb":0,"adj_vin":0,"adj_vout":0,"adj_iout":0,"ps_priority":1,"watchdog":2,"log_to_file":1,"low_voltage_threshold":11.5,"recovery_voltage_threshold":12.2,"over_temp_action":2,"over_temp_point":55,"below_temp_action":0,"below_temp_point":-10,"vin_hot_standby":1,"voltage_confirm_count":3,"low_voltage_debounce":10,"early_power_cut":1}}`

	var freshSeen bool
	sock, conns, calls := startMockServer(t, func(method string, params json.RawMessage) string {
		switch method {
		case "daemon.ping":
			return pingJSON
		case "status.get":
			var p struct {
				Fresh bool `json:"fresh"`
			}
			_ = json.Unmarshal(params, &p)
			freshSeen = p.Fresh
			return statusJSON
		case "config.get":
			return configJSON
		default:
			return `{"id":0,"ok":false,"error":{"code":"ENOSYS","message":"unknown"}}`
		}
	})

	client := NewClient(sock, 2*time.Second)
	snap, err := client.Snapshot(context.Background(), false, true, false)
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if freshSeen {
		t.Fatalf("expected fresh=false")
	}
	if got := conns.Load(); got != 1 {
		t.Fatalf("connections = %d, want 1", got)
	}
	if got := calls.Load(); got != 3 {
		t.Fatalf("rpc calls = %d, want 3", got)
	}
	if snap.Ping.Version != "5.4.0" || snap.Ping.ExtCaps != 7 || !snap.Ping.NTPSynced {
		t.Fatalf("unexpected ping: %+v", snap.Ping)
	}
	if snap.Ping.LastRTCSyncEpoch == nil || *snap.Ping.LastRTCSyncEpoch != 1797764400 {
		t.Fatalf("unexpected last_rtc_sync_epoch: %v", snap.Ping.LastRTCSyncEpoch)
	}
	if snap.Status == nil || snap.Status.ExtTelemetry == nil {
		t.Fatalf("expected status and ext_telemetry")
	}
	ext := snap.Status.ExtTelemetry
	if !ext.RPi3V3Present || !ext.HWWdogReboot || ext.VinRecoverable || !ext.USBMscMounted || ext.FailoverCount != 3 || ext.WatchdogResets != 1 {
		t.Fatalf("unexpected ext_telemetry: %+v", ext)
	}
	if len(snap.Config) != 22 {
		t.Fatalf("config len = %d, want 22", len(snap.Config))
	}
	if snap.Config["low_voltage_debounce"] != 10 || snap.Config["early_power_cut"] != 1 {
		t.Fatalf("missing extended config keys: %+v", snap.Config)
	}
}

func TestStockV18Firmware(t *testing.T) {
	const pingJSON = `{"id":1,"ok":true,"result":{"version":"5.4.0","pid":123,"connected":true,"model":"Witty Pi 5","fw_version":null,"ntp_synced":false,"last_rtc_sync_epoch":null}}`
	const statusJSON = `{"id":2,"ok":true,"result":{"model":"Witty Pi 5","model_id":1,"fw_version":null,"temperature_c":21.25,"power_mode":1,"vusb_v":0.1,"vin_v":12.3,"vout_v":5.0,"iout_a":0.4,"rpi_state":2,"startup_reason":"Alarm","shutdown_reason":"None","script_in_use":false,"rtc_valid":false,"rtc_time":null,"dst":null,"startup_alarm":{"valid":false,"day":0,"hour":0,"minute":0,"second":0},"shutdown_alarm":{"valid":false,"day":0,"hour":0,"minute":0,"second":0},"ext_caps":0,"ext_telemetry":null}}`
	const configJSON = `{"id":3,"ok":true,"result":{"default_state":1,"power_cut_delay":5,"pulse_interval":8,"led_pulse_width":100,"dummy_load_width":0,"adj_vusb":0,"adj_vin":0,"adj_vout":0,"adj_iout":0,"ps_priority":0,"watchdog":0,"log_to_file":0,"low_voltage_threshold":0.0,"recovery_voltage_threshold":0.0,"over_temp_action":0,"over_temp_point":55,"below_temp_action":0,"below_temp_point":-10,"vin_hot_standby":0,"voltage_confirm_count":2}}`

	sock, _, _ := startMockServer(t, func(method string, _ json.RawMessage) string {
		switch method {
		case "daemon.ping":
			return pingJSON
		case "status.get":
			return statusJSON
		case "config.get":
			return configJSON
		default:
			return `{"id":0,"ok":false,"error":{"code":"ENOSYS","message":"unknown"}}`
		}
	})

	client := NewClient(sock, 2*time.Second)
	snap, err := client.Snapshot(context.Background(), true, true, false)
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if snap.Ping.ExtCaps != 0 || snap.Ping.FWVersion != nil || snap.Ping.LastRTCSyncEpoch != nil {
		t.Fatalf("unexpected stock ping: %+v", snap.Ping)
	}
	if snap.Status.ExtTelemetry != nil || snap.Status.RTCTime != nil || snap.Status.DST != nil {
		t.Fatalf("expected nil optional fields on stock v1.8: %+v", snap.Status)
	}
	if len(snap.Config) != 20 {
		t.Fatalf("config len = %d, want 20", len(snap.Config))
	}
}

func TestRPCErrorEnvelope(t *testing.T) {
	sock, _, _ := startMockServer(t, func(method string, _ json.RawMessage) string {
		if method == "status.get" {
			return `{"id":1,"ok":false,"error":{"code":"EIO","message":"I2C read failed"}}`
		}
		return `{"id":1,"ok":false,"error":{"code":"ENOSYS","message":"Not supported"}}`
	})

	client := NewClient(sock, 2*time.Second)
	_, err := client.Status(context.Background(), false)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if kind := ClassifyError(err); kind != ErrRPC {
		t.Fatalf("ClassifyError = %q, want %q", kind, ErrRPC)
	}
	var rpcErr *RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Code != "EIO" {
		t.Fatalf("expected *RPCError{Code:EIO}, got %v", err)
	}

	_, err = client.ConfigAll(context.Background())
	if !errors.As(err, &rpcErr) || rpcErr.Code != "ENOSYS" {
		t.Fatalf("expected *RPCError{Code:ENOSYS}, got %v", err)
	}
}

func TestFirmwareInfo(t *testing.T) {
	t.Run("partitioned slot A/B via single-connection snapshot", func(t *testing.T) {
		const pingJSON = `{"id":1,"ok":true,"result":{"version":"5.4.0","pid":842,"connected":true,"model":"Witty Pi 5","fw_version":"1.8","ext_caps":15,"ntp_synced":true,"last_rtc_sync_epoch":1797764400}}`
		const statusJSON = `{"id":2,"ok":true,"result":{"model":"Witty Pi 5","model_id":1,"fw_version":"1.8","temperature_c":24.5,"power_mode":0,"vusb_v":5.0,"vin_v":12.0,"vout_v":5.0,"iout_a":0.5,"rpi_state":2,"startup_reason":"Button","shutdown_reason":"None","script_in_use":false,"rtc_valid":true,"ext_caps":15}}`
		const configJSON = `{"id":3,"ok":true,"result":{"power_cut_delay":15}}`
		const fwJSON = `{"id":4,"ok":true,"result":{"partitioned":true,"active_slot":0,"target_slot":1,"tbyb_pending":false,"slot_size":1011712,"product_id":81,"ota_state":"idle","written_pages":0,"total_pages":0,"ext_caps":15}}`

		sock, conns, calls := startMockServer(t, func(method string, _ json.RawMessage) string {
			switch method {
			case "daemon.ping":
				return pingJSON
			case "status.get":
				return statusJSON
			case "config.get":
				return configJSON
			case "firmware.info":
				return fwJSON
			default:
				return `{"id":0,"ok":false,"error":{"code":"ENOSYS","message":"unknown"}}`
			}
		})

		client := NewClient(sock, 2*time.Second)
		snap, err := client.Snapshot(context.Background(), false, true, true)
		if err != nil {
			t.Fatalf("Snapshot failed: %v", err)
		}
		if got := conns.Load(); got != 1 {
			t.Fatalf("connections = %d, want 1", got)
		}
		if got := calls.Load(); got != 4 {
			t.Fatalf("rpc calls = %d, want 4", got)
		}
		if snap.FirmwareErr != nil || snap.FirmwareInfo == nil {
			t.Fatalf("expected FirmwareInfo without error, got info=%v err=%v", snap.FirmwareInfo, snap.FirmwareErr)
		}
		fw := snap.FirmwareInfo
		if !fw.Partitioned || fw.ActiveSlot != 0 || fw.TargetSlot != 1 || fw.TBYBPending ||
			fw.SlotSize != 1011712 || fw.ProductID != 81 || fw.OTAState != "idle" ||
			fw.WrittenPages != 0 || fw.TotalPages != 0 || fw.ExtCaps != 15 {
			t.Fatalf("unexpected FirmwareInfo: %+v", fw)
		}
	})

	t.Run("tbyb pending", func(t *testing.T) {
		sock, _, _ := startMockServer(t, func(method string, _ json.RawMessage) string {
			if method == "firmware.info" {
				return `{"id":1,"ok":true,"result":{"partitioned":true,"active_slot":1,"target_slot":0,"tbyb_pending":true,"slot_size":1011712,"product_id":81,"ota_state":"idle","written_pages":0,"total_pages":0,"ext_caps":15}}`
			}
			return `{"id":0,"ok":false,"error":{"code":"ENOSYS","message":"unknown"}}`
		})
		fw, err := NewClient(sock, 2*time.Second).FirmwareInfo(context.Background())
		if err != nil {
			t.Fatalf("FirmwareInfo failed: %v", err)
		}
		if !fw.Partitioned || fw.ActiveSlot != 1 || fw.TargetSlot != 0 || !fw.TBYBPending {
			t.Fatalf("unexpected TBYB FirmwareInfo: %+v", fw)
		}
	})

	t.Run("unpartitioned flash", func(t *testing.T) {
		sock, _, _ := startMockServer(t, func(method string, _ json.RawMessage) string {
			if method == "firmware.info" {
				return `{"id":1,"ok":true,"result":{"partitioned":false,"active_slot":-1,"target_slot":-1,"tbyb_pending":false,"slot_size":0,"product_id":81,"ota_state":"idle","written_pages":0,"total_pages":0,"ext_caps":15}}`
			}
			return `{"id":0,"ok":false,"error":{"code":"ENOSYS","message":"unknown"}}`
		})
		fw, err := NewClient(sock, 2*time.Second).FirmwareInfo(context.Background())
		if err != nil {
			t.Fatalf("FirmwareInfo failed: %v", err)
		}
		if fw.Partitioned || fw.ActiveSlot != -1 || fw.TargetSlot != -1 || fw.SlotSize != 0 || fw.OTAState != "idle" {
			t.Fatalf("unexpected unpartitioned FirmwareInfo: %+v", fw)
		}
	})

	t.Run("ENOSYS error", func(t *testing.T) {
		sock, _, _ := startMockServer(t, func(string, json.RawMessage) string {
			return `{"id":1,"ok":false,"error":{"code":"ENOSYS","message":"Unknown method"}}`
		})
		_, err := NewClient(sock, 2*time.Second).FirmwareInfo(context.Background())
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if kind := ClassifyError(err); kind != ErrRPC {
			t.Fatalf("ClassifyError = %q, want %q", kind, ErrRPC)
		}
		var rpcErr *RPCError
		if !errors.As(err, &rpcErr) || rpcErr.Code != "ENOSYS" {
			t.Fatalf("expected *RPCError{Code:ENOSYS}, got %v", err)
		}
	})
}

func TestTransportAndDecodeErrors(t *testing.T) {
	t.Run("missing socket", func(t *testing.T) {
		sock := shortSocketPath(t) // not created
		client := NewClient(sock, time.Second)
		_, err := client.Ping(context.Background())
		if kind := ClassifyError(err); kind != ErrConnect {
			t.Fatalf("ClassifyError = %q, want %q (err=%v)", kind, ErrConnect, err)
		}
	})

	t.Run("malformed json", func(t *testing.T) {
		sock, _, _ := startMockServer(t, func(string, json.RawMessage) string {
			return `{not valid json`
		})
		client := NewClient(sock, time.Second)
		_, err := client.Ping(context.Background())
		if kind := ClassifyError(err); kind != ErrDecode {
			t.Fatalf("ClassifyError = %q, want %q (err=%v)", kind, ErrDecode, err)
		}
	})

	t.Run("oversized line", func(t *testing.T) {
		big := `{"id":1,"ok":true,"result":{"version":"` + strings.Repeat("x", MaxResponseBytes+64) + `"}}`
		sock, _, _ := startMockServer(t, func(string, json.RawMessage) string {
			return big
		})
		client := NewClient(sock, 2*time.Second)
		_, err := client.Ping(context.Background())
		if kind := ClassifyError(err); kind != ErrDecode {
			t.Fatalf("ClassifyError = %q, want %q (err=%v)", kind, ErrDecode, err)
		}
	})

	t.Run("context timeout", func(t *testing.T) {
		sock, _, _ := startMockServer(t, func(string, json.RawMessage) string {
			time.Sleep(400 * time.Millisecond)
			return `{"id":1,"ok":true,"result":{}}`
		})
		client := NewClient(sock, 2*time.Second)
		ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
		defer cancel()
		_, err := client.Ping(ctx)
		if kind := ClassifyError(err); kind != ErrTimeout {
			t.Fatalf("ClassifyError = %q, want %q (err=%v)", kind, ErrTimeout, err)
		}
	})
}

func TestLogLiveAndLogTail(t *testing.T) {
	t.Run("LogLive decodes valid UTF-8 and empty payloads", func(t *testing.T) {
		const sample = "[12-21 18:00:01.123] Raspberry Pi is running.\n"
		b64 := base64.StdEncoding.EncodeToString([]byte(sample))
		emptyNext := false
		sock, _, _ := startMockServer(t, func(method string, _ json.RawMessage) string {
			if method != "log.live" {
				return `{"id":1,"ok":false,"error":{"code":"ENOSYS","message":"unexpected"}}`
			}
			if emptyNext {
				return `{"id":2,"ok":true,"result":{"bytes":0,"content_base64":""}}`
			}
			return `{"id":1,"ok":true,"result":{"bytes":45,"content_base64":"` + b64 + `"}}`
		})

		client := NewClient(sock, 2*time.Second)
		got, err := client.LogLive(context.Background())
		if err != nil {
			t.Fatalf("LogLive failed: %v", err)
		}
		if got != sample {
			t.Fatalf("LogLive = %q, want %q", got, sample)
		}

		emptyNext = true
		got, err = client.LogLive(context.Background())
		if err != nil {
			t.Fatalf("LogLive empty failed: %v", err)
		}
		if got != "" {
			t.Fatalf("LogLive empty = %q, want empty", got)
		}
	})

	t.Run("LogTail sends kb parameter and decodes payload", func(t *testing.T) {
		const sample = "[12-21 17:59:59.000] Warm reboot handoff OK (GP13=1 GP12=0 mode=0 slot=0 tbyb=0)\n"
		b64 := base64.StdEncoding.EncodeToString([]byte(sample))
		var gotKB int
		sock, _, _ := startMockServer(t, func(method string, params json.RawMessage) string {
			if method != "log.tail" {
				return `{"id":1,"ok":false,"error":{"code":"ENOSYS","message":"unexpected"}}`
			}
			var p struct {
				KB int `json:"kb"`
			}
			_ = json.Unmarshal(params, &p)
			gotKB = p.KB
			return `{"id":1,"ok":true,"result":{"kb":16,"bytes":76,"content_base64":"` + b64 + `"}}`
		})

		client := NewClient(sock, 2*time.Second)
		got, err := client.LogTail(context.Background(), 16)
		if err != nil {
			t.Fatalf("LogTail failed: %v", err)
		}
		if gotKB != 16 {
			t.Fatalf("kb sent = %d, want 16", gotKB)
		}
		if got != sample {
			t.Fatalf("LogTail = %q, want %q", got, sample)
		}
	})

	t.Run("ENOSYS returns typed ErrRPC", func(t *testing.T) {
		sock, _, _ := startMockServer(t, func(string, json.RawMessage) string {
			return `{"id":1,"ok":false,"error":{"code":"ENOSYS","message":"Capability not supported"}}`
		})
		client := NewClient(sock, 2*time.Second)
		for _, tc := range []struct {
			name string
			fn   func() (string, error)
		}{
			{"LogLive", func() (string, error) { return client.LogLive(context.Background()) }},
			{"LogTail", func() (string, error) { return client.LogTail(context.Background(), 8) }},
		} {
			_, err := tc.fn()
			if err == nil {
				t.Fatalf("%s: expected error, got nil", tc.name)
			}
			if kind := ClassifyError(err); kind != ErrRPC {
				t.Fatalf("%s: ClassifyError = %q, want %q", tc.name, kind, ErrRPC)
			}
			var rpcErr *RPCError
			if !errors.As(err, &rpcErr) || rpcErr.Code != "ENOSYS" {
				t.Fatalf("%s: expected *RPCError{Code:ENOSYS}, got %v", tc.name, err)
			}
		}
	})

	t.Run("invalid base64 returns ErrDecode", func(t *testing.T) {
		sock, _, _ := startMockServer(t, func(method string, _ json.RawMessage) string {
			return `{"id":1,"ok":true,"result":{"bytes":4,"content_base64":"!!!not-base64!!!"}}`
		})
		client := NewClient(sock, 2*time.Second)
		if _, err := client.LogLive(context.Background()); ClassifyError(err) != ErrDecode {
			t.Fatalf("LogLive invalid b64 ClassifyError = %q, want %q (err=%v)", ClassifyError(err), ErrDecode, err)
		}
		if _, err := client.LogTail(context.Background(), 8); ClassifyError(err) != ErrDecode {
			t.Fatalf("LogTail invalid b64 ClassifyError = %q, want %q (err=%v)", ClassifyError(err), ErrDecode, err)
		}
	})

	t.Run("context cancel unblocks in-flight LogTail promptly", func(t *testing.T) {
		release := make(chan struct{})
		t.Cleanup(func() { close(release) })

		sock, _, _ := startMockServer(t, func(string, json.RawMessage) string {
			<-release
			return `{"id":1,"ok":true,"result":{"kb":16,"bytes":0,"content_base64":""}}`
		})
		client := NewClient(sock, 30*time.Second)
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			time.Sleep(60 * time.Millisecond)
			cancel()
		}()

		start := time.Now()
		_, err := client.LogTail(ctx, 16)
		elapsed := time.Since(start)
		if err == nil {
			t.Fatal("expected error after cancel, got nil")
		}
		if kind := ClassifyError(err); kind != ErrTimeout {
			t.Fatalf("ClassifyError = %q, want %q (err=%v)", kind, ErrTimeout, err)
		}
		if elapsed > 2*time.Second {
			t.Fatalf("cancel took too long: %s", elapsed)
		}
	})
}

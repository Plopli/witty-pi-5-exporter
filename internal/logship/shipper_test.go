package logship

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Plopli/witty-pi-5-exporter/internal/wp5rpc"
)

type fakeSession struct {
	pingFn    func() (wp5rpc.PingResult, error)
	logLiveFn func() (string, error)
	logTailFn func(kb int) (string, error)
}

func (f *fakeSession) Ping() (wp5rpc.PingResult, error) { return f.pingFn() }
func (f *fakeSession) LogLive() (string, error)         { return f.logLiveFn() }
func (f *fakeSession) LogTail(kb int) (string, error)   { return f.logTailFn(kb) }
func (f *fakeSession) Close() error                     { return nil }

type fakeOpener struct {
	openFn func(ctx context.Context) (Session, error)
}

func (o *fakeOpener) Open(ctx context.Context) (Session, error) {
	return o.openFn(ctx)
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func readJSONL(t *testing.T, path string) []Entry {
	t.Helper()
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatalf("read jsonl %s: %v", path, err)
	}
	var out []Entry
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		var e Entry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("unmarshal jsonl %q: %v", line, err)
		}
		out = append(out, e)
	}
	return out
}

func TestCatchupOverlapAndDuplicateMessages(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "firmware.log")
	stateFile := filepath.Join(dir, "cursor.json")
	now := time.Date(2026, 12, 21, 18, 10, 0, 0, time.UTC)

	var mu sync.Mutex
	tailText := "truncated leading fragment without timestamp\n" +
		"[12-21 18:08:00.000] Button Down\n" +
		"[12-21 18:08:00.100] Button Up\n"
	liveText := "[12-21 18:08:00.100] Button Up\n" +
		"[12-21 18:09:00.000] Raspberry Pi is running.\n" +
		"[12-21 18:09:01.000] Raspberry Pi is running.\n"
	tailCalls := 0
	liveCalls := 0

	opener := &fakeOpener{openFn: func(context.Context) (Session, error) {
		return &fakeSession{
			pingFn: func() (wp5rpc.PingResult, error) {
				return wp5rpc.PingResult{Connected: true, ExtCaps: wp5rpc.CapLogExt}, nil
			},
			logTailFn: func(kb int) (string, error) {
				mu.Lock()
				defer mu.Unlock()
				tailCalls++
				if kb != 16 {
					t.Errorf("kb = %d, want 16", kb)
				}
				return tailText, nil
			},
			logLiveFn: func() (string, error) {
				mu.Lock()
				defer mu.Unlock()
				liveCalls++
				return liveText, nil
			},
		}, nil
	}}

	s := NewWithOpener(opener, Options{
		LogFile:       logFile,
		StateFile:     stateFile,
		TailKB:        16,
		DropPollNoise: true,
		Now:           func() time.Time { return now },
		Location:      time.UTC,
		Logger:        discardLogger(),
	})

	// Initial catch-up calls tail then live, drops truncated fragment, deduplicates overlap.
	s.SyncOnce(context.Background())
	entries := readJSONL(t, logFile)
	if len(entries) != 4 {
		t.Fatalf("got %d entries, want 4: %+v", len(entries), entries)
	}
	if entries[0].Source != "tail" || entries[0].Msg != "Button Down" {
		t.Fatalf("entry[0] = %+v", entries[0])
	}
	if entries[1].Source != "tail" || entries[1].Msg != "Button Up" {
		t.Fatalf("entry[1] = %+v", entries[1])
	}
	if entries[2].Source != "live" || entries[2].Msg != "Raspberry Pi is running." {
		t.Fatalf("entry[2] = %+v", entries[2])
	}
	if entries[3].Source != "live" || entries[3].Msg != "Raspberry Pi is running." {
		t.Fatalf("entry[3] = %+v", entries[3])
	}
	if tailCalls != 1 || liveCalls != 1 {
		t.Fatalf("calls tail=%d live=%d, want 1/1", tailCalls, liveCalls)
	}

	// Steady-state poll with identical live buffer emits 0 new lines and does not call tail.
	s.SyncOnce(context.Background())
	if got := len(readJSONL(t, logFile)); got != 4 {
		t.Fatalf("after duplicate poll got %d entries, want 4", got)
	}
	if tailCalls != 1 || liveCalls != 2 {
		t.Fatalf("after duplicate poll calls tail=%d live=%d, want 1/2", tailCalls, liveCalls)
	}

	// Steady-state poll with one new line emits only that new line.
	mu.Lock()
	liveText += "[12-21 18:09:30.500] OTA verify OK: slot=1 size=183464\n"
	mu.Unlock()
	s.SyncOnce(context.Background())
	entries = readJSONL(t, logFile)
	if len(entries) != 5 {
		t.Fatalf("got %d entries, want 5: %+v", len(entries), entries)
	}
	if entries[4].Event != "ota" || entries[4].Level != "info" {
		t.Fatalf("entry[4] = %+v", entries[4])
	}

	lines, errs, lastSync := s.Stats()
	if lines != 5 || errs != 0 || lastSync != float64(now.Unix()) {
		t.Fatalf("Stats() = (%d, %d, %v), want (5, 0, %v)", lines, errs, lastSync, float64(now.Unix()))
	}
}

func TestRestartPersistenceAndStaleTail(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "firmware.log")
	stateFile := filepath.Join(dir, "cursor.json")
	now := time.Date(2026, 12, 21, 18, 10, 0, 0, time.UTC)

	// First instance sees tail line 1 and live lines 2..3 (line 3 not yet flushed to flash tail!).
	s1 := NewWithOpener(&fakeOpener{openFn: func(context.Context) (Session, error) {
		return &fakeSession{
			pingFn: func() (wp5rpc.PingResult, error) {
				return wp5rpc.PingResult{Connected: true, ExtCaps: wp5rpc.CapLogExt}, nil
			},
			logTailFn: func(int) (string, error) {
				return "[12-21 18:00:01.000] Event 1\n[12-21 18:00:02.000] Event 2\n", nil
			},
			logLiveFn: func() (string, error) {
				return "[12-21 18:00:02.000] Event 2\n[12-21 18:00:03.000] Event 3\n", nil
			},
		}, nil
	}}, Options{
		LogFile:   logFile,
		StateFile: stateFile,
		Now:       func() time.Time { return now },
		Location:  time.UTC,
		Logger:    discardLogger(),
	})
	s1.SyncOnce(context.Background())
	if got := len(readJSONL(t, logFile)); got != 3 {
		t.Fatalf("s1 got %d entries, want 3", got)
	}

	// Second instance restarts with persisted cursor; tail still lags behind (only Event 0..1),
	// live still holds Event 2..3. Neither stale tail nor live should replay duplicates.
	s2 := NewWithOpener(&fakeOpener{openFn: func(context.Context) (Session, error) {
		return &fakeSession{
			pingFn: func() (wp5rpc.PingResult, error) {
				return wp5rpc.PingResult{Connected: true, ExtCaps: wp5rpc.CapLogExt}, nil
			},
			logTailFn: func(int) (string, error) {
				return "[12-21 18:00:00.000] Event 0\n[12-21 18:00:01.000] Event 1\n", nil
			},
			logLiveFn: func() (string, error) {
				return "[12-21 18:00:02.000] Event 2\n[12-21 18:00:03.000] Event 3\n", nil
			},
		}, nil
	}}, Options{
		LogFile:   logFile,
		StateFile: stateFile,
		Now:       func() time.Time { return now },
		Location:  time.UTC,
		Logger:    discardLogger(),
	})
	s2.SyncOnce(context.Background())
	if got := len(readJSONL(t, logFile)); got != 3 {
		t.Fatalf("s2 after restart replayed duplicates: got %d entries, want 3", got)
	}
}

func TestBufferWrapTriggersTailRecovery(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "firmware.log")
	now := time.Date(2026, 12, 21, 18, 10, 0, 0, time.UTC)

	var mu sync.Mutex
	tailText := "[12-21 18:00:01.000] Line 1\n"
	liveText := "[12-21 18:00:01.000] Line 1\n"
	tailCalls := 0

	s := NewWithOpener(&fakeOpener{openFn: func(context.Context) (Session, error) {
		return &fakeSession{
			pingFn: func() (wp5rpc.PingResult, error) {
				return wp5rpc.PingResult{Connected: true, ExtCaps: wp5rpc.CapLogExt}, nil
			},
			logTailFn: func(int) (string, error) {
				mu.Lock()
				defer mu.Unlock()
				tailCalls++
				return tailText, nil
			},
			logLiveFn: func() (string, error) {
				mu.Lock()
				defer mu.Unlock()
				return liveText, nil
			},
		}, nil
	}}, Options{
		LogFile:  logFile,
		Now:      func() time.Time { return now },
		Location: time.UTC,
		Logger:   discardLogger(),
	})

	s.SyncOnce(context.Background())
	if tailCalls != 1 {
		t.Fatalf("initial tailCalls = %d, want 1", tailCalls)
	}

	// Simulate RAM ring buffer wrapping completely past Line 1.
	mu.Lock()
	tailText = "[12-21 18:00:01.000] Line 1\n[12-21 18:00:02.000] Line 2\n[12-21 18:00:03.000] Line 3\n"
	liveText = "[12-21 18:00:03.000] Line 3\n[12-21 18:00:04.000] Line 4\n"
	mu.Unlock()

	s.SyncOnce(context.Background())
	if tailCalls != 2 {
		t.Fatalf("wrap recovery tailCalls = %d, want 2", tailCalls)
	}
	entries := readJSONL(t, logFile)
	want := []string{"Line 1", "Line 2", "Line 3", "Line 4"}
	if len(entries) != len(want) {
		t.Fatalf("got %d entries, want %d: %+v", len(entries), len(want), entries)
	}
	for i, msg := range want {
		if entries[i].Msg != msg {
			t.Errorf("entry[%d].Msg = %q, want %q", i, entries[i].Msg, msg)
		}
	}
}

func TestPollNoiseFilter(t *testing.T) {
	input := strings.Join([]string{
		"[12-21 18:00:00.000] Admin CMD: Log RAM Snapshot",
		"[12-21 18:00:00.100] Admin CMD: Log Tail",
		"[12-21 18:00:00.200] Admin CMD: OTA Info",
		"[12-21 18:00:00.300] Chunk: 1024 bytes (offset now 1024/4096)",
		"[12-21 18:00:00.400] Admin CMD: File Download Next",
		"[12-21 18:00:00.500] Download complete",
		"[12-21 18:00:00.600] Admin CMD: OTA Info failed (status=0x05)",
		"[12-21 18:00:00.700] Admin CMD: Log Tail failed (status=0x02)",
		"[12-21 18:00:00.800] Admin CMD: File Download Next failed (status=0x03)",
		"[12-21 18:00:00.900] Warm reboot handoff OK (GP13=1 GP12=0 mode=0 slot=0 tbyb=0)",
	}, "\n") + "\n"

	filtered := parseLines(input, true)
	if len(filtered) != 4 {
		t.Fatalf("filtered len = %d, want 4: %+v", len(filtered), filtered)
	}
	if !strings.Contains(filtered[0].msg, "OTA Info failed") ||
		!strings.Contains(filtered[1].msg, "Log Tail failed") ||
		!strings.Contains(filtered[2].msg, "File Download Next failed") ||
		!strings.Contains(filtered[3].msg, "Warm reboot handoff OK") {
		t.Fatalf("unexpected filtered lines: %+v", filtered)
	}

	unfiltered := parseLines(input, false)
	if len(unfiltered) != 10 {
		t.Fatalf("unfiltered len = %d, want 10", len(unfiltered))
	}
}

func TestResolveTimestamp(t *testing.T) {
	loc := time.FixedZone("CET", 3600)

	cases := []struct {
		name      string
		hatTS     string
		now       time.Time
		wantValid bool
		wantTS    string
	}{
		{
			name:      "normal local to UTC",
			hatTS:     "12-21 19:00:05.250",
			now:       time.Date(2026, 12, 21, 18, 1, 0, 0, time.UTC),
			wantValid: true,
			wantTS:    "2026-12-21T18:00:05.250Z",
		},
		{
			name:      "year rollover backward (Dec 31 seen on Jan 1)",
			hatTS:     "12-31 23:59:50.000",
			now:       time.Date(2027, 1, 1, 0, 0, 5, 0, time.UTC),
			wantValid: true,
			wantTS:    "2026-12-31T22:59:50.000Z",
		},
		{
			name:      "year rollover forward (Jan 1 seen on Dec 31)",
			hatTS:     "01-01 00:00:05.000",
			now:       time.Date(2026, 12, 31, 22, 59, 55, 0, time.UTC),
			wantValid: false, // 01-01 00:00: prefix treated as pre-RTC cold boot
			wantTS:    "2026-12-31T22:59:55.000Z",
		},
		{
			name:      "year rollover forward (Jan 1 01:00 seen on Dec 31)",
			hatTS:     "01-01 01:00:05.000",
			now:       time.Date(2026, 12, 31, 23, 59, 55, 0, time.UTC),
			wantValid: true,
			wantTS:    "2027-01-01T00:00:05.000Z",
		},
		{
			name:      "cold boot pre-RTC",
			hatTS:     "01-01 00:00:02.100",
			now:       time.Date(2026, 12, 21, 18, 0, 0, 0, time.UTC),
			wantValid: false,
			wantTS:    "2026-12-21T18:00:00.000Z",
		},
		{
			name:      "skew over 24h",
			hatTS:     "12-19 10:00:00.000",
			now:       time.Date(2026, 12, 21, 18, 0, 0, 0, time.UTC),
			wantValid: false,
			wantTS:    "2026-12-21T18:00:00.000Z",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, valid := resolveTimestamp(tc.hatTS, tc.now, loc)
			if valid != tc.wantValid {
				t.Fatalf("valid = %v, want %v", valid, tc.wantValid)
			}
			if s := got.Format("2006-01-02T15:04:05.000Z"); s != tc.wantTS {
				t.Fatalf("ts = %q, want %q", s, tc.wantTS)
			}
		})
	}
}

func TestClassifyLevelAndEvent(t *testing.T) {
	cases := []struct {
		msg   string
		level string
		event string
	}{
		{"Warm reboot handoff OK (GP13=1 GP12=0 mode=0 slot=0 tbyb=0)", "info", "warm_reboot"},
		{"OTA TBYB committed (slot=1)", "info", "ota"},
		{"TBYB commit timeout; rolling back cleanly", "warn", "ota"},
		{"Over-temperature shutdown occurs.", "warn", "temp_alert"},
		{"Entering hibernation...", "info", "hibernate"},
		{"RTC scheduled action is due.", "info", "rtc_alarm"},
		{"Button Down", "info", "button"},
		{"Failed to load and run script: /schedule/foo.wpi", "error", "schedule"},
		{"Configuration parsing failed: /conf/WittyPi5.conf", "error", "config"},
		{"WARNING: MCU rebooted by hardware watchdog!", "warn", "power"},
		{"Admin CMD: Format Disk", "info", "admin"},
		{"Custom diagnostic message", "info", "general"},
	}

	for _, tc := range cases {
		if got := classifyLevel(tc.msg); got != tc.level {
			t.Errorf("classifyLevel(%q) = %q, want %q", tc.msg, got, tc.level)
		}
		if got := classifyEvent(tc.msg); got != tc.event {
			t.Errorf("classifyEvent(%q) = %q, want %q", tc.msg, got, tc.event)
		}
	}
}

func TestUnsupportedENOENTAndRotation(t *testing.T) {
	t.Run("stock v1.8 and ENOSYS idle with zero errors", func(t *testing.T) {
		dir := t.TempDir()
		logFile := filepath.Join(dir, "firmware.log")
		mode := 0
		s := NewWithOpener(&fakeOpener{openFn: func(context.Context) (Session, error) {
			return &fakeSession{
				pingFn: func() (wp5rpc.PingResult, error) {
					caps := 0
					if mode == 1 {
						caps = wp5rpc.CapLogExt
					}
					return wp5rpc.PingResult{Connected: true, ExtCaps: caps}, nil
				},
				logTailFn: func(int) (string, error) {
					return "", &wp5rpc.RPCError{Code: "ENOSYS", Message: "unsupported"}
				},
				logLiveFn: func() (string, error) {
					return "", &wp5rpc.RPCError{Code: "ENOSYS", Message: "unsupported"}
				},
			}, nil
		}}, Options{LogFile: logFile, Logger: discardLogger()})

		s.SyncOnce(context.Background())
		mode = 1
		s.SyncOnce(context.Background())

		lines, errs, _ := s.Stats()
		if lines != 0 || errs != 0 {
			t.Fatalf("Stats() = (%d, %d), want (0, 0)", lines, errs)
		}
		if _, err := os.Stat(logFile); !os.IsNotExist(err) {
			t.Fatalf("expected no log file created when idle")
		}
	})

	t.Run("ENOENT on log.tail falls through to log.live cleanly", func(t *testing.T) {
		dir := t.TempDir()
		logFile := filepath.Join(dir, "firmware.log")
		s := NewWithOpener(&fakeOpener{openFn: func(context.Context) (Session, error) {
			return &fakeSession{
				pingFn: func() (wp5rpc.PingResult, error) {
					return wp5rpc.PingResult{Connected: true, ExtCaps: wp5rpc.CapLogExt}, nil
				},
				logTailFn: func(int) (string, error) {
					return "", &wp5rpc.RPCError{Code: "ENOENT", Message: "no log file"}
				},
				logLiveFn: func() (string, error) {
					return "[12-21 18:00:00.000] Raspberry Pi is running.\n", nil
				},
			}, nil
		}}, Options{LogFile: logFile, Location: time.UTC, Logger: discardLogger()})

		s.SyncOnce(context.Background())
		lines, errs, _ := s.Stats()
		if lines != 1 || errs != 0 {
			t.Fatalf("Stats() = (%d, %d), want (1, 0)", lines, errs)
		}
	})

	t.Run("external logrotate rename handled without SIGHUP", func(t *testing.T) {
		dir := t.TempDir()
		logFile := filepath.Join(dir, "firmware.log")
		var mu sync.Mutex
		seq := 1
		s := NewWithOpener(&fakeOpener{openFn: func(context.Context) (Session, error) {
			return &fakeSession{
				pingFn: func() (wp5rpc.PingResult, error) {
					return wp5rpc.PingResult{Connected: true, ExtCaps: wp5rpc.CapLogExt}, nil
				},
				logTailFn: func(int) (string, error) { return "", nil },
				logLiveFn: func() (string, error) {
					mu.Lock()
					defer mu.Unlock()
					var b strings.Builder
					for i := 1; i <= seq; i++ {
						fmt.Fprintf(&b, "[12-21 18:00:%02d.000] Event %d\n", i, i)
					}
					return b.String(), nil
				},
			}, nil
		}}, Options{LogFile: logFile, Location: time.UTC, Logger: discardLogger()})

		s.SyncOnce(context.Background())
		if err := os.Rename(logFile, logFile+".1"); err != nil {
			t.Fatalf("rename: %v", err)
		}
		mu.Lock()
		seq = 2
		mu.Unlock()
		s.SyncOnce(context.Background())

		rotated := readJSONL(t, logFile+".1")
		fresh := readJSONL(t, logFile)
		if len(rotated) != 1 || rotated[0].Msg != "Event 1" {
			t.Fatalf("rotated = %+v", rotated)
		}
		if len(fresh) != 1 || fresh[0].Msg != "Event 2" {
			t.Fatalf("fresh = %+v", fresh)
		}
	})
}

func TestRunShutsDownCleanly(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "firmware.log")
	s := NewWithOpener(&fakeOpener{openFn: func(context.Context) (Session, error) {
		return &fakeSession{
			pingFn: func() (wp5rpc.PingResult, error) {
				return wp5rpc.PingResult{Connected: true, ExtCaps: wp5rpc.CapLogExt}, nil
			},
			logTailFn: func(int) (string, error) { return "", nil },
			logLiveFn: func() (string, error) { return "", nil },
		}, nil
	}}, Options{
		LogFile:  logFile,
		Interval: 20 * time.Millisecond,
		Logger:   discardLogger(),
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Run(ctx)
	}()

	time.Sleep(50 * time.Millisecond)
	cancel()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not exit promptly after context cancellation")
	}
}

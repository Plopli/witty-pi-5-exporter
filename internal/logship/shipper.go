package logship

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Plopli/witty-pi-5-exporter/internal/wp5rpc"
)

const (
	cursorVersion = 1
	cursorWindow  = 64
	defaultTailKB = 16
)

var (
	lineRe = regexp.MustCompile(`^\[(\d{2}-\d{2} \d{2}:\d{2}:\d{2}\.\d{3})\] (.*)$`)

	pollNoiseRegexes = []*regexp.Regexp{
		regexp.MustCompile(`^Admin CMD: (Log RAM Snapshot|Log Tail|OTA Info)$`),
		regexp.MustCompile(`^Chunk: \d+ bytes`),
		regexp.MustCompile(`^Admin CMD: File Download Next$`),
		regexp.MustCompile(`^Download complete$`),
	}
)

// Session defines the minimal wp5d RPC session operations used by Shipper.
type Session interface {
	Ping() (wp5rpc.PingResult, error)
	LogLive() (string, error)
	LogTail(kb int) (string, error)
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

// Options configures the RP2350 firmware JSONL log shipper.
type Options struct {
	LogFile       string
	StateFile     string
	Interval      time.Duration
	TailKB        int
	DropPollNoise bool
	RPCTimeout    time.Duration
	Now           func() time.Time
	Location      *time.Location
	Logger        *slog.Logger
}

// Entry is a single structured JSONL firmware log record.
type Entry struct {
	TS         string `json:"ts"`
	HatTS      string `json:"hat_ts"`
	HatTSValid bool   `json:"hat_ts_valid"`
	Source     string `json:"source"`
	Level      string `json:"level"`
	Event      string `json:"event"`
	Msg        string `json:"msg"`
}

type parsedLine struct {
	hatTS string
	msg   string
	hash  string
}

type cursorFile struct {
	Version int      `json:"version"`
	Hashes  []string `json:"hashes"`
}

// Shipper polls wp5d read-only log.tail and log.live endpoints, deduplicates lines
// across wraps and restarts using an overlap-anchored SHA-256 hash window, and
// appends structured JSONL records suitable for Grafana Alloy and external logrotate.
type Shipper struct {
	opener Opener
	opts   Options
	nowFn  func() time.Time
	loc    *time.Location
	logger *slog.Logger

	mu                 sync.Mutex
	cursor             []string
	needCatchup        bool
	loggedUnsupported  bool

	linesExported atomic.Uint64
	syncErrors    atomic.Uint64
	lastSyncUnix  atomic.Int64
}

// New constructs a Shipper backed by a *wp5rpc.Client.
func New(client *wp5rpc.Client, opts Options) *Shipper {
	return NewWithOpener(wp5rpcAdapter{client: client}, opts)
}

// NewWithOpener constructs a Shipper using a custom Opener (useful for testing).
func NewWithOpener(opener Opener, opts Options) *Shipper {
	if opts.Interval <= 0 {
		opts.Interval = 60 * time.Second
	}
	if opts.TailKB <= 0 {
		opts.TailKB = defaultTailKB
	}
	if opts.RPCTimeout <= 0 {
		opts.RPCTimeout = 60 * time.Second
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

	s := &Shipper{
		opener:      opener,
		opts:        opts,
		nowFn:       nowFn,
		loc:         loc,
		logger:      logger,
		needCatchup: true,
	}
	s.loadCursor()
	return s
}

// Stats returns thread-safe self-metrics for Prometheus exposition.
func (s *Shipper) Stats() (linesExported uint64, syncErrors uint64, lastSyncUnix float64) {
	return s.linesExported.Load(), s.syncErrors.Load(), float64(s.lastSyncUnix.Load())
}

// Run performs an immediate sync and then polls every opts.Interval until ctx is cancelled.
func (s *Shipper) Run(ctx context.Context) {
	s.SyncOnce(ctx)

	ticker := time.NewTicker(s.opts.Interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.SyncOnce(ctx)
		}
	}
}

// SyncOnce executes a single poll cycle against wp5d.
func (s *Shipper) SyncOnce(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}

	callCtx, cancel := context.WithTimeout(ctx, s.opts.RPCTimeout)
	defer cancel()

	sess, err := s.opener.Open(callCtx)
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		s.mu.Lock()
		s.needCatchup = true
		s.mu.Unlock()
		s.syncErrors.Add(1)
		s.logger.Warn("firmware log shipper connect failed", "error", err)
		return
	}
	defer func() { _ = sess.Close() }()

	ping, err := sess.Ping()
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		s.mu.Lock()
		s.needCatchup = true
		s.mu.Unlock()
		s.syncErrors.Add(1)
		s.logger.Warn("firmware log shipper daemon.ping failed", "error", err)
		return
	}
	if !ping.Connected {
		s.mu.Lock()
		s.needCatchup = true
		s.mu.Unlock()
		s.syncErrors.Add(1)
		s.logger.Warn("firmware log shipper reports device disconnected")
		return
	}
	if (ping.ExtCaps & wp5rpc.CapLogExt) == 0 {
		s.markUnsupported("ext_caps lacks CapLogExt")
		return
	}

	s.mu.Lock()
	catchup := s.needCatchup
	cursor := cloneSlice(s.cursor)
	s.mu.Unlock()

	now := s.nowFn()
	var entries []Entry

	if catchup {
		tailText, err := sess.LogTail(s.opts.TailKB)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if isRPCErrorCode(err, "ENOSYS") {
				s.markUnsupported("log.tail returned ENOSYS")
				return
			}
			if isRPCErrorCode(err, "ENOENT") {
				tailText = ""
			} else {
				s.syncErrors.Add(1)
				s.logger.Warn("firmware log shipper log.tail failed", "error", err)
				return
			}
		}

		tailLines := parseLines(tailText, s.opts.DropPollNoise)
		emitTail, nextCursor, _ := matchBatch(cursor, tailLines, true)
		entries = append(entries, s.buildEntries(emitTail, "tail", now)...)
		cursor = nextCursor

		liveText, err := sess.LogLive()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if isRPCErrorCode(err, "ENOSYS") {
				s.markUnsupported("log.live returned ENOSYS")
				return
			}
			s.syncErrors.Add(1)
			s.logger.Warn("firmware log shipper log.live failed", "error", err)
			return
		}

		liveLines := parseLines(liveText, s.opts.DropPollNoise)
		emitLive, nextCursor, _ := matchBatch(cursor, liveLines, true)
		entries = append(entries, s.buildEntries(emitLive, "live", now)...)
		cursor = nextCursor
	} else {
		liveText, err := sess.LogLive()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if isRPCErrorCode(err, "ENOSYS") {
				s.markUnsupported("log.live returned ENOSYS")
				return
			}
			s.mu.Lock()
			s.needCatchup = true
			s.mu.Unlock()
			s.syncErrors.Add(1)
			s.logger.Warn("firmware log shipper log.live failed", "error", err)
			return
		}

		liveLines := parseLines(liveText, s.opts.DropPollNoise)
		emitLive, nextCursor, wrapped := matchBatch(cursor, liveLines, false)
		if wrapped {
			tailText, err := sess.LogTail(s.opts.TailKB)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				if isRPCErrorCode(err, "ENOSYS") {
					s.markUnsupported("log.tail returned ENOSYS")
					return
				}
				if !isRPCErrorCode(err, "ENOENT") {
					s.syncErrors.Add(1)
					s.logger.Warn("firmware log shipper wrap recovery log.tail failed", "error", err)
				}
			} else {
				tailLines := parseLines(tailText, s.opts.DropPollNoise)
				emitTail, afterTailCursor, _ := matchBatch(cursor, tailLines, true)
				entries = append(entries, s.buildEntries(emitTail, "tail", now)...)
				cursor = afterTailCursor
			}
			emitLive, nextCursor, _ = matchBatch(cursor, liveLines, true)
		}
		entries = append(entries, s.buildEntries(emitLive, "live", now)...)
		cursor = nextCursor
	}

	if len(entries) > 0 {
		if err := appendJSONL(s.opts.LogFile, entries); err != nil {
			s.syncErrors.Add(1)
			s.logger.Warn("firmware log shipper failed to write jsonl", "file", s.opts.LogFile, "error", err)
			return
		}
		s.linesExported.Add(uint64(len(entries)))
		if err := s.saveCursor(cursor); err != nil {
			s.syncErrors.Add(1)
			s.logger.Warn("firmware log shipper failed to persist cursor", "file", s.opts.StateFile, "error", err)
		}
	}

	s.mu.Lock()
	s.cursor = cursor
	s.needCatchup = false
	s.loggedUnsupported = false
	s.mu.Unlock()
	s.lastSyncUnix.Store(now.Unix())
}

func (s *Shipper) markUnsupported(reason string) {
	s.mu.Lock()
	shouldLog := !s.loggedUnsupported
	s.loggedUnsupported = true
	s.needCatchup = false
	s.mu.Unlock()
	if shouldLog {
		s.logger.Info("firmware log shipping idle: device does not support extended log RPCs", "reason", reason)
	}
}

func (s *Shipper) buildEntries(lines []parsedLine, source string, now time.Time) []Entry {
	if len(lines) == 0 {
		return nil
	}
	out := make([]Entry, 0, len(lines))
	for _, pl := range lines {
		ts, valid := resolveTimestamp(pl.hatTS, now, s.loc)
		out = append(out, Entry{
			TS:         ts.Format("2006-01-02T15:04:05.000Z"),
			HatTS:      pl.hatTS,
			HatTSValid: valid,
			Source:     source,
			Level:      classifyLevel(pl.msg),
			Event:      classifyEvent(pl.msg),
			Msg:        pl.msg,
		})
	}
	return out
}

func parseLines(text string, dropPollNoise bool) []parsedLine {
	if text == "" {
		return nil
	}
	rawLines := strings.Split(text, "\n")
	out := make([]parsedLine, 0, len(rawLines))
	for _, line := range rawLines {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		m := lineRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		hatTS, msg := m[1], m[2]
		if dropPollNoise && isPollNoise(msg) {
			continue
		}
		sum := sha256.Sum256([]byte(line))
		out = append(out, parsedLine{
			hatTS: hatTS,
			msg:   msg,
			hash:  hex.EncodeToString(sum[:]),
		})
	}
	return out
}

func isPollNoise(msg string) bool {
	for _, re := range pollNoiseRegexes {
		if re.MatchString(msg) {
			return true
		}
	}
	return false
}

// matchBatch aligns batch against the ordered cursor hash window (oldest..newest).
// When emitOnWrap is false and no overlap or stale-snapshot relation is found,
// it returns wrapped=true without advancing cursor so the caller can invoke log.tail.
func matchBatch(cursor []string, batch []parsedLine, emitOnWrap bool) (emit []parsedLine, nextCursor []string, wrapped bool) {
	n := len(batch)
	m := len(cursor)
	if n == 0 {
		return nil, cloneSlice(cursor), false
	}
	if m == 0 {
		return batch, tailHashes(nil, batch), false
	}

	// 1. Longest suffix of cursor matching any contiguous slice of batch (rightmost on tie).
	maxK := m
	if n < maxK {
		maxK = n
	}
	for k := maxK; k >= 1; k-- {
		suf := cursor[m-k : m]
		for i := n - k; i >= 0; i-- {
			if matchSlice(suf, batch[i:i+k]) {
				emitted := batch[i+k:]
				return emitted, tailHashes(cursor, emitted), false
			}
		}
	}

	// 2. Stale snapshot guard: batch is wholly contained inside cursor.
	if n <= m {
		for j := 0; j <= m-n; j++ {
			if matchSlice(cursor[j:j+n], batch) {
				return nil, cloneSlice(cursor), false
			}
		}
	}

	// 3. Stale snapshot guard: suffix of batch matches prefix of cursor.
	for k := maxK; k >= 1; k-- {
		if matchSlice(cursor[0:k], batch[n-k:n]) {
			return nil, cloneSlice(cursor), false
		}
	}

	// 4. Disjoint batch (buffer wrapped or first post-truncation batch).
	if !emitOnWrap {
		return nil, cloneSlice(cursor), true
	}
	return batch, tailHashes(cursor, batch), true
}

func matchSlice(hashes []string, lines []parsedLine) bool {
	if len(hashes) != len(lines) {
		return false
	}
	for i := range hashes {
		if hashes[i] != lines[i].hash {
			return false
		}
	}
	return true
}

func tailHashes(existing []string, added []parsedLine) []string {
	total := len(existing) + len(added)
	start := 0
	if total > cursorWindow {
		start = total - cursorWindow
	}
	out := make([]string, 0, total-start)
	for i := start; i < total; i++ {
		if i < len(existing) {
			out = append(out, existing[i])
		} else {
			out = append(out, added[i-len(existing)].hash)
		}
	}
	return out
}

func resolveTimestamp(hatTS string, now time.Time, loc *time.Location) (time.Time, bool) {
	if strings.HasPrefix(hatTS, "01-01 00:00:") {
		return now.UTC(), false
	}
	// Format: MM-DD HH:MM:SS.mmm
	if len(hatTS) != 18 {
		return now.UTC(), false
	}
	month, err1 := strconv.Atoi(hatTS[0:2])
	day, err2 := strconv.Atoi(hatTS[3:5])
	hour, err3 := strconv.Atoi(hatTS[6:8])
	minute, err4 := strconv.Atoi(hatTS[9:11])
	sec, err5 := strconv.Atoi(hatTS[12:14])
	ms, err6 := strconv.Atoi(hatTS[15:18])
	if err1 != nil || err2 != nil || err3 != nil || err4 != nil || err5 != nil || err6 != nil {
		return now.UTC(), false
	}
	if month < 1 || month > 12 || day < 1 || day > 31 || hour > 23 || minute > 59 || sec > 59 || ms > 999 {
		return now.UTC(), false
	}

	nowInLoc := now.In(loc)
	var (
		best     time.Time
		bestDiff time.Duration
		found    bool
	)
	for _, year := range []int{nowInLoc.Year() - 1, nowInLoc.Year(), nowInLoc.Year() + 1} {
		cand := time.Date(year, time.Month(month), day, hour, minute, sec, ms*int(time.Millisecond), loc)
		if int(cand.Month()) != month || cand.Day() != day {
			continue
		}
		diff := cand.Sub(now)
		if diff < 0 {
			diff = -diff
		}
		if !found || diff < bestDiff {
			best = cand
			bestDiff = diff
			found = true
		}
	}
	if !found || bestDiff > 24*time.Hour {
		return now.UTC(), false
	}
	return best.UTC(), true
}

func classifyLevel(msg string) string {
	lower := strings.ToLower(msg)
	for _, kw := range []string{"error", "failed", "can't open", "cannot ", "crc mismatch", "overflowed"} {
		if strings.Contains(lower, kw) {
			return "error"
		}
	}
	for _, kw := range []string{
		"warning", "rejected", "invalid", "ignored", "postponed",
		"timed out", "timeout", "aborted", "rollback", "rolling back",
		"watchdog", "failover", "low voltage", "over-temperature",
		"below-temperature", "stale", "unknown admin",
	} {
		if strings.Contains(lower, kw) {
			return "warn"
		}
	}
	return "info"
}

func classifyEvent(msg string) string {
	lower := strings.ToLower(msg)
	switch {
	case strings.Contains(lower, "warm reboot") || strings.Contains(lower, "handoff"):
		return "warm_reboot"
	case strings.Contains(lower, "ota") || strings.Contains(lower, "tbyb"):
		return "ota"
	case strings.Contains(lower, "temperature") || strings.Contains(lower, "over-temp") ||
		strings.Contains(lower, "below-temp") || strings.Contains(lower, "temp alert"):
		return "temp_alert"
	case strings.Contains(lower, "hibernat") || strings.Contains(lower, "pulse wake") ||
		strings.Contains(lower, "pulse timer") || strings.Contains(lower, "powman"):
		return "hibernate"
	case strings.Contains(lower, "rtc") || strings.Contains(lower, "alarm") || strings.Contains(lower, "dst"):
		return "rtc_alarm"
	case strings.Contains(lower, "button"):
		return "button"
	case strings.Contains(lower, "script") || strings.Contains(lower, "scheduled") || strings.Contains(lower, "schedule"):
		return "schedule"
	case strings.Contains(lower, "conf") || strings.Contains(lower, "factory reset"):
		return "config"
	case strings.Contains(lower, "raspberry pi") || strings.Contains(lower, "power") ||
		strings.Contains(lower, "voltage") || strings.Contains(lower, "failover") ||
		strings.Contains(lower, "watchdog") || strings.Contains(lower, "default on") ||
		strings.Contains(lower, "shutdown") || strings.Contains(lower, "startup") ||
		strings.Contains(lower, "woke up"):
		return "power"
	case strings.Contains(lower, "admin cmd") || strings.Contains(lower, "upload") ||
		strings.Contains(lower, "download") || strings.Contains(lower, "delete") ||
		strings.Contains(lower, "chunk:") || strings.Contains(lower, "listing files") ||
		strings.Contains(lower, "set directory") || strings.Contains(lower, "product info") ||
		strings.Contains(lower, "format disk") || strings.Contains(lower, "eeprom"):
		return "admin"
	default:
		return "general"
	}
}

func appendJSONL(path string, entries []Entry) error {
	if path == "" || len(entries) == 0 {
		return nil
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	var buf []byte
	for _, e := range entries {
		b, err := json.Marshal(e)
		if err != nil {
			return err
		}
		buf = append(buf, b...)
		buf = append(buf, '\n')
	}

	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(buf); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func (s *Shipper) loadCursor() {
	if s.opts.StateFile == "" {
		return
	}
	data, err := os.ReadFile(s.opts.StateFile)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			s.logger.Warn("firmware log shipper failed to read cursor file", "file", s.opts.StateFile, "error", err)
		}
		return
	}
	var cf cursorFile
	if err := json.Unmarshal(data, &cf); err != nil || cf.Version != cursorVersion {
		s.logger.Warn("firmware log shipper ignoring invalid cursor file", "file", s.opts.StateFile)
		return
	}
	hashes := cf.Hashes
	if len(hashes) > cursorWindow {
		hashes = hashes[len(hashes)-cursorWindow:]
	}
	s.cursor = cloneSlice(hashes)
}

func (s *Shipper) saveCursor(hashes []string) error {
	if s.opts.StateFile == "" {
		return nil
	}
	dir := filepath.Dir(s.opts.StateFile)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return err
		}
	}
	payload, err := json.Marshal(cursorFile{
		Version: cursorVersion,
		Hashes:  hashes,
	})
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".firmware-log-cursor-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(payload); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o640); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, s.opts.StateFile); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func isRPCErrorCode(err error, code string) bool {
	var rpcErr *wp5rpc.RPCError
	return errors.As(err, &rpcErr) && rpcErr.Code == code
}

func cloneSlice(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

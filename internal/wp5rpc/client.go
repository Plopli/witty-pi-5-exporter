package wp5rpc

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync/atomic"
	"time"
)

// MaxResponseBytes bounds a single NDJSON response line read from wp5d.
// Sized to hold up to log.tail(255) (~348 KiB base64 JSON) comfortably.
const MaxResponseBytes = 512 * 1024

// Extended firmware capability bitmask values advertised in ext_caps.
const (
	CapLogExt       = 0x01
	CapTransferExt  = 0x02
	CapTelemetryExt = 0x04
	CapOTAExt       = 0x08
)

// ErrorKind categorizes client errors for Prometheus scrape error telemetry.
type ErrorKind string

const (
	ErrConnect ErrorKind = "connect"
	ErrTimeout ErrorKind = "timeout"
	ErrRPC     ErrorKind = "rpc"
	ErrDecode  ErrorKind = "decode"
)

// RPCError represents a structured error returned by wp5d (ok == false).
type RPCError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *RPCError) Error() string {
	if e == nil {
		return "wp5d rpc error"
	}
	return fmt.Sprintf("wp5d rpc error [%s]: %s", e.Code, e.Message)
}

// ClientError wraps an error with a canonical ErrorKind and RPC method name.
type ClientError struct {
	Kind   ErrorKind
	Method string
	Err    error
}

func (e *ClientError) Error() string {
	if e.Method != "" {
		return fmt.Sprintf("%s (%s): %v", e.Method, e.Kind, e.Err)
	}
	return fmt.Sprintf("%s: %v", e.Kind, e.Err)
}

func (e *ClientError) Unwrap() error { return e.Err }

// ClassifyError maps an error to its canonical ErrorKind.
func ClassifyError(err error) ErrorKind {
	if err == nil {
		return ""
	}
	var ce *ClientError
	if errors.As(err, &ce) && ce.Kind != "" {
		return ce.Kind
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return ErrTimeout
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return ErrTimeout
	}
	var re *RPCError
	if errors.As(err, &re) {
		return ErrRPC
	}
	return ErrConnect
}

// PingResult matches the wp5d daemon.ping result object.
type PingResult struct {
	Version          string  `json:"version"`
	PID              int     `json:"pid"`
	Connected        bool    `json:"connected"`
	Model            string  `json:"model"`
	FWVersion        *string `json:"fw_version"`
	ExtCaps          int     `json:"ext_caps"`
	NTPSynced        bool    `json:"ntp_synced"`
	LastRTCSyncEpoch *int64  `json:"last_rtc_sync_epoch"`
}

// RTCTime matches the rtc_time object in status.get.
type RTCTime struct {
	Year   int `json:"year"`
	Month  int `json:"month"`
	Day    int `json:"day"`
	Hour   int `json:"hour"`
	Minute int `json:"minute"`
	Second int `json:"second"`
	Wday   int `json:"wday"`
}

// DSTTimeSpec matches dst.begin and dst.end in status.get.
type DSTTimeSpec struct {
	Month   int `json:"month"`
	Week    int `json:"week"`
	Weekday int `json:"weekday"`
	Date    int `json:"date"`
	Hour    int `json:"hour"`
	Minute  int `json:"minute"`
}

// DSTState matches the dst object in status.get.
type DSTState struct {
	Enabled       bool        `json:"enabled"`
	OffsetMinutes int         `json:"offset_minutes"`
	FixedDate     bool        `json:"fixed_date"`
	Applied       bool        `json:"applied"`
	Begin         DSTTimeSpec `json:"begin"`
	End           DSTTimeSpec `json:"end"`
}

// AlarmState matches startup_alarm and shutdown_alarm in status.get.
type AlarmState struct {
	Valid  bool `json:"valid"`
	Day    int  `json:"day"`
	Hour   int  `json:"hour"`
	Minute int  `json:"minute"`
	Second int  `json:"second"`
}

// ExtTelemetry matches ext_telemetry returned by extended firmware.
type ExtTelemetry struct {
	RPi3V3Present  bool `json:"rpi_3v3_present"`
	HWWdogReboot   bool `json:"hw_watchdog_reboot"`
	VinRecoverable bool `json:"vin_recoverable"`
	USBMscMounted  bool `json:"usb_msc_mounted"`
	FailoverCount  int  `json:"failover_count"`
	WatchdogResets int  `json:"watchdog_resets"`
}

// StatusResult matches the wp5d status.get result object.
type StatusResult struct {
	Model          string        `json:"model"`
	ModelID        int           `json:"model_id"`
	FWVersion      *string       `json:"fw_version"`
	TemperatureC   float64       `json:"temperature_c"`
	PowerMode      int           `json:"power_mode"`
	VusbV          float64       `json:"vusb_v"`
	VinV           float64       `json:"vin_v"`
	VoutV          float64       `json:"vout_v"`
	IoutA          float64       `json:"iout_a"`
	RPiState       int           `json:"rpi_state"`
	StartupReason  string        `json:"startup_reason"`
	ShutdownReason string        `json:"shutdown_reason"`
	ScriptInUse    bool          `json:"script_in_use"`
	RTCValid       bool          `json:"rtc_valid"`
	RTCTime        *RTCTime      `json:"rtc_time"`
	DST            *DSTState     `json:"dst"`
	StartupAlarm   AlarmState    `json:"startup_alarm"`
	ShutdownAlarm  AlarmState    `json:"shutdown_alarm"`
	ExtCaps        int           `json:"ext_caps"`
	ExtTelemetry   *ExtTelemetry `json:"ext_telemetry"`
}

// FirmwareInfoResult matches the wp5d firmware.info result object.
type FirmwareInfoResult struct {
	Partitioned  bool   `json:"partitioned"`
	ActiveSlot   int    `json:"active_slot"`
	TargetSlot   int    `json:"target_slot"`
	TBYBPending  bool   `json:"tbyb_pending"`
	SlotSize     int    `json:"slot_size"`
	ProductID    int    `json:"product_id"`
	OTAState     string `json:"ota_state"`
	WrittenPages int    `json:"written_pages"`
	TotalPages   int    `json:"total_pages"`
	ExtCaps      int    `json:"ext_caps"`
}

// SnapshotResult holds the combined result of a single-connection snapshot.
type SnapshotResult struct {
	Ping         PingResult
	Status       *StatusResult
	Config       map[string]float64
	ConfigErr    error
	FirmwareInfo *FirmwareInfoResult
	FirmwareErr  error
}

type requestEnvelope struct {
	ID     uint64 `json:"id"`
	Method string `json:"method"`
	Params any    `json:"params"`
}

type responseEnvelope struct {
	ID     json.RawMessage `json:"id"`
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Error  *RPCError       `json:"error"`
}

// Client connects to wp5d's read-only NDJSON Unix socket.
type Client struct {
	socketPath string
	timeout    time.Duration
	seq        atomic.Uint64
}

// NewClient constructs a Client for socketPath with the given default RPC timeout.
func NewClient(socketPath string, timeout time.Duration) *Client {
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	return &Client{
		socketPath: socketPath,
		timeout:    timeout,
	}
}

// Session represents a single AF_UNIX connection supporting multiple sequential RPC calls.
type Session struct {
	conn       net.Conn
	reader     *bufio.Reader
	seq        *atomic.Uint64
	maxResp    int
	stopCancel func() bool
}

// Open dials wp5d's Unix socket with a deadline derived from ctx and the client timeout.
func (c *Client) Open(ctx context.Context) (*Session, error) {
	deadline := time.Now().Add(c.timeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}

	dialTimeout := time.Until(deadline)
	if dialTimeout <= 0 {
		return nil, &ClientError{Kind: ErrTimeout, Err: context.DeadlineExceeded}
	}

	dialer := &net.Dialer{Timeout: dialTimeout}
	conn, err := dialer.DialContext(ctx, "unix", c.socketPath)
	if err != nil {
		kind := ErrConnect
		if isTimeoutErr(err) {
			kind = ErrTimeout
		}
		return nil, &ClientError{Kind: kind, Err: err}
	}

	if err := conn.SetDeadline(deadline); err != nil {
		_ = conn.Close()
		return nil, &ClientError{Kind: ErrConnect, Err: err}
	}

	stopCancel := context.AfterFunc(ctx, func() {
		_ = conn.SetDeadline(time.Now())
	})

	return &Session{
		conn:       conn,
		reader:     bufio.NewReaderSize(conn, 16*1024),
		seq:        &c.seq,
		maxResp:    MaxResponseBytes,
		stopCancel: stopCancel,
	}, nil
}

// Close closes the underlying Unix socket connection.
func (s *Session) Close() error {
	if s == nil {
		return nil
	}
	if s.stopCancel != nil {
		s.stopCancel()
	}
	if s.conn == nil {
		return nil
	}
	return s.conn.Close()
}

// Ping invokes daemon.ping.
func (s *Session) Ping() (PingResult, error) {
	var res PingResult
	if err := s.call("daemon.ping", struct{}{}, &res); err != nil {
		return PingResult{}, err
	}
	return res, nil
}

// Status invokes status.get with {"fresh": fresh}.
func (s *Session) Status(fresh bool) (StatusResult, error) {
	var res StatusResult
	params := struct {
		Fresh bool `json:"fresh"`
	}{Fresh: fresh}
	if err := s.call("status.get", params, &res); err != nil {
		return StatusResult{}, err
	}
	return res, nil
}

// ConfigAll invokes config.get with {} and returns all readable config keys.
func (s *Session) ConfigAll() (map[string]float64, error) {
	var res map[string]float64
	if err := s.call("config.get", struct{}{}, &res); err != nil {
		return nil, err
	}
	if res == nil {
		res = make(map[string]float64)
	}
	return res, nil
}

// FirmwareInfo invokes the read-only firmware.info RPC.
func (s *Session) FirmwareInfo() (FirmwareInfoResult, error) {
	var res FirmwareInfoResult
	if err := s.call("firmware.info", struct{}{}, &res); err != nil {
		return FirmwareInfoResult{}, err
	}
	return res, nil
}

type logPayloadResult struct {
	Bytes         int    `json:"bytes"`
	ContentBase64 string `json:"content_base64"`
}

// LogLive invokes the read-only log.live RPC and returns the decoded log text.
func (s *Session) LogLive() (string, error) {
	var res logPayloadResult
	if err := s.call("log.live", struct{}{}, &res); err != nil {
		return "", err
	}
	decoded, err := base64.StdEncoding.DecodeString(res.ContentBase64)
	if err != nil {
		return "", &ClientError{Kind: ErrDecode, Method: "log.live", Err: fmt.Errorf("invalid base64 payload: %w", err)}
	}
	return string(decoded), nil
}

// LogTail invokes the read-only log.tail RPC for the last kb KiB and returns the decoded log text.
func (s *Session) LogTail(kb int) (string, error) {
	var res logPayloadResult
	params := struct {
		KB int `json:"kb"`
	}{KB: kb}
	if err := s.call("log.tail", params, &res); err != nil {
		return "", err
	}
	decoded, err := base64.StdEncoding.DecodeString(res.ContentBase64)
	if err != nil {
		return "", &ClientError{Kind: ErrDecode, Method: "log.tail", Err: fmt.Errorf("invalid base64 payload: %w", err)}
	}
	return string(decoded), nil
}

func (s *Session) call(method string, params any, out any) error {
	id := s.seq.Add(1)
	req := requestEnvelope{
		ID:     id,
		Method: method,
		Params: params,
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return &ClientError{Kind: ErrDecode, Method: method, Err: err}
	}
	payload = append(payload, '\n')

	if _, err := s.conn.Write(payload); err != nil {
		kind := ErrConnect
		if isTimeoutErr(err) {
			kind = ErrTimeout
		}
		return &ClientError{Kind: kind, Method: method, Err: err}
	}

	line, err := readBoundedLine(s.reader, s.maxResp)
	if err != nil {
		kind := ErrDecode
		if isTimeoutErr(err) {
			kind = ErrTimeout
		} else if errors.Is(err, io.EOF) {
			kind = ErrConnect
		}
		return &ClientError{Kind: kind, Method: method, Err: err}
	}

	var env responseEnvelope
	if err := json.Unmarshal(line, &env); err != nil {
		return &ClientError{Kind: ErrDecode, Method: method, Err: fmt.Errorf("invalid response envelope: %w", err)}
	}
	if !env.OK {
		rpcErr := env.Error
		if rpcErr == nil {
			rpcErr = &RPCError{Code: "UNKNOWN", Message: "wp5d returned ok=false without error object"}
		}
		return &ClientError{Kind: ErrRPC, Method: method, Err: rpcErr}
	}
	if out != nil {
		if len(env.Result) == 0 {
			return &ClientError{Kind: ErrDecode, Method: method, Err: fmt.Errorf("missing result object")}
		}
		if err := json.Unmarshal(env.Result, out); err != nil {
			return &ClientError{Kind: ErrDecode, Method: method, Err: fmt.Errorf("invalid result payload: %w", err)}
		}
	}
	return nil
}

func readBoundedLine(r *bufio.Reader, maxBytes int) ([]byte, error) {
	var buf []byte
	for {
		frag, err := r.ReadSlice('\n')
		if len(buf)+len(frag) > maxBytes {
			return nil, fmt.Errorf("response line exceeds maximum size of %d bytes", maxBytes)
		}
		buf = append(buf, frag...)
		if err == nil {
			return buf, nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) {
			if len(buf) > 0 {
				return nil, fmt.Errorf("unexpected EOF before newline: %w", err)
			}
			return nil, io.EOF
		}
		return nil, err
	}
}

func isTimeoutErr(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// Ping opens a connection, calls daemon.ping, and closes the connection.
func (c *Client) Ping(ctx context.Context) (PingResult, error) {
	sess, err := c.Open(ctx)
	if err != nil {
		return PingResult{}, err
	}
	defer func() { _ = sess.Close() }()
	return sess.Ping()
}

// Status opens a connection, calls status.get, and closes the connection.
func (c *Client) Status(ctx context.Context, fresh bool) (StatusResult, error) {
	sess, err := c.Open(ctx)
	if err != nil {
		return StatusResult{}, err
	}
	defer func() { _ = sess.Close() }()
	return sess.Status(fresh)
}

// ConfigAll opens a connection, calls config.get, and closes the connection.
func (c *Client) ConfigAll(ctx context.Context) (map[string]float64, error) {
	sess, err := c.Open(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = sess.Close() }()
	return sess.ConfigAll()
}

// FirmwareInfo opens a connection, calls firmware.info, and closes the connection.
func (c *Client) FirmwareInfo(ctx context.Context) (FirmwareInfoResult, error) {
	sess, err := c.Open(ctx)
	if err != nil {
		return FirmwareInfoResult{}, err
	}
	defer func() { _ = sess.Close() }()
	return sess.FirmwareInfo()
}

// LogLive opens a connection, calls log.live, and closes the connection.
func (c *Client) LogLive(ctx context.Context) (string, error) {
	sess, err := c.Open(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = sess.Close() }()
	return sess.LogLive()
}

// LogTail opens a connection, calls log.tail with the requested KiB count, and closes the connection.
func (c *Client) LogTail(ctx context.Context, kb int) (string, error) {
	sess, err := c.Open(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = sess.Close() }()
	return sess.LogTail(kb)
}

// Snapshot executes daemon.ping, status.get (when connected), optional config.get,
// and optional firmware.info over a single AF_UNIX connection. Non-fatal config.get
// and firmware.info failures are returned in ConfigErr and FirmwareErr respectively.
func (c *Client) Snapshot(ctx context.Context, fresh bool, includeConfig bool, includeFirmware bool) (SnapshotResult, error) {
	sess, err := c.Open(ctx)
	if err != nil {
		return SnapshotResult{}, err
	}
	defer func() { _ = sess.Close() }()

	ping, err := sess.Ping()
	if err != nil {
		return SnapshotResult{}, err
	}
	snap := SnapshotResult{Ping: ping}
	if !ping.Connected {
		return snap, nil
	}

	status, err := sess.Status(fresh)
	if err != nil {
		return SnapshotResult{}, err
	}
	snap.Status = &status

	if includeConfig {
		cfg, err := sess.ConfigAll()
		if err != nil {
			snap.ConfigErr = err
		} else {
			snap.Config = cfg
		}
	}

	if includeFirmware {
		fw, err := sess.FirmwareInfo()
		if err != nil {
			snap.FirmwareErr = err
		} else {
			snap.FirmwareInfo = &fw
		}
	}
	return snap, nil
}

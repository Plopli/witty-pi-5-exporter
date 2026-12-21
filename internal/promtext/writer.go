package promtext

import (
	"bytes"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// ContentType is the Prometheus text exposition content type.
const ContentType = "text/plain; version=0.0.4; charset=utf-8"

// MetricType represents a Prometheus metric type.
type MetricType string

const (
	Gauge   MetricType = "gauge"
	Counter MetricType = "counter"
)

// Label represents a single Prometheus label key/value pair.
type Label struct {
	Name  string
	Value string
}

// Writer formats metrics in Prometheus text exposition format 0.0.4.
// It guarantees # HELP and # TYPE are emitted at most once per metric family.
type Writer struct {
	buf      bytes.Buffer
	families map[string]MetricType
}

// NewWriter creates a new empty Writer.
func NewWriter() *Writer {
	return &Writer{
		families: make(map[string]MetricType),
	}
}

// Declare emits # HELP and # TYPE for a metric family if not already declared.
// Re-declaring an existing family with a different type returns an error.
func (w *Writer) Declare(name string, typ MetricType, help string) error {
	if !isValidMetricName(name) {
		return fmt.Errorf("invalid metric name %q", name)
	}
	if typ != Gauge && typ != Counter {
		return fmt.Errorf("unsupported metric type %q for %s", typ, name)
	}
	if prev, ok := w.families[name]; ok {
		if prev != typ {
			return fmt.Errorf("metric %q already declared as %s, cannot redeclare as %s", name, prev, typ)
		}
		return nil
	}
	w.families[name] = typ
	w.buf.WriteString("# HELP ")
	w.buf.WriteString(name)
	w.buf.WriteByte(' ')
	w.buf.WriteString(escapeHelp(help))
	w.buf.WriteByte('\n')
	w.buf.WriteString("# TYPE ")
	w.buf.WriteString(name)
	w.buf.WriteByte(' ')
	w.buf.WriteString(string(typ))
	w.buf.WriteByte('\n')
	return nil
}

// WriteSample declares (if needed) and writes a single finite metric sample.
func (w *Writer) WriteSample(name string, typ MetricType, help string, value float64, labels ...Label) error {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return fmt.Errorf("metric %q has non-finite value %v", name, value)
	}
	if err := w.Declare(name, typ, help); err != nil {
		return err
	}
	if value == 0 {
		value = 0 // normalize -0 to +0
	}

	w.buf.WriteString(name)
	if len(labels) > 0 {
		w.buf.WriteByte('{')
		for i, lbl := range labels {
			if !isValidLabelName(lbl.Name) {
				return fmt.Errorf("invalid label name %q on metric %q", lbl.Name, name)
			}
			if i > 0 {
				w.buf.WriteByte(',')
			}
			w.buf.WriteString(lbl.Name)
			w.buf.WriteString(`="`)
			w.buf.WriteString(escapeLabelValue(lbl.Value))
			w.buf.WriteByte('"')
		}
		w.buf.WriteByte('}')
	}
	w.buf.WriteByte(' ')
	w.buf.WriteString(strconv.FormatFloat(value, 'g', -1, 64))
	w.buf.WriteByte('\n')
	return nil
}

// WriteGauge writes a gauge metric sample.
func (w *Writer) WriteGauge(name, help string, value float64, labels ...Label) error {
	return w.WriteSample(name, Gauge, help, value, labels...)
}

// WriteCounter writes a counter metric sample.
func (w *Writer) WriteCounter(name, help string, value float64, labels ...Label) error {
	return w.WriteSample(name, Counter, help, value, labels...)
}

// Bytes returns a copy of the formatted exposition payload.
func (w *Writer) Bytes() []byte {
	out := make([]byte, w.buf.Len())
	copy(out, w.buf.Bytes())
	return out
}

// String returns the formatted exposition payload as a string.
func (w *Writer) String() string {
	return w.buf.String()
}

func escapeHelp(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

func escapeLabelValue(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

func isValidMetricName(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isLetter := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		if i == 0 {
			if !isLetter && c != '_' && c != ':' {
				return false
			}
		} else {
			if !isLetter && !isDigit && c != '_' && c != ':' {
				return false
			}
		}
	}
	return true
}

func isValidLabelName(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isLetter := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		if i == 0 {
			if !isLetter && c != '_' {
				return false
			}
		} else {
			if !isLetter && !isDigit && c != '_' {
				return false
			}
		}
	}
	return true
}

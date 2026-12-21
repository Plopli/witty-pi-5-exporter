package promtext

import (
	"math"
	"strings"
	"testing"
)

func TestWriterDeduplicatesHeadersAndEscapesLabels(t *testing.T) {
	w := NewWriter()
	if err := w.WriteGauge("wp5_voltage_volts", "Measured voltage\\line\ntwo", 5.104, Label{Name: "rail", Value: "vusb"}); err != nil {
		t.Fatalf("WriteGauge vusb: %v", err)
	}
	if err := w.WriteGauge("wp5_voltage_volts", "Measured voltage\\line\ntwo", 0.0, Label{Name: "rail", Value: "a\"b\\c\nd"}); err != nil {
		t.Fatalf("WriteGauge escaped: %v", err)
	}
	negZero := math.Copysign(0, -1)
	if err := w.WriteCounter("wp5_errors_total", "Errors", negZero, Label{Name: "reason", Value: "rpc"}); err != nil {
		t.Fatalf("WriteCounter: %v", err)
	}

	out := w.String()
	if got := strings.Count(out, "# HELP wp5_voltage_volts "); got != 1 {
		t.Fatalf("HELP count = %d, want 1\n%s", got, out)
	}
	if got := strings.Count(out, "# TYPE wp5_voltage_volts gauge"); got != 1 {
		t.Fatalf("TYPE count = %d, want 1\n%s", got, out)
	}
	if !strings.Contains(out, `# HELP wp5_voltage_volts Measured voltage\\line\ntwo`) {
		t.Fatalf("help not escaped properly:\n%s", out)
	}
	if !strings.Contains(out, `wp5_voltage_volts{rail="a\"b\\c\nd"} 0`) {
		t.Fatalf("label value not escaped properly:\n%s", out)
	}
	if strings.Contains(out, "-0") {
		t.Fatalf("expected -0 normalized to 0:\n%s", out)
	}
}

func TestWriterRejectsInvalidInputs(t *testing.T) {
	w := NewWriter()
	if err := w.WriteGauge("bad-name", "h", 1); err == nil {
		t.Fatal("expected error for invalid metric name")
	}
	if err := w.WriteGauge("valid_name", "h", 1, Label{Name: "bad-label", Value: "x"}); err == nil {
		t.Fatal("expected error for invalid label name")
	}
	if err := w.WriteGauge("valid_name", "h", 1, Label{Name: "9num", Value: "x"}); err == nil {
		t.Fatal("expected error for numeric-leading label name")
	}
	if err := w.WriteGauge("nan_metric", "h", math.NaN()); err == nil {
		t.Fatal("expected error for NaN")
	}
	if err := w.WriteGauge("inf_metric", "h", math.Inf(1)); err == nil {
		t.Fatal("expected error for +Inf")
	}
	if err := w.WriteGauge("neg_inf_metric", "h", math.Inf(-1)); err == nil {
		t.Fatal("expected error for -Inf")
	}
	if err := w.WriteGauge("type_conflict", "h", 1); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if err := w.WriteCounter("type_conflict", "h", 1); err == nil {
		t.Fatal("expected error for redeclaring gauge as counter")
	}
}

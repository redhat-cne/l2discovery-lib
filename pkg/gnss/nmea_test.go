package gnss

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestHasValidFix(t *testing.T) {
	tests := []struct {
		name   string
		output string
		want   bool
	}{
		{
			name:   "valid fix",
			output: "$GNRMC,194844.00,A,3553.86724,N,07852.73886,W,0.000,,111126,,,A,V*0B\r\n",
			want:   true,
		},
		{
			name:   "binary prefix before sentence on same line",
			output: "\xb5\x62\x01\x07junk$GNRMC,194844.00,A,3553.86724,N,07852.73886,W,0.000,,111126,,,A,V*0B\r\n",
			want:   true,
		},
		{
			name:   "valid fix on a later line",
			output: "\xb5\x62\x01\x07\x00\x00\n$GNRMC,194845.00,A,3553.86724,N,07852.73886,W,0.000,,111126,,,A,V*0A\n",
			want:   true,
		},
		{
			name:   "no fix",
			output: "$GNRMC,194844.00,V,,,,,,,111126,,,N,V*1C\r\n",
			want:   false,
		},
		{
			name:   "binary records only",
			output: "\xb5\x62\x01\x07\x00\x00\x0a\x00",
			want:   false,
		},
		{
			name:   "empty output",
			output: "",
			want:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := HasValidFix(tt.output); got != tt.want {
				t.Fatalf("HasValidFix() = %v, want %v", got, tt.want)
			}
		})
	}
}

func runGNRMCCommand(t *testing.T, data []byte) string {
	t.Helper()
	if _, err := exec.LookPath("timeout"); err != nil {
		t.Skip("timeout command not available")
	}
	dev := filepath.Join(t.TempDir(), "gnss0")
	if err := os.WriteFile(dev, data, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("sh", "-c", GNRMCSentenceCommand(dev)).Output() //nolint:gosec // dev is a fixture inside t.TempDir(), not untrusted input
	if err != nil {
		t.Fatalf("running GNSS command: %v", err)
	}
	return string(out)
}

func TestGNRMCSentenceCommandScansPastBinaryRecords(t *testing.T) {
	data := []byte{0xb5, 0x62, 0x01, 0x07, 0x00, 0x00, 0x0a, 0x00, 0xde, 0xad, 0xbe, 0xef, '\n'}
	data = append(data, []byte("$GNRMC,194844.00,A,3553.86724,N,07852.73886,W,0.000,,111126,,,A,V*0B\r\n")...)

	if out := runGNRMCCommand(t, data); !HasValidFix(out) {
		t.Fatalf("HasValidFix(%q) = false, want true when NMEA follows UBX binary records", out)
	}
}

func TestGNRMCSentenceCommandRejectsMissingFix(t *testing.T) {
	data := []byte("$GNRMC,194844.00,V,,,,,,,111126,,,N,V*1C\r\n")

	if out := runGNRMCCommand(t, data); HasValidFix(out) {
		t.Fatalf("HasValidFix(%q) = true, want false without a valid fix", out)
	}
}

func TestHasValidFixCommaInBinaryPrefix(t *testing.T) {
	// UBX junk with commas before the marker must not shift the status field.
	output := "\xb5\x62,\x01,\x02$GNRMC,194844.00,V,,,,,,,111126,,,N,V*1C\r\n"
	if HasValidFix(output) {
		t.Fatalf("HasValidFix() = true, want false when the GNRMC status field is V despite comma-bearing prefix")
	}
	output = "\xb5\x62,\x01,\x02$GNRMC,194844.00,A,3553.86724,N,07852.73886,W,0.000,,111126,,,A,V*0B\r\n"
	if !HasValidFix(output) {
		t.Fatalf("HasValidFix() = false, want true when a valid GNRMC follows a comma-bearing prefix")
	}
}

func TestHasValidFixLaterSentenceQualifies(t *testing.T) {
	output := "$GNRMC,194843.00,V,,,,,,,111126,,,N,V*1D\r\n$GNRMC,194844.00,A,3553.86724,N,07852.73886,W,0.000,,111126,,,A,V*0B\r\n"
	if !HasValidFix(output) {
		t.Fatalf("HasValidFix() = false, want true when a later sentence has a valid fix")
	}
}

func TestWaitForValidFixReturnsBeforeWriterCloses(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()
	done := make(chan bool, 1)
	go func() {
		_, _ = w.WriteString("\xb5\x62\x01\x07\x00\x00\x0a\x00\n")
		_, _ = w.WriteString("$GNRMC,194844.00,A,3553.86724,N,07852.73886,W,0.000,,111126,,,A,V*0B\r\n")
		done <- true
	}()
	if !waitForValidFix(r, 2*time.Second) {
		t.Fatalf("WaitForValidFix() = false, want true while the writer is still open")
	}
	<-done
}

func TestWaitForValidFixSplitAfterStatusField(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()
	go func() {
		// First chunk ends right after the status field: not a match yet.
		_, _ = w.WriteString("$GNRMC,194844.00,A")
		time.Sleep(100 * time.Millisecond)
		_, _ = w.WriteString(",3553.86724,N,07852.73886,W,0.000,,111126,,,A,V*0B\r\n")
	}()
	if !waitForValidFix(r, 2*time.Second) {
		t.Fatalf("WaitForValidFix() = false, want true once the status field is delimited")
	}
}

func TestWaitForValidFixSplitInsideStatusField(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()
	go func() {
		// Chunk boundary inside the status field must not accept "A" early.
		_, _ = w.WriteString("$GNRMC,194844.00,A")
		time.Sleep(100 * time.Millisecond)
		_, _ = w.WriteString("X,3553.86724,N,07852.73886,W,0.000,,111126,,,A,V*0B\r\n")
	}()
	if waitForValidFix(r, 2*time.Second) {
		t.Fatalf("WaitForValidFix() = true, want false when the status field is AX")
	}
}

func TestHasValidFixControlByteBoundaries(t *testing.T) {
	tests := []struct {
		name   string
		output string
		want   bool
	}{
		{
			name:   "forged status beyond a control byte",
			output: "GNRMC,garbage\x00junk,A,rest\n",
			want:   false,
		},
		{
			name:   "forged status beyond DEL",
			output: "GNRMC,garbage\x7fjunk,A,rest\n",
			want:   false,
		},
		{
			name:   "delimited status alone matches",
			output: "$GNRMC,194844.00,A,",
			want:   true,
		},
		{
			name:   "valid candidate after a control byte on the same line",
			output: "GNRMC,194844.00,V,,,,,,,111126,,,N,V*1C\x00$GNRMC,194845.00,A,3553.86724,N,07852.73886,W,0.000,,111126,,,A,V*0A\n",
			want:   true,
		},
		{
			name:   "undelimited status at end of output",
			output: "$GNRMC,194844.00,A",
			want:   false,
		},
		{
			name:   "status field AX is not a valid fix",
			output: "$GNRMC,194844.00,AX,3553.86724,N\n",
			want:   false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := HasValidFix(tt.output); got != tt.want {
				t.Fatalf("HasValidFix() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestWaitForValidFixTimesOutOnSilentDevice(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()
	start := time.Now()
	if waitForValidFix(r, 200*time.Millisecond) {
		t.Fatalf("WaitForValidFix() = true, want false on a silent device")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("WaitForValidFix() took %s, want it bounded near the timeout", elapsed)
	}
}

func TestWaitForValidFixNoFixOnClosedDevice(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.WriteString("$GNRMC,194844.00,V,,,,,,,111126,,,N,V*1C\r\n")
	_ = w.Close()
	if waitForValidFix(r, 2*time.Second) {
		t.Fatalf("WaitForValidFix() = true, want false without a valid fix")
	}
}

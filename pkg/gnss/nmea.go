// Package gnss provides helpers to query the GNSS receiver exposed by a network
// device.
package gnss

import (
	"fmt"
	"os"
	"strings"
	"time"
)

// GNRMCSentenceCommand returns the shell command that reads a bounded window of
// the GNSS character device at devPath and extracts the first GNRMC sentence.
// Receivers can interleave UBX binary records with NMEA output, so the window is
// scanned instead of reading only the first line of the device.
func GNRMCSentenceCommand(devPath string) string {
	return fmt.Sprintf("export LC_ALL=C; timeout 3 cat %s 2>/dev/null | tr -d '\\r' | grep -a -o 'GNRMC,[^[:cntrl:]]*' | head -n 1", devPath)
}

// HasValidFix reports whether output contains a GNRMC sentence whose status
// field indicates a valid fix. A candidate starts at a "GNRMC," marker and
// ends at the next control byte (matching the C-locale grep this replaces,
// including DEL), so leading or embedded binary records cannot shift or forge
// the status field, and the status must be delimited by a following comma so a
// partial field is never accepted. This is a status scan only, not sentence or
// checksum validation, and any valid sentence in the output qualifies.
func HasValidFix(output string) bool {
	isCtrl := func(r rune) bool { return r < 0x20 || r == 0x7f }
	for _, raw := range strings.Split(output, "\n") {
		line := strings.TrimRight(raw, "\r")
		for {
			i := strings.Index(line, "GNRMC,")
			if i < 0 {
				break
			}
			cand := line[i:]
			if j := strings.IndexFunc(cand, isCtrl); j >= 0 {
				cand = cand[:j]
			}
			parts := strings.Split(cand, ",")
			if len(parts) > 3 && parts[2] == "A" {
				return true
			}
			line = line[i+len("GNRMC,"):]
		}
	}
	return false
}

// maxScanBytes caps how much of the device stream is buffered while waiting
// for a sentence; 3 s of any realistic GNSS receiver output fits far below it.
const maxScanBytes = 64 << 10

// readBufSize is the chunk size for incremental reads of the device stream.
const readBufSize = 512

// WaitForValidFix reports whether the GNSS character device at devPath emits a
// GNRMC sentence with a valid fix within timeout. The timeout bounds the scan
// itself, not the open or the close. The device is read in-process and closed
// on every return path; Linux GNSS devices are pollable, so the close also
// wakes a reader blocked waiting for data.
func WaitForValidFix(devPath string, timeout time.Duration) bool {
	f, err := os.Open(devPath) //nolint:gosec // devPath comes from sysfs device listings
	if err != nil {
		return false
	}
	return waitForValidFix(f, timeout)
}

func waitForValidFix(f *os.File, timeout time.Duration) bool {
	defer func() { _ = f.Close() }()
	valid := make(chan bool, 1)
	go func() {
		defer close(valid)
		var sb strings.Builder
		buf := make([]byte, readBufSize)
		for sb.Len() < maxScanBytes {
			n, err := f.Read(buf)
			if n > 0 {
				sb.Write(buf[:n])
				if HasValidFix(sb.String()) {
					valid <- true
					return
				}
			}
			if err != nil {
				break
			}
		}
		valid <- false
	}()
	select {
	case v := <-valid:
		return v
	case <-time.After(timeout):
		return false
	}
}

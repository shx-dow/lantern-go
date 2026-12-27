//go:build !windows && !linux

package bench

import (
	"testing"
	"time"
)

func TestParsePSTimeFractionalSeconds(t *testing.T) {
	cases := []struct {
		in   string
		want time.Duration
	}{
		{"0:00.00", 0},
		{"0:00.01", 10 * time.Millisecond},
		{"0:01.25", 1250 * time.Millisecond},
		{"1:02.34", time.Minute + 2*time.Second + 340*time.Millisecond},
		{"1:02:03.45", time.Hour + 2*time.Minute + 3*time.Second + 450*time.Millisecond},
		{"2-03:04:05.678", 2*24*time.Hour + 3*time.Hour + 4*time.Minute + 5*time.Second + 678*time.Millisecond},
		{"5:06", 5*time.Minute + 6*time.Second},
	}
	for _, tc := range cases {
		got, err := parsePSTime(tc.in)
		if err != nil {
			t.Errorf("parsePSTime(%q): %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("parsePSTime(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
	for _, in := range []string{"1:2.3.4", "1:02.", "1:02.1234567890", "bad"} {
		if _, err := parsePSTime(in); err == nil {
			t.Errorf("parsePSTime(%q) succeeded, want error", in)
		}
	}
}

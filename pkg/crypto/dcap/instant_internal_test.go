package dcap

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The rows of the timestamp table of the plan and further rows, checked with Instant.parse on Temurin JDK 21.
func TestParseInstantMillisTable(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want int64
	}{
		{"2026-10-14T04:33:08Z", 1791952388000},
		{"2026-10-14t04:33:08z", 1791952388000},
		{"2026-10-14t04:33:08Z", 1791952388000},
		{"2026-10-14T04:33:08z", 1791952388000},
		{"2026-10-14T04:33:08.5Z", 1791952388500},
		{"2026-10-14T04:33:08.Z", 1791952388000},
		{"2026-10-14T04:33:08.123999Z", 1791952388123},
		{"2026-10-14T04:33:08.123456789Z", 1791952388123},
		{"2026-10-14T04:33:08+01:00", 1791948788000},
		{"2026-10-14T04:33:08+01:00:30", 1791948758000},
		{"2026-10-14T04:33:08+18:00", 1791887588000},
		{"2026-10-14T04:33:08-18:00", 1792017188000},
		{"2026-10-14T04:33:08-00:00", 1791952388000},
		{"2026-10-14T24:00:00Z", 1792022400000},
		{"2026-10-14T24:00:00.000Z", 1792022400000},
		{"2026-10-14T23:59:60Z", 1792022399000},
		{"2026-10-14T23:59:60.5Z", 1792022399500},
		{"2026-10-14T23:59:60+05:00", 1792004399000},
		{"+12026-01-01T00:00:00Z", 317336745600000},
		{"0000-01-01T00:00:00Z", -62167219200000},
		{"-0001-01-01T00:00:00Z", -62198755200000},
		{"1969-12-31T23:59:59.9995Z", -1},
		{"1970-01-01T00:00:00Z", 0},
		{"2024-02-29T00:00:00Z", 1709164800000},
		{"2000-02-29T00:00:00Z", 951782400000},
	} {
		got, err := parseInstantMillis(tc.in)
		require.NoError(t, err, tc.in)
		assert.Equal(t, tc.want, got, tc.in)
	}
}

func TestParseInstantMillisErrors(t *testing.T) {
	for _, in := range []string{
		"",
		"2026-10-14T04:33:08.1234567890Z", // Ten fraction digits.
		"2026-10-14T04:33:08,5Z",          // Comma as the separator.
		"2026-10-14T04:33:08+0100",        // Accepted by JDK 27, not by JDK 21.
		"2026-10-14T04:33:08+01",          // Accepted by JDK 27, not by JDK 21.
		"2026-10-14T04:33:08+19:00",
		"2026-10-14T04:33:08+18:00:01",
		"2026-10-14T04:33:08+24:00",
		"2026-10-14T04:33:08+01:60",
		"2026-10-14T04:33:08+01:00:60",
		"2026-10-14T04:33:08+01:00:3",
		"2026-10-14T04:33:08+01:00:",
		"2026-10-14T04:33:08+1:00",
		"2026-10-14T04:33:08",
		"2026-10-14T04:33:08ZZ",
		"2026-10-14T04:33:08Z ",
		"2026-10-14T04:33:08UTC",
		"2026-10-14T24:00:01Z",
		"2026-10-14T24:00:00.000000001Z",
		"2026-10-14T24:01:00Z",
		"2026-10-14T22:59:60Z",
		"2026-10-14T23:58:60Z",
		"2026-10-14T23:60:00Z",
		"2026-10-14T25:00:00Z",
		"2026-10-14T04:33Z",
		"2026-10-14T4:33:08Z",
		"2026-10-14 04:33:08Z",
		" 2026-10-14T04:33:08Z",
		"2026-02-30T00:00:00Z",
		"2026-02-29T00:00:00Z",
		"1900-02-29T00:00:00Z",
		"2026-00-01T00:00:00Z",
		"2026-13-01T00:00:00Z",
		"2026-01-00T00:00:00Z",
		"2026-04-31T00:00:00Z",
		"2026-1X-01T00:00:00Z",
		"2026-10-1XT00:00:00Z",
		"2026-10-14T0X:33:08Z",
		"2026-10-14T04:3X:08Z",
		"2026-10-14T04:33:0XZ",
		"+2026-01-01T00:00:00Z", // '+' needs more than four digits.
		"12026-01-01T00:00:00Z", // More than four digits need '+'.
		"-0000-01-01T00:00:00Z", // Minus zero.
		"-000-01-01T00:00:00Z",
		"026-01-01T00:00:00Z",
		"+12345678901-01-01T00:00:00Z", // Eleven digits.
		"+300000000-01-01T00:00:00Z",   // Out of the int64 range of milliseconds.
		"-300000000-01-01T00:00:00Z",   // Out of the int64 range of milliseconds.
		"+1000000000-01-01T00:00:00Z",  // Beyond Instant.MAX.
		"2026-10-14T04:33:08.Zx",
		"2026-10-14T04:33:08.-1Z",
		"2026-10-14T04:33:08.\u0661Z", // Only ASCII digits.
		"\u0662026-10-14T04:33:08Z",
		"2026\u201010\u201014T04:33:08Z",
		"2026-10-14\u0422 04:33:08Z",
		"2026-10-14T04:33:08\u0396",
	} {
		_, err := parseInstantMillis(in)
		assert.Error(t, err, "%q", in)
	}
}

// The edges of the int64 range of milliseconds, where Java's Instant.toEpochMilli starts to throw; the dates are
// Instant.ofEpochMilli(Long.MAX_VALUE) and Instant.ofEpochMilli(Long.MIN_VALUE).
func TestParseInstantMillisRange(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want int64
	}{
		{"+292278994-08-17T07:12:55.807Z", math.MaxInt64},
		{"-292275055-05-16T16:47:04.192Z", math.MinInt64},
		{"-292275055-05-16T16:47:04.192999999Z", math.MinInt64},
	} {
		got, err := parseInstantMillis(tc.in)
		require.NoError(t, err, tc.in)
		assert.Equal(t, tc.want, got, tc.in)
	}
	for _, in := range []string{
		"+292278994-08-17T07:12:55.808Z",
		"-292275055-05-16T16:47:04.191999999Z",
		"+292278994-08-17T07:12:56Z",
	} {
		_, err := parseInstantMillis(in)
		assert.Error(t, err, in)
	}
}

func FuzzParseInstantMillis(f *testing.F) {
	for _, s := range []string{
		"2026-10-14T04:33:08Z", "2026-10-14T04:33:08.123456789+01:00:30", "+12026-01-01T24:00:00z",
		"-0001-12-31T23:59:60-18:00", "+292278994-08-17T07:12:55.807Z",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		got, err := parseInstantMillis(s)
		if err != nil {
			return
		}
		// Go accepts a subset of what Instant.parse accepts; where both accept, they agree.
		if want, pErr := time.Parse(time.RFC3339Nano, s); pErr == nil && want.UnixMilli() != got {
			t.Fatalf("%q: got %d, time.Parse gives %d", s, got, want.UnixMilli())
		}
	})
}

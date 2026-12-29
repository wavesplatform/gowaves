package dcap

import (
	"errors"
	"math/big"
)

// The parser below follows java.time.Instant.parse of JDK 21, the Java version of the Scala node's Docker image.
// Instant.parse uses DateTimeFormatter.ISO_INSTANT: case-insensitive, strict parsing of
// ISO_LOCAL_DATE 'T' HH ':' mm ':' ss [fraction] offset, with the offset parsed by appendOffsetId ("+HH:MM:ss").
// The rules are those of DateTimeFormatterBuilder.InstantPrinterParser, NumberPrinterParser, FractionPrinterParser
// and OffsetIdPrinterParser. Newer JDKs parse the offset leniently ("+HH"), so "+01" and "+0100" are accepted there
// but rejected here, as on JDK 21.

const (
	instantYearMinDigits  = 4  // ISO_LOCAL_DATE: appendValue(YEAR, 4, 10, SignStyle.EXCEEDS_PAD).
	instantYearMaxDigits  = 10 //
	instantMaxFraction    = 9  // appendFraction(NANO_OF_SECOND, 0, 9, true).
	instantMaxOffsetHours = 18 // ZoneOffset.ofTotalSeconds accepts at most +/-18:00.
	instantMaxSixty       = 59 // OffsetIdPrinterParser.parseDigits accepts two-digit values up to 59.

	hoursPerDay      = 24
	minutesPerHour   = 60
	secondsPerMinute = 60
	secondsPerHour   = minutesPerHour * secondsPerMinute
	secondsPerDay    = hoursPerDay * secondsPerHour
	monthsPerYear    = 12
	leapSecond       = 60
	nanosPerMilli    = 1_000_000
	millisPerSecond  = 1_000
	asciiCaseBit     = 0x20 // Set in the lower-case ASCII letters.
)

var errInvalidInstant = errors.New("invalid ISO-8601 instant")

type instantScanner struct {
	s   string
	pos int
}

func (sc *instantScanner) peek() byte {
	if sc.pos < len(sc.s) {
		return sc.s[sc.pos]
	}
	return 0
}

// digits reads consecutive ASCII digits, at most limit of them, and returns their value and count.
func (sc *instantScanner) digits(limit int) (int64, int) {
	var v int64
	n := 0
	for n < limit && sc.pos < len(sc.s) && sc.s[sc.pos] >= '0' && sc.s[sc.pos] <= '9' {
		v = v*decimalBase + int64(sc.s[sc.pos]-'0')
		sc.pos++
		n++
	}
	return v, n
}

// fixed2 reads exactly two digits, as appendValue(field, 2) does in strict mode.
func (sc *instantScanner) fixed2() (int, bool) {
	v, n := sc.digits(2)
	return int(v), n == 2
}

// literal consumes the byte c, matching letters without regard to case.
func (sc *instantScanner) literal(c byte) bool {
	b := sc.peek()
	if b == c || (isASCIILetter(c) && b|asciiCaseBit == c|asciiCaseBit) {
		sc.pos++
		return true
	}
	return false
}

func isASCIILetter(c byte) bool {
	return (c|asciiCaseBit) >= 'a' && (c|asciiCaseBit) <= 'z'
}

// year parses appendValue(YEAR, 4, 10, SignStyle.EXCEEDS_PAD) in strict mode: four digits without a sign, more than
// four digits only after '+', and a negative year has at least four digits and is not zero.
func (sc *instantScanner) year() (int64, bool) {
	sign := sc.peek()
	if sign == '+' || sign == '-' {
		sc.pos++
	}
	v, n := sc.digits(instantYearMaxDigits)
	if n < instantYearMinDigits {
		return 0, false
	}
	switch sign {
	case '+':
		return v, n > instantYearMinDigits
	case '-':
		return -v, v != 0
	default:
		return v, n == instantYearMinDigits
	}
}

// fraction parses an optional '.' followed by up to nine digits and returns nanoseconds.
func (sc *instantScanner) fraction() int64 {
	if sc.peek() != '.' {
		return 0
	}
	sc.pos++
	v, n := sc.digits(instantMaxFraction)
	for ; n < instantMaxFraction; n++ {
		v *= decimalBase
	}
	return v
}

// offsetPart parses OffsetIdPrinterParser.parseDigits: an optional colon, then two digits with a value up to 59.
// It consumes nothing if it fails.
func (sc *instantScanner) offsetPart(colon bool) (int64, bool) {
	start := sc.pos
	if colon && !sc.literal(':') {
		return 0, false
	}
	v, n := sc.digits(2)
	if n != 2 || v > instantMaxSixty {
		sc.pos = start
		return 0, false
	}
	return v, true
}

// offset parses appendOffsetId, the pattern "+HH:MM:ss" with "Z" for zero, and returns the offset in seconds.
func (sc *instantScanner) offset() (int64, bool) {
	if sc.literal('Z') {
		return 0, true
	}
	sign := sc.peek()
	if sign != '+' && sign != '-' {
		return 0, false
	}
	sc.pos++
	h, ok := sc.offsetPart(false)
	if !ok {
		return 0, false
	}
	m, ok := sc.offsetPart(true)
	if !ok {
		return 0, false
	}
	s, _ := sc.offsetPart(true) // Optional seconds.
	// OffsetIdPrinterParser also rejects hours above 23, which the ZoneOffset limit covers.
	total := h*secondsPerHour + m*secondsPerMinute + s
	if total > instantMaxOffsetHours*secondsPerHour {
		return 0, false
	}
	if sign == '-' {
		total = -total
	}
	return total, true
}

type instantFields struct {
	year                       int64
	month, day, hour, min, sec int
	nano, offset               int64
}

func (sc *instantScanner) fields() (instantFields, bool) {
	var f instantFields
	var ok bool
	if f.year, ok = sc.year(); !ok || !sc.literal('-') {
		return f, false
	}
	if f.month, ok = sc.fixed2(); !ok || !sc.literal('-') {
		return f, false
	}
	if f.day, ok = sc.fixed2(); !ok || !sc.literal('T') {
		return f, false
	}
	if f.hour, ok = sc.fixed2(); !ok || !sc.literal(':') {
		return f, false
	}
	if f.min, ok = sc.fixed2(); !ok || !sc.literal(':') {
		return f, false
	}
	if f.sec, ok = sc.fixed2(); !ok {
		return f, false
	}
	f.nano = sc.fraction()
	if f.offset, ok = sc.offset(); !ok {
		return f, false
	}
	return f, sc.pos == len(sc.s)
}

func isLeapYear(y int64) bool {
	return y%4 == 0 && (y%100 != 0 || y%400 == 0)
}

// daysInMonth returns the length of the month m, from 1 to 12, of the proleptic Gregorian year y.
func daysInMonth(y int64, m int) int {
	monthDays := [monthsPerYear]int{31, 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31}
	if m == 2 && isLeapYear(y) {
		return monthDays[m-1] + 1
	}
	return monthDays[m-1]
}

// daysFromCivil returns the number of days from 1970-01-01 to the given date of the proleptic Gregorian calendar.
func daysFromCivil(y int64, m, d int) int64 {
	const (
		daysPerEra  = 146097
		yearsPerEra = 400
		marchOffset = 3
		daysBefore  = 719468 // Days from 0000-03-01 to 1970-01-01.
	)
	if m <= 2 {
		y--
	}
	era := y / yearsPerEra
	if y < 0 && y%yearsPerEra != 0 {
		era--
	}
	yoe := y - era*yearsPerEra
	mp := int64((m + monthsPerYear - marchOffset) % monthsPerYear)
	doy := (153*mp+2)/5 + int64(d) - 1
	doe := yoe*365 + yoe/4 - yoe/100 + doy
	return era*daysPerEra + doe - daysBefore
}

// parseInstantMillis parses a timestamp as Java Instant.parse(s).toEpochMilli() does on JDK 21: the result is in
// milliseconds rounded down, and any value outside the int64 range of milliseconds is an error.
func parseInstantMillis(s string) (int64, error) {
	sc := &instantScanner{s: s}
	f, ok := sc.fields()
	if !ok {
		return 0, errInvalidInstant
	}
	days := int64(0)
	switch {
	case f.hour == hoursPerDay && f.min == 0 && f.sec == 0 && f.nano == 0:
		f.hour = 0
		days = 1
	case f.hour == hoursPerDay-1 && f.min == minutesPerHour-1 && f.sec == leapSecond:
		f.sec = leapSecond - 1
	}
	if f.month < 1 || f.month > monthsPerYear || f.day < 1 || f.day > daysInMonth(f.year, f.month) ||
		f.hour >= hoursPerDay || f.min >= minutesPerHour || f.sec >= secondsPerMinute {
		return 0, errInvalidInstant
	}
	// At most ten year digits keep the seconds far inside the int64 range.
	secs := (daysFromCivil(f.year, f.month, f.day)+days)*secondsPerDay +
		int64(f.hour)*secondsPerHour + int64(f.min)*secondsPerMinute + int64(f.sec) - f.offset
	millis := new(big.Int).Mul(big.NewInt(secs), big.NewInt(millisPerSecond))
	millis.Add(millis, big.NewInt(f.nano/nanosPerMilli))
	if !millis.IsInt64() {
		return 0, errInvalidInstant
	}
	return millis.Int64(), nil
}

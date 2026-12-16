package dcap

import "time"

// The checks of BouncyCastle 1.87 ASN1TimeFormat that ASN1UTCTime.createPrimitive and
// ASN1GeneralizedTime.createPrimitive apply when they parse a time, with none of its override properties set.

const (
	utcTimeMonthOffset         = 2
	generalizedTimeMonthOffset = 4
	timeDateHourLength         = 10 // YYMMDDHHMM for UTCTime, YYYYMMDDHH for GeneralizedTime.
	maxMinuteOrSecond          = 59
	maxZoneHours               = 14
)

// isBCValidUTCTime is ASN1TimeFormat.isValidUTCTime: YYMMDDHHMM, optional seconds, then Z or (+|-)HHMM.
func isBCValidUTCTime(c []byte) bool {
	const (
		minutesZ        = 11 // YYMMDDHHMMZ
		secondsZ        = 13 // YYMMDDHHMMSSZ
		minutesOffset   = 15 // YYMMDDHHMM+HHMM
		secondsOffset   = 17 // YYMMDDHHMMSS+HHMM
		secondsPosition = 10
		minutePosition  = 8
	)
	n := len(c)
	if n != minutesZ && n != secondsZ && n != minutesOffset && n != secondsOffset {
		return false
	}
	if !isTimeDigits(c, 0, timeDateHourLength) || !validMonthDayHour(c, utcTimeMonthOffset) ||
		twoDigit(c, minutePosition) > maxMinuteOrSecond {
		return false
	}
	switch n {
	case minutesZ:
		return c[secondsPosition] == 'Z'
	case secondsZ:
		return validSeconds(c, secondsPosition) && c[secondsZ-1] == 'Z'
	case minutesOffset:
		return isZoneOffsetHHMM(c, secondsPosition)
	default:
		return validSeconds(c, secondsPosition) && isZoneOffsetHHMM(c, secondsZ-1)
	}
}

// isBCValidGeneralizedTime is ASN1TimeFormat.isValidGeneralizedTime: YYYYMMDDHH, optional minutes, optional
// seconds after minutes, an optional fraction, then nothing, Z, (+|-)HHMM or (+|-)HH.
func isBCValidGeneralizedTime(c []byte) bool {
	n := len(c)
	if n < timeDateHourLength || !isTimeDigits(c, 0, timeDateHourLength) ||
		!validMonthDayHour(c, generalizedTimeMonthOffset) {
		return false
	}
	i, ok := generalizedMinutesSeconds(c, timeDateHourLength)
	if !ok {
		return false
	}
	if i < n && (c[i] == '.' || c[i] == ',') {
		i++
		frac := i
		for i < n && isTimeDigit(c[i]) {
			i++
		}
		if i == frac {
			return false
		}
	}
	if i == n {
		return true
	}
	if c[i] == 'Z' {
		return i+1 == n
	}
	return isZoneOffsetHHMM(c, i) || isZoneOffsetHH(c, i)
}

// generalizedMinutesSeconds reads the optional minutes and, after them, the optional seconds of a
// GeneralizedTime and returns the position after them.
func generalizedMinutesSeconds(c []byte, i int) (int, bool) {
	for range 2 {
		if !twoDigitsAt(c, i) {
			break
		}
		if twoDigit(c, i) > maxMinuteOrSecond {
			return 0, false
		}
		i += 2
	}
	return i, true
}

// validMonthDayHour checks the month, day and hour from the month offset 2 (UTCTime) or 4 (GeneralizedTime).
// The digits have been checked.
func validMonthDayHour(c []byte, monthOffset int) bool {
	const (
		maxMonth   = 12
		maxHour    = 23
		dayOffset  = 2
		hourOffset = 4
	)
	month, day := twoDigit(c, monthOffset), twoDigit(c, monthOffset+dayOffset)
	hour := twoDigit(c, monthOffset+hourOffset)
	if month < 1 || month > maxMonth || day < 1 || hour > maxHour {
		return false
	}
	return day <= timeDaysInMonth(month, timeYear(c, monthOffset))
}

// timeYear reads the year, a two-digit one through the window of RFC 5280: 50 to 99 are 19xx, 0 to 49 are 20xx.
func timeYear(c []byte, monthOffset int) int {
	const (
		windowStart = 50
		century     = 100
		before      = 1900
		after       = 2000
	)
	if monthOffset == utcTimeMonthOffset {
		y := twoDigit(c, 0)
		if y >= windowStart {
			return before + y
		}
		return after + y
	}
	return twoDigit(c, 0)*century + twoDigit(c, 2)
}

// timeDaysInMonth is the length of the month in the proleptic Gregorian calendar, as ASN1TimeFormat counts it.
func timeDaysInMonth(month, year int) int {
	return time.Date(year, time.Month(month)+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

func validSeconds(c []byte, off int) bool {
	return twoDigitsAt(c, off) && twoDigit(c, off) <= maxMinuteOrSecond
}

// isZoneOffsetHH is (+|-)HH as exactly the rest of the content.
func isZoneOffsetHH(c []byte, off int) bool {
	const size = 3 // (+|-)HH
	if off+size != len(c) || (c[off] != '+' && c[off] != '-') || !twoDigitsAt(c, off+1) {
		return false
	}
	return twoDigit(c, off+1) <= maxZoneHours
}

// isZoneOffsetHHMM is (+|-)HHMM as exactly the rest of the content.
func isZoneOffsetHHMM(c []byte, off int) bool {
	const (
		size          = 5 // (+|-)HHMM
		minutesOffset = 3
	)
	if off+size != len(c) || (c[off] != '+' && c[off] != '-') || !isTimeDigits(c, off+1, size-1) {
		return false
	}
	return twoDigit(c, off+1) <= maxZoneHours && twoDigit(c, off+minutesOffset) <= maxMinuteOrSecond
}

func twoDigitsAt(c []byte, off int) bool {
	return off+2 <= len(c) && isTimeDigit(c[off]) && isTimeDigit(c[off+1])
}

func isTimeDigits(c []byte, off, count int) bool {
	if off+count > len(c) {
		return false
	}
	for _, b := range c[off : off+count] {
		if !isTimeDigit(b) {
			return false
		}
	}
	return true
}

func isTimeDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

// twoDigit reads two digits that the caller has checked.
func twoDigit(c []byte, off int) int {
	const base = 10
	return int(c[off]-'0')*base + int(c[off+1]-'0')
}

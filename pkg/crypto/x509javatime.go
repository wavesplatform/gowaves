package crypto

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"golang.org/x/crypto/cryptobyte"
	cryptobyteasn1 "golang.org/x/crypto/cryptobyte/asn1"
)

const (
	javaUTCTimeMinLength         = 11 // YYMMDDhhmmZ.
	javaUTCTimeMaxLength         = 17 // YYMMDDhhmmss+hhmm.
	javaGeneralizedTimeMinLength = 13 // YYYYMMDDhhmmZ.
	javaTimeOffsetLength         = 5  // +hhmm or -hhmm.
	javaUTCTimeCenturyPivot      = 50 // A two-digit year below it is in the 2000s, otherwise in the 1900s.
	javaMaxMonth                 = 12
	javaMaxDay                   = 31
	hoursPerDay                  = 24
	minutesPerHour               = 60
	secondsPerMinute             = 60
	millisecondDigits            = 3
	generalizedYearDigits        = 4
	utcYearDigits                = 2
	fieldDigits                  = 2 // Month, day, hours, minutes, seconds and the parts of an offset.
	utcTime2000s                 = 2000
	utcTime1900s                 = 1900
	decimalBase                  = 10
)

// canonicalUTCTimeLayout and canonicalGeneralizedTimeLayout are the time forms of RFC 5280, which Go's parsers
// read as Java does.
const (
	canonicalUTCTimeLayout         = "060102150405Z"
	canonicalGeneralizedTimeLayout = "20060102150405Z"
)

// placeholderTime is a GeneralizedTime element that Go's parsers accept. It replaces a time that Go's parsers
// read differently from Java in a parse copy; the result then gets the time as Java reads it.
func placeholderTime() []byte {
	return []byte{byte(cryptobyteasn1.GeneralizedTime), 0x0f,
		'2', '0', '0', '0', '0', '1', '0', '1', '0', '0', '0', '0', '0', '0', 'Z'}
}

var errJavaTime = errors.New("invalid time")

// javaTimeReader reads the content of a time element as Java's DerValue.getTimeInternal does.
type javaTimeReader struct {
	b   []byte
	pos int
	err error
}

func (r *javaTimeReader) remaining() int { return len(r.b) - r.pos }

// peek returns the next byte or 0 if there is none; Java's reads never pass the end of the content.
func (r *javaTimeReader) peek() byte {
	if r.pos >= len(r.b) {
		return 0
	}
	return r.b[r.pos]
}

func (r *javaTimeReader) next() byte {
	c := r.peek()
	r.pos++
	return c
}

// digit reads one decimal digit as Java's DerValue.toDigit does.
func (r *javaTimeReader) digit() int {
	c := r.next()
	if c < '0' || c > '9' {
		r.err = errJavaTime
		return 0
	}
	return int(c - '0')
}

// number reads a decimal number of n digits.
func (r *javaTimeReader) number(n int) int {
	v := 0
	for range n {
		v = decimalBase*v + r.digit()
	}
	return v
}

// fraction reads the fractional seconds of a GeneralizedTime after the separator and returns the milliseconds.
// Every digit is checked, and only the first three are kept.
func (r *javaTimeReader) fraction() int {
	if r.remaining() == 0 {
		r.err = errJavaTime // Empty fractional part.
		return 0
	}
	millis, precision := 0, 0
	scale := []int{100, 10, 1}
	for c := r.peek(); c != 'Z' && c != '+' && c != '-'; c = r.peek() {
		d := r.digit()
		if r.err != nil {
			return 0
		}
		if precision < millisecondDigits {
			millis += scale[precision] * d
		}
		precision++
		if r.remaining() == 0 {
			r.err = errJavaTime // Invalid fractional part.
			return 0
		}
	}
	if precision == 0 {
		r.err = errJavaTime // Empty fractional part.
	}
	return millis
}

// offset reads the time zone designator, "Z" or "+hhmm" or "-hhmm", which has to end the content, and returns
// the offset to add to the local time to get UTC.
func (r *javaTimeReader) offset() time.Duration {
	n := r.remaining()
	if n != 1 && n != javaTimeOffsetLength {
		r.err = errJavaTime
		return 0
	}
	sign := r.next()
	switch sign {
	case '+', '-':
		if n != javaTimeOffsetLength {
			r.err = errJavaTime
			return 0
		}
		hours, minutes := r.number(fieldDigits), r.number(fieldDigits)
		if hours >= hoursPerDay || minutes >= minutesPerHour {
			r.err = errJavaTime
			return 0
		}
		d := time.Duration(hours)*time.Hour + time.Duration(minutes)*time.Minute
		if sign == '+' {
			return -d
		}
		return d
	case 'Z':
		if n != 1 {
			r.err = errJavaTime
		}
		return 0
	default:
		r.err = errJavaTime // Garbage offset.
		return 0
	}
}

// year reads the year: four digits in a GeneralizedTime, two in a UTCTime, below 50 in the 2000s, otherwise in
// the 1900s.
func (r *javaTimeReader) year(generalized bool) int {
	if generalized {
		return r.number(generalizedYearDigits)
	}
	year := r.number(utcYearDigits)
	if year < javaUTCTimeCenturyPivot {
		return year + utcTime2000s
	}
	return year + utcTime1900s
}

// seconds reads the seconds, which Java reads if more than two characters are left, and in a GeneralizedTime the
// fractional seconds after them, and returns the seconds and the milliseconds.
func (r *javaTimeReader) seconds(generalized bool) (int, int) {
	if r.err != nil || r.remaining() <= fieldDigits {
		return 0, 0
	}
	second := r.number(fieldDigits)
	if r.err != nil || !generalized || (r.peek() != '.' && r.peek() != ',') {
		return second, 0
	}
	r.pos++
	return second, r.fraction()
}

// checkJavaTimeLength checks the length of the content of a time element as Java's DerValue.getUTCTime and
// getGeneralizedTime do.
func checkJavaTimeLength(tag cryptobyteasn1.Tag, n int) error {
	if tag == cryptobyteasn1.UTCTime {
		if n < javaUTCTimeMinLength || n > javaUTCTimeMaxLength {
			return errors.New("UTCTime length error")
		}
		return nil
	}
	if tag == cryptobyteasn1.GeneralizedTime {
		if n < javaGeneralizedTimeMinLength {
			return errors.New("GeneralizedTime length error")
		}
		return nil
	}
	return errors.New("not a time")
}

// parseJavaTime reads the content of a UTCTime or GeneralizedTime element as Java's DerValue.getUTCTime and
// getGeneralizedTime do (JDK 21), which Java's certificate and CRL parsers use for the validity, thisUpdate,
// nextUpdate and revocation dates. Java differs from Go's parsers in several ways: the seconds may be left out
// (also in a GeneralizedTime), a GeneralizedTime may have fractional seconds of any length after '.' or ','
// (the milliseconds are kept), the day is only checked to be at most 31 and rolls over into the next month,
// an offset of +0000 or -0000 is accepted, and an offset of 24 hours or more, or of 60 minutes or more, is
// rejected. A time without seconds that ends with an offset is rejected, since Java reads the sign of the
// offset as a digit of the seconds.
func parseJavaTime(tag cryptobyteasn1.Tag, content []byte) (time.Time, error) {
	if err := checkJavaTimeLength(tag, len(content)); err != nil {
		return time.Time{}, err
	}
	generalized := tag == cryptobyteasn1.GeneralizedTime
	r := javaTimeReader{b: content}
	year := r.year(generalized)
	month, day := r.number(fieldDigits), r.number(fieldDigits)
	hour, minute := r.number(fieldDigits), r.number(fieldDigits)
	second, millis := r.seconds(generalized)
	if r.err != nil {
		return time.Time{}, r.err
	}
	if month == 0 || day == 0 || month > javaMaxMonth || day > javaMaxDay ||
		hour >= hoursPerDay || minute >= minutesPerHour || second >= secondsPerMinute {
		return time.Time{}, errJavaTime
	}
	// time.Date rolls an invalid day over into the next month, as Java's Gregorian calendar does.
	t := time.Date(year, time.Month(month), day, hour, minute, second, millis*int(time.Millisecond), time.UTC)
	offset := r.offset()
	if r.err != nil {
		return time.Time{}, r.err
	}
	return t.Add(offset), nil
}

// javaTime is a date as Java reads it.
type javaTime struct {
	t         time.Time
	canonical bool // The date is in the form of RFC 5280, which Go's parsers read as Java does.
}

// readJavaTimeElement reads a UTCTime or GeneralizedTime element in DER and its date as Java reads it. It
// returns false if the input does not start with a time element in DER, which Go's parsers reject as well, and
// an error if Java rejects the date.
func readJavaTimeElement(s *cryptobyte.String) (javaTime, bool, error) {
	var content cryptobyte.String
	var tag cryptobyteasn1.Tag
	if !s.PeekASN1Tag(cryptobyteasn1.UTCTime) && !s.PeekASN1Tag(cryptobyteasn1.GeneralizedTime) ||
		!s.ReadAnyASN1(&content, &tag) {
		return javaTime{}, false, nil
	}
	t, err := parseJavaTime(tag, content)
	if err != nil {
		return javaTime{}, true, err
	}
	layout := canonicalGeneralizedTimeLayout
	if tag == cryptobyteasn1.UTCTime {
		layout = canonicalUTCTimeLayout
	}
	return javaTime{t: t, canonical: t.Format(layout) == string(content)}, true, nil
}

// readJavaDate reads a date as readJavaTimeElement does, and fails if the input does not start with a date.
func readJavaDate(s *cryptobyte.String) (javaTime, error) {
	t, ok, err := readJavaTimeElement(s)
	if err != nil {
		return javaTime{}, err
	}
	if !ok {
		return javaTime{}, errJavaTime
	}
	return t, nil
}

// javaValidity is the validity of a certificate as Java's CertificateValidity reads it.
type javaValidity struct {
	notBefore, notAfter time.Time
	canonical           bool // Both dates are in the form of RFC 5280, which Go's parser reads as Java does.
}

// readJavaValidity reads the validity element of a certificate in DER as Java's CertificateValidity does:
// exactly two dates, each a UTCTime or a GeneralizedTime read by parseJavaTime. Go's parser ignores anything
// after the second date.
func readJavaValidity(element []byte) (javaValidity, error) {
	input := cryptobyte.String(element)
	var seq cryptobyte.String
	if !input.ReadASN1(&seq, cryptobyteasn1.SEQUENCE) || !input.Empty() {
		return javaValidity{}, errors.New("invalid validity")
	}
	notBefore, err := readJavaDate(&seq)
	if err != nil {
		return javaValidity{}, fmt.Errorf("invalid validity: notBefore: %w", err)
	}
	notAfter, err := readJavaDate(&seq)
	if err != nil {
		return javaValidity{}, fmt.Errorf("invalid validity: notAfter: %w", err)
	}
	if !seq.Empty() {
		return javaValidity{}, errors.New("invalid validity: more than two dates")
	}
	return javaValidity{
		notBefore: notBefore.t,
		notAfter:  notAfter.t,
		canonical: notBefore.canonical && notAfter.canonical,
	}, nil
}

// placeholderValidity is a validity element that Go's parser accepts, for a parse copy.
func placeholderValidity() []byte {
	const validityLength = 0x22 // Two placeholder times.
	return slices.Concat([]byte{byte(cryptobyteasn1.SEQUENCE), validityLength}, placeholderTime(), placeholderTime())
}

// javaCRLTimes are the dates of a CRL as Java's X509CRLImpl and X509CRLEntryImpl read them.
type javaCRLTimes struct {
	thisUpdate      time.Time
	nextUpdate      time.Time   // Zero if the CRL has no nextUpdate.
	revocationTimes []time.Time // The revocation dates of the entries, in order.
	// parseCopy is a copy of the CRL with every date that is not in the form of RFC 5280 replaced by a
	// placeholder, and the issuer name replaced by a placeholder name if Go's parser rejects it (see
	// parseCopyName), or nil if nothing is replaced.
	parseCopy []byte
	// raw, rawTBS, rawIssuer and rawEntries are the original encodings of the CRL, of its signed part, of its
	// issuer name and of its entries.
	raw, rawTBS, rawIssuer []byte
	rawEntries             [][]byte
}

// errCRLWalk reports that a CRL is not walked to its end as Go's parser walks it, which Go's parser then
// rejects.
var errCRLWalk = errors.New("malformed CRL")

// readJavaCRLTimes reads the dates of a CRL in DER as Java does (see parseJavaTime), and replaces the issuer
// name in the parse copy if Go's parser rejects it. The CRL is walked as Go's
// parser walks it; if the walk fails, Go's parser rejects the CRL as well, and the result is empty, without a
// parse copy and without an error.
func readJavaCRLTimes(der []byte) (javaCRLTimes, error) {
	input := cryptobyte.String(der)
	var raw, crl, rawTBS, tbs cryptobyte.String
	if !input.ReadASN1Element(&raw, cryptobyteasn1.SEQUENCE) {
		return javaCRLTimes{}, nil
	}
	crl = raw
	if !crl.ReadASN1(&crl, cryptobyteasn1.SEQUENCE) || !crl.ReadASN1Element(&rawTBS, cryptobyteasn1.SEQUENCE) {
		return javaCRLTimes{}, nil
	}
	tbs = rawTBS
	if !tbs.ReadASN1(&tbs, cryptobyteasn1.SEQUENCE) {
		return javaCRLTimes{}, nil
	}
	r := javaCRLTimes{raw: raw, rawTBS: rawTBS}
	w, err := r.readTBS(&tbs)
	if errors.Is(err, errCRLWalk) {
		return javaCRLTimes{}, nil
	}
	if err != nil {
		return javaCRLTimes{}, err
	}
	if !w.changed {
		return r, nil
	}
	w.out = append(w.out, tbs...) // The CRL extensions and anything after them, which Go's parser rejects.
	var b cryptobyte.Builder
	b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
		b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
			b.AddBytes(w.out)
		})
		b.AddBytes(crl) // The signature algorithm, the signature and anything after them.
	})
	b.AddBytes(input) // Data after the CRL, which is rejected later.
	if r.parseCopy, err = b.Bytes(); err != nil {
		return javaCRLTimes{}, fmt.Errorf("invalid CRL: %w", err)
	}
	return r, nil
}

// readTBS reads the dates of the content of the signed part of a CRL up to the CRL extensions, and returns the
// content of the parse copy up to there.
func (r *javaCRLTimes) readTBS(tbs *cryptobyte.String) (crlCopyWriter, error) {
	fields := *tbs
	if !tbs.SkipOptionalASN1(cryptobyteasn1.INTEGER) || // Version.
		!tbs.SkipASN1(cryptobyteasn1.SEQUENCE) { // Signature algorithm.
		return crlCopyWriter{}, errCRLWalk
	}
	w := crlCopyWriter{out: slices.Clone(fields[:len(fields)-len(*tbs)])}
	var issuer cryptobyte.String
	if !tbs.ReadASN1Element(&issuer, cryptobyteasn1.SEQUENCE) {
		return crlCopyWriter{}, errCRLWalk
	}
	r.rawIssuer = issuer
	issuerField, replaced := parseCopyName(issuer)
	w.out = append(w.out, issuerField...)
	w.changed = replaced
	var err error
	if r.thisUpdate, err = w.time(tbs); err != nil {
		return crlCopyWriter{}, wrapCRLTimeError("thisUpdate", err)
	}
	if tbs.PeekASN1Tag(cryptobyteasn1.UTCTime) || tbs.PeekASN1Tag(cryptobyteasn1.GeneralizedTime) {
		if r.nextUpdate, err = w.time(tbs); err != nil {
			return crlCopyWriter{}, wrapCRLTimeError("nextUpdate", err)
		}
	}
	if !tbs.PeekASN1Tag(cryptobyteasn1.SEQUENCE) {
		return w, nil
	}
	var revoked cryptobyte.String
	if !tbs.ReadASN1(&revoked, cryptobyteasn1.SEQUENCE) {
		return crlCopyWriter{}, errCRLWalk
	}
	var entries crlCopyWriter
	for !revoked.Empty() {
		if eErr := r.readEntry(&revoked, &entries); eErr != nil {
			return crlCopyWriter{}, eErr
		}
	}
	if aErr := w.addSequence(&entries); aErr != nil {
		return crlCopyWriter{}, fmt.Errorf("invalid CRL: %w", aErr)
	}
	return w, nil
}

// readEntry reads the revocation date of the next CRL entry and adds the entry to the parse copy.
func (r *javaCRLTimes) readEntry(revoked *cryptobyte.String, entries *crlCopyWriter) error {
	var rawEntry, entry cryptobyte.String
	if !revoked.ReadASN1Element(&rawEntry, cryptobyteasn1.SEQUENCE) {
		return errCRLWalk
	}
	entry = rawEntry
	if !entry.ReadASN1(&entry, cryptobyteasn1.SEQUENCE) {
		return errCRLWalk
	}
	serial := entry
	if !entry.SkipASN1(cryptobyteasn1.INTEGER) {
		return errCRLWalk
	}
	e := crlCopyWriter{out: slices.Clone(serial[:len(serial)-len(entry)])}
	t, err := e.time(&entry)
	if err != nil {
		return wrapCRLTimeError("revocation date", err)
	}
	e.out = append(e.out, entry...) // The entry extensions.
	r.revocationTimes = append(r.revocationTimes, t)
	r.rawEntries = append(r.rawEntries, rawEntry)
	if aErr := entries.addSequence(&e); aErr != nil {
		return fmt.Errorf("invalid CRL: %w", aErr)
	}
	return nil
}

// wrapCRLTimeError returns errCRLWalk unchanged and wraps the error of a date that Java rejects.
func wrapCRLTimeError(field string, err error) error {
	if errors.Is(err, errCRLWalk) {
		return err
	}
	return fmt.Errorf("invalid %s: %w", field, err)
}

// crlCopyWriter builds the content of a SEQUENCE of a CRL parse copy, with the dates that are not in the form of
// RFC 5280 replaced by a placeholder.
type crlCopyWriter struct {
	out     []byte
	changed bool // A date has been replaced.
}

// time reads a date as Java does and adds it, or a placeholder if Go's parser may read it differently. It returns
// errCRLWalk if the input does not start with a date, and an error if Java rejects the date.
func (w *crlCopyWriter) time(s *cryptobyte.String) (time.Time, error) {
	element := *s
	t, ok, err := readJavaTimeElement(s)
	if err != nil {
		return time.Time{}, err
	}
	if !ok {
		return time.Time{}, errCRLWalk
	}
	if t.canonical {
		w.out = append(w.out, element[:len(element)-len(*s)]...)
	} else {
		w.out = append(w.out, placeholderTime()...)
		w.changed = true
	}
	return t.t, nil
}

// addSequence adds the content of another writer as a SEQUENCE.
func (w *crlCopyWriter) addSequence(inner *crlCopyWriter) error {
	var b cryptobyte.Builder
	b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) { b.AddBytes(inner.out) })
	encoded, err := b.Bytes()
	if err != nil {
		return err
	}
	w.out = append(w.out, encoded...)
	w.changed = w.changed || inner.changed
	return nil
}

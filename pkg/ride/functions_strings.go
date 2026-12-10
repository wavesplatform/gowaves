package ride

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/ccoveille/go-safecast/v2"
	"github.com/pkg/errors"

	"github.com/wavesplatform/gowaves/pkg/proto"
)

const maxMessageLength = 32 * 1024

func stringArg(args []rideType) (string, error) {
	if len(args) != 1 {
		return "", errors.Errorf("%d is invalid number of arguments, expected 1", len(args))
	}
	if args[0] == nil {
		return "", errors.Errorf("argument 1 is empty")
	}
	s, ok := args[0].(rideString)
	if !ok {
		return "", errors.Errorf("argument 1 is not of type 'String' but '%s'", args[0].instanceOf())
	}
	return string(s), nil
}

func stringAndIntArgs(args []rideType) (string, int, error) {
	if len(args) != 2 {
		return "", 0, errors.Errorf("%d is invalid number of arguments, expected 2", len(args))
	}
	if args[0] == nil {
		return "", 0, errors.Errorf("argument 1 is empty")
	}
	if args[1] == nil {
		return "", 0, errors.Errorf("argument 2 is empty")
	}
	s, ok := args[0].(rideString)
	if !ok {
		return "", 0, errors.Errorf("argument 1 is not of type 'String' but '%s'", args[0].instanceOf())
	}
	i, ok := args[1].(rideInt)
	if !ok {
		return "", 0, errors.Errorf("argument 2 is not of type 'Int' but '%s'", args[1].instanceOf())
	}
	return string(s), int(i), nil
}

func twoStringsAndIntArgs(args []rideType) (string, string, int, error) {
	if len(args) != 3 {
		return "", "", 0, errors.Errorf("invalid number of arguments %d, expected 3", len(args))
	}
	if args[0] == nil {
		return "", "", 0, errors.Errorf("argument 1 is empty")
	}
	if args[1] == nil {
		return "", "", 0, errors.Errorf("argument 2 is empty")
	}
	if args[2] == nil {
		return "", "", 0, errors.Errorf("argument 3 is empty")
	}
	s1, ok := args[0].(rideString)
	if !ok {
		return "", "", 0, errors.Errorf("unexpected type of argument 1 '%s'", args[0].instanceOf())
	}
	s2, ok := args[1].(rideString)
	if !ok {
		return "", "", 0, errors.Errorf("unexpected type of argument 2 '%s'", args[1].instanceOf())
	}
	i, ok := args[2].(rideInt)
	if !ok {
		return "", "", 0, errors.Errorf("unexpected type of argument 3 '%s'", args[2].instanceOf())
	}
	return string(s1), string(s2), int(i), nil
}

func twoStringsArgs(args []rideType) (string, string, error) {
	if len(args) != 2 {
		return "", "", errors.Errorf("%d is invalid number of arguments, expected 2", len(args))
	}
	if args[0] == nil {
		return "", "", errors.Errorf("argument 1 is empty")
	}
	if args[1] == nil {
		return "", "", errors.Errorf("argument 2 is empty")
	}
	s1, ok := args[0].(rideString)
	if !ok {
		return "", "", errors.Errorf("unexpected type of argument 1 '%s'", args[0].instanceOf())
	}
	s2, ok := args[1].(rideString)
	if !ok {
		return "", "", errors.Errorf("unexpected type of argument 2 '%s'", args[1].instanceOf())
	}
	return string(s1), string(s2), nil
}

func threeStringsArgs(args []rideType) (string, string, string, error) {
	const numArgs = 3
	if len(args) != numArgs {
		return "", "", "", errors.Errorf("%d is invalid number of arguments, expected %d", len(args), numArgs)
	}
	if args[0] == nil {
		return "", "", "", errors.Errorf("argument 1 is empty")
	}
	if args[1] == nil {
		return "", "", "", errors.Errorf("argument 2 is empty")
	}
	if args[2] == nil {
		return "", "", "", errors.Errorf("argument 3 is empty")
	}
	s1, ok := args[0].(rideString)
	if !ok {
		return "", "", "", errors.Errorf("unexpected type of argument 1 '%s'", args[0].instanceOf())
	}
	s2, ok := args[1].(rideString)
	if !ok {
		return "", "", "", errors.Errorf("unexpected type of argument 2 '%s'", args[1].instanceOf())
	}
	s3, ok := args[2].(rideString)
	if !ok {
		return "", "", "", errors.Errorf("unexpected type of argument 3 '%s'", args[2].instanceOf())
	}
	return string(s1), string(s2), string(s3), nil
}

func concatStrings(_ environment, args ...rideType) (rideType, error) {
	s1, s2, err := twoStringsArgs(args)
	if err != nil {
		return nil, errors.Wrap(err, "concatStrings")
	}
	// Scala sumString limits the result to DataEntryValueMax (Short.MaxValue) UTF-8 bytes.
	l := len(s1) + len(s2)
	if l > proto.MaxDataEntryValueSize {
		return nil, errors.Errorf("concatStrings: length of result (%d) is greater than allowed (%d)",
			l, proto.MaxDataEntryValueSize)
	}
	out := s1 + s2
	return rideString(out), nil
}

func checkStringNumberLimit(checkLimits bool, n int, fName, rideFName string) error {
	return checkTakeDropNumberLimit("String", proto.MaxDataEntryValueSize, checkLimits, n, fName, rideFName)
}

func takeStringGeneric(checkLimits bool, env environment, args ...rideType) (rideType, error) {
	s, n, err := stringAndIntArgs(args)
	if err != nil {
		return nil, errors.Wrap(err, "takeString")
	}
	if lErr := checkStringNumberLimit(checkLimits, n, "takeString", "take"); lErr != nil {
		return nil, errors.Wrap(lErr, "takeString")
	}
	return env.takeString(s, n), nil
}

func takeString(env environment, args ...rideType) (rideType, error) {
	return takeStringGeneric(false, env, args...)
}

func takeStringV6(env environment, args ...rideType) (rideType, error) {
	return takeStringGeneric(true, env, args...)
}

func dropStringGeneric(checkLimits bool, args ...rideType) (rideType, error) {
	s, n, err := stringAndIntArgs(args)
	if err != nil {
		return nil, errors.Wrap(err, "dropString")
	}
	if lErr := checkStringNumberLimit(checkLimits, n, "dropString", "drop"); lErr != nil {
		return nil, errors.Wrap(lErr, "dropString")
	}
	return dropRideString(s, n), nil
}

func dropString(_ environment, args ...rideType) (rideType, error) {
	return dropStringGeneric(false, args...)
}

func dropStringV6(_ environment, args ...rideType) (rideType, error) {
	return dropStringGeneric(true, args...)
}

func sizeString(_ environment, args ...rideType) (rideType, error) {
	s, err := stringArg(args)
	if err != nil {
		return nil, errors.Wrap(err, "sizeString")
	}
	return rideInt(utf8.RuneCountInString(string(s))), nil
}

func indexOfSubstring(_ environment, args ...rideType) (rideType, error) {
	s1, s2, err := twoStringsArgs(args)
	if err != nil {
		return nil, errors.Wrap(err, "indexOfSubstring")
	}
	i := runesIndex(s1, s2)
	if i == -1 {
		return rideUnit{}, nil
	}
	return rideInt(i), nil
}

func indexOfSubstringWithOffset(_ environment, args ...rideType) (rideType, error) {
	s1, s2, n, err := twoStringsAndIntArgs(args)
	if err != nil {
		return nil, errors.Wrap(err, "lastIndexOfSubstringWithOffset")
	}
	if n < 0 || n > utf8.RuneCountInString(s1) {
		return rideUnit{}, nil
	}
	i := runesIndex(runesDrop(s1, n), s2)
	if i == -1 {
		return rideUnit{}, nil
	}
	return rideInt(i + n), nil
}

func stringToBytes(_ environment, args ...rideType) (rideType, error) {
	s, err := stringArg(args)
	if err != nil {
		return nil, errors.Wrap(err, "stringToBytes")
	}
	return rideByteVector(s), nil
}

func dropRightStringGeneric(checkLimits bool, args ...rideType) (rideType, error) {
	s, n, err := stringAndIntArgs(args)
	if err != nil {
		return nil, errors.Wrap(err, "dropRightString")
	}
	if lErr := checkStringNumberLimit(checkLimits, n, "dropRightString", "dropRight"); lErr != nil {
		return nil, errors.Wrap(lErr, "dropRightString")
	}
	return takeRideString(s, utf8.RuneCountInString(s)-n), nil
}

func dropRightString(_ environment, args ...rideType) (rideType, error) {
	return dropRightStringGeneric(false, args...)
}

func dropRightStringV6(_ environment, args ...rideType) (rideType, error) {
	return dropRightStringGeneric(true, args...)
}

func takeRightStringGeneric(checkLimits bool, args ...rideType) (rideType, error) {
	s, n, err := stringAndIntArgs(args)
	if err != nil {
		return nil, errors.Wrap(err, "takeRightString")
	}
	if lErr := checkStringNumberLimit(checkLimits, n, "takeRightString", "takeRight"); lErr != nil {
		return nil, errors.Wrap(lErr, "takeRightString")
	}
	return dropRideString(s, utf8.RuneCountInString(s)-n), nil
}

func takeRightString(_ environment, args ...rideType) (rideType, error) {
	return takeRightStringGeneric(false, args...)
}

func takeRightStringV6(_ environment, args ...rideType) (rideType, error) {
	return takeRightStringGeneric(true, args...)
}

func split(s, sep string, stringLengthLimit, resultListSizeLimit int) (rideList, error) {
	if sl := len(s); sl > stringLengthLimit {
		return nil, errors.Errorf("string length %d exceeds string length limit %d", sl, stringLengthLimit)
	}
	if sep == "" { // Splitting into UTF-8 sequences, delegate to strings.Split.
		res := strings.Split(s, sep)
		rl := len(res)
		if rl > resultListSizeLimit {
			return nil, errors.Errorf("list size %d exceeds list size limit %d", rl, resultListSizeLimit)
		}
		r := make(rideList, rl)
		for i, s := range res {
			r[i] = rideString(s)
		}
		return r, nil
	}
	// Same result as strings.Split, but without the intermediate slice of strings.
	rl := strings.Count(s, sep) + 1
	if rl > resultListSizeLimit {
		return nil, errors.Errorf("list size %d exceeds list size limit %d", rl, resultListSizeLimit)
	}
	r := make(rideList, rl)
	for i := range rl - 1 {
		before, after, _ := strings.Cut(s, sep)
		r[i] = rideString(before)
		s = after
	}
	r[rl-1] = rideString(s)
	return r, nil
}

func splitString(_ environment, args ...rideType) (rideType, error) {
	s1, s2, err := twoStringsArgs(args)
	if err != nil {
		return nil, errors.Wrap(err, "splitString")
	}
	r, err := split(s1, s2, maxMessageLength, maxListSize)
	if err != nil {
		return nil, errors.Wrap(err, "splitString")
	}
	return r, nil
}

func splitStringV6(_ environment, args ...rideType) (rideType, error) {
	s1, s2, err := twoStringsArgs(args)
	if err != nil {
		return nil, errors.Wrap(err, "splitStringV6")
	}
	r, err := split(s1, s2, 500, 20)
	if err != nil {
		return nil, errors.Wrap(err, "splitStringV6")
	}
	return r, nil
}

func splitString4C(_ environment, args ...rideType) (rideType, error) {
	s1, s2, err := twoStringsArgs(args)
	if err != nil {
		return nil, errors.Wrap(err, "splitString4C")
	}
	r, err := split(s1, s2, 6000, 100)
	if err != nil {
		return nil, errors.Wrap(err, "splitString4C")
	}
	return r, nil
}

func splitString51C(_ environment, args ...rideType) (rideType, error) {
	s1, s2, err := twoStringsArgs(args)
	if err != nil {
		return nil, errors.Wrap(err, "splitString51C")
	}
	r, err := split(s1, s2, maxMessageLength, maxListSize)
	if err != nil {
		return nil, errors.Wrap(err, "splitString51C")
	}
	return r, nil
}

func parseInt(_ environment, args ...rideType) (rideType, error) {
	s, err := stringArg(args)
	if err != nil {
		return nil, errors.Wrap(err, "parseInt")
	}
	ns, err := normalizeDigits(string(s))
	if err != nil {
		return rideUnit{}, nil //nolint:nilerr // Suppress invalid digits string error, return unit instead.
	}
	i, err := strconv.ParseInt(ns, 10, 64)
	if err != nil {
		return rideUnit{}, nil //nolint:nilerr // Suppress conversion error, return unit instead.
	}
	return rideInt(i), nil
}

func parseIntValue(env environment, args ...rideType) (rideType, error) {
	maybeInt, err := parseInt(env, args...)
	if err != nil {
		return nil, errors.Wrap(err, "parseIntValue")
	}
	return extractValue(maybeInt)
}

func digitValueInRange(r rune, lo, hi, stride uint32) (byte, bool) {
	v, err := safecast.Convert[uint32](r)
	if err != nil {
		return 0, false
	}
	if v < lo || v > hi {
		return 0, false
	}
	if (v-lo)%stride != 0 {
		return 0, false
	}
	return byte((v - lo) / stride % base10), true
}

func digitValue(r rune) (byte, bool) {
	for _, rt := range unicode.Digit.R16 {
		if v, ok := digitValueInRange(r, uint32(rt.Lo), uint32(rt.Hi), uint32(rt.Stride)); ok {
			return v, true
		}
	}
	for _, rt := range unicode.Digit.R32 {
		if v, ok := digitValueInRange(r, rt.Lo, rt.Hi, rt.Stride); ok {
			return v, true
		}
	}
	return 0, false
}

// isMathematicalStyledDigit returns true for Mathematical Alphanumeric Symbols like 𝟎-𝟗, 𝟘-𝟡, 𝟢-𝟫, 𝟬-𝟵, 𝟶-𝟿.
func isMathematicalStyledDigit(r rune) bool {
	return '\U0001D7CE' <= r && r <= '\U0001D7FF'
}

// isASCIIDecimal reports whether s consists only of ASCII digits with an optional leading sign.
// Such strings are returned by normalizeDigits unchanged.
func isASCIIDecimal(s string) bool {
	for i := range len(s) {
		c := s[i]
		if ('0' <= c && c <= '9') || (i == 0 && (c == '+' || c == '-')) {
			continue
		}
		return false
	}
	return true
}

func normalizeDigits(s string) (string, error) {
	if isASCIIDecimal(s) {
		return s, nil
	}
	var b strings.Builder
	for i, r := range s {
		switch {
		case r == '+' || r == '-':
			// Sign is allowed only at the beginning.
			if i != 0 {
				return "", fmt.Errorf("unexpected sign %q", r)
			}
			b.WriteRune(r)
		case '0' <= r && r <= '9':
			b.WriteRune(r)
		case unicode.IsDigit(r):
			// Go's `unicode.IsDigit` reports more Unicode characters as digits than Java's implementation.
			// Based on tests, mathematically styled digits are not treated as digits in the Scala node,
			// so we filter them out here to preserve compatibility.
			//
			// This behavior may change in future versions of either platform, so compatibility should
			// be rechecked when updating Go or Scala versions.
			if isMathematicalStyledDigit(r) {
				return "", fmt.Errorf("unsupported styled digit %q", r)
			}
			v, ok := digitValue(r)
			if !ok {
				return "", fmt.Errorf("unsupported digit %q", r)
			}
			b.WriteByte('0' + v)
		default:
			return "", fmt.Errorf("invalid character %q", r)
		}
	}
	return b.String(), nil
}

func lastIndexOfSubstring(_ environment, args ...rideType) (rideType, error) {
	s1, s2, err := twoStringsArgs(args)
	if err != nil {
		return nil, errors.Wrap(err, "lastIndexOfSubstring")
	}
	i := strings.LastIndex(s1, s2)
	if i == -1 {
		return rideUnit{}, nil
	}
	return rideInt(i), nil
}

func lastIndexOfSubstringWithOffset(_ environment, args ...rideType) (rideType, error) {
	s1, s2, n, err := twoStringsAndIntArgs(args)
	if err != nil {
		return nil, errors.Wrap(err, "lastIndexOfSubstringWithOffset")
	}
	if n < 0 {
		return rideUnit{}, nil
	}
	i := strings.LastIndex(s1, s2)
	for i > n {
		i = strings.LastIndex(s1[:i], s2)
	}
	if i == -1 {
		return rideUnit{}, nil
	}
	return rideInt(i), nil
}

func looseStringList(list []rideType) ([]string, int, error) {
	parts := make([]string, len(list))
	pl := 0
	for i, item := range list {
		var str string
		switch ti := item.(type) {
		case rideString:
			str = string(ti)
		case rideByteVector:
			str = ti.scalaString()
		default:
			str = ti.String()
		}
		parts[i] = str
		pl += len(str)
	}
	return parts, pl, nil
}

func mkString(list []rideType, sep string, listSizeLimit, resultLengthLimit int, checkList func([]rideType) ([]string, int, error)) (string, error) {
	ll := len(list)
	if ll > listSizeLimit {
		return "", errors.Errorf("list size %d exceeds size limit %d", ll, listSizeLimit)
	}
	parts, pl, err := checkList(list)
	if err != nil {
		return "", err
	}
	if lErr := checkMkStringLength(len(parts), pl, sep, resultLengthLimit); lErr != nil {
		return "", lErr
	}
	return strings.Join(parts, sep), nil
}

// checkMkStringLength checks the length of the string joined from partsCount parts of total length partsLength
// with separator sep. As in Scala, the separator is measured in UTF-16 code units for the resultLengthLimit check,
// and the joined string must also fit proto.MaxDataEntryValueSize bytes, the limit of Ride strings.
func checkMkStringLength(partsCount, partsLength int, sep string, resultLengthLimit int) error {
	expectedLength := partsLength
	resultSize := partsLength
	if partsCount > 1 {
		expectedLength += (partsCount - 1) * utf16Length(sep)
		resultSize += (partsCount - 1) * len(sep)
	}
	if expectedLength > resultLengthLimit {
		return errors.Errorf("result length %d exceeds maximum allowed %d", expectedLength, resultLengthLimit)
	}
	if resultSize > proto.MaxDataEntryValueSize {
		return errors.Errorf("result size %d bytes exceeds maximum allowed %d", resultSize, proto.MaxDataEntryValueSize)
	}
	return nil
}

// utf16Length returns the length of the string in UTF-16 code units, the same as Java's String.length().
func utf16Length(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}

// mkStringStrict is the equivalent of mkString that accepts only lists of strings and joins the strings directly
// from the list without building the intermediate slice of strings.
func mkStringStrict(list []rideType, sep string, listSizeLimit, resultLengthLimit int) (string, error) {
	ll := len(list)
	if ll > listSizeLimit {
		return "", errors.Errorf("list size %d exceeds size limit %d", ll, listSizeLimit)
	}
	pl := 0
	for _, item := range list {
		rs, ok := item.(rideString)
		if !ok {
			return "", errors.Errorf("unexpected list item type '%s'", item.instanceOf())
		}
		pl += len(rs)
	}
	if err := checkMkStringLength(ll, pl, sep, resultLengthLimit); err != nil {
		return "", err
	}
	if ll == 0 {
		return "", nil
	}
	first, _ := list[0].(rideString) // All items were checked to be strings above.
	if ll == 1 {
		return string(first), nil
	}
	var b strings.Builder
	b.Grow(pl + (ll-1)*len(sep))
	b.WriteString(string(first))
	for _, item := range list[1:] {
		rs, _ := item.(rideString)
		b.WriteString(sep)
		b.WriteString(string(rs))
	}
	return b.String(), nil
}

const (
	makeStringV6ListSizeLimit      = 70
	makeStringV6ResultLengthLimit  = 500
	makeString2CListSizeLimit      = 100
	makeString2CResultLengthLimit  = 6000
	makeString11CListSizeLimit     = 1000
	makeString11CResultLengthLimit = 32767
)

func makeString(_ environment, args ...rideType) (rideType, error) {
	list, sep, err := listAndStringArgs(args)
	if err != nil {
		return nil, errors.Wrap(err, "makeString")
	}
	r, err := mkString(list, string(sep), maxListSize, makeString11CResultLengthLimit, looseStringList)
	if err != nil {
		return nil, errors.Wrap(err, "makeString")
	}
	return rideString(r), nil
}

func makeStringV6(_ environment, args ...rideType) (rideType, error) {
	list, sep, err := listAndStringArgs(args)
	if err != nil {
		return nil, errors.Wrap(err, "makeStringV6")
	}
	r, err := mkStringStrict(list, string(sep), makeStringV6ListSizeLimit, makeStringV6ResultLengthLimit)
	if err != nil {
		return nil, errors.Wrap(err, "makeStringV6")
	}
	return rideString(r), nil
}

func makeString2C(_ environment, args ...rideType) (rideType, error) {
	list, sep, err := listAndStringArgs(args)
	if err != nil {
		return nil, errors.Wrap(err, "makeString")
	}
	r, err := mkStringStrict(list, string(sep), makeString2CListSizeLimit, makeString2CResultLengthLimit)
	if err != nil {
		return nil, errors.Wrap(err, "makeString")
	}
	return rideString(r), nil
}

func makeString11C(_ environment, args ...rideType) (rideType, error) {
	list, sep, err := listAndStringArgs(args)
	if err != nil {
		return nil, errors.Wrap(err, "makeString")
	}
	r, err := mkStringStrict(list, string(sep), makeString11CListSizeLimit, makeString11CResultLengthLimit)
	if err != nil {
		return nil, errors.Wrap(err, "makeString")
	}
	return rideString(r), nil
}

func contains(_ environment, args ...rideType) (rideType, error) {
	s1, s2, err := twoStringsArgs(args)
	if err != nil {
		return nil, errors.Wrap(err, "contains")
	}
	return rideBoolean(strings.Contains(s1, s2)), nil
}

// replaceResultLength returns the length in bytes of the string of length sLen after count occurrences of
// a substring of length oLen are replaced with a string of length nLen.
// The second return value is false if the length doesn't fit into int.
func replaceResultLength(sLen, count, oLen, nLen int) (int, bool) {
	if nLen <= oLen {
		// Can't overflow: the replaced occurrences don't overlap, so count*oLen <= sLen.
		return sLen - count*(oLen-nLen), true
	}
	growth := nLen - oLen
	if count > (math.MaxInt-sLen)/growth {
		return 0, false
	}
	return sLen + count*growth, true
}

// checkReplaceResultLength checks that the result of replacement fits into the limit of the Scala CONST_STRING.
// It must be called before the replacement is done to avoid allocating huge strings.
func checkReplaceResultLength(fName string, sLen, count, oLen, nLen int) error {
	l, ok := replaceResultLength(sLen, count, oLen, nLen)
	if !ok {
		return errors.Errorf("%s: length of result is greater than allowed (%d)", fName, proto.MaxDataEntryValueSize)
	}
	if l > proto.MaxDataEntryValueSize {
		return errors.Errorf("%s: length of result (%d) is greater than allowed (%d)",
			fName, l, proto.MaxDataEntryValueSize)
	}
	return nil
}

// TODO: With an empty target Scala (Java) inserts the replacement at every UTF-16 code unit, while Go inserts it
// at every rune. The results differ for strings containing characters outside the BMP (surrogate pairs).

func replaceFirst(_ environment, args ...rideType) (rideType, error) {
	s, o, n, err := threeStringsArgs(args)
	if err != nil {
		return nil, errors.Wrap(err, "replaceFirst")
	}
	if !strings.Contains(s, o) { // Scala returns the source string unchanged if the target is not found.
		return rideString(s), nil
	}
	if lErr := checkReplaceResultLength("replaceFirst", len(s), 1, len(o), len(n)); lErr != nil {
		return nil, lErr
	}
	return rideString(strings.Replace(s, o, n, 1)), nil
}

func replaceAll(_ environment, args ...rideType) (rideType, error) {
	s, o, n, err := threeStringsArgs(args)
	if err != nil {
		return nil, errors.Wrap(err, "replaceAll")
	}
	// With an empty target strings.Count returns the rune count + 1, the same number of insertions as
	// strings.ReplaceAll does.
	c := strings.Count(s, o)
	if lErr := checkReplaceResultLength("replaceAll", len(s), c, len(o), len(n)); lErr != nil {
		return nil, lErr
	}
	return rideString(strings.ReplaceAll(s, o, n)), nil
}

func runesIndex(s, sub string) int {
	if before, _, ok := strings.Cut(s, sub); ok {
		return utf8.RuneCountInString(before)
	}
	return -1
}

// runesOffset returns the byte offset in s after the first n runes, or len(s) if s has fewer than n runes.
func runesOffset(s string, n int) int {
	if n <= 0 {
		return 0
	}
	for i := range s {
		if n == 0 {
			return i
		}
		n--
	}
	return len(s)
}

// runesDrop drops the first n runes of s, n must be in range [0, utf8.RuneCountInString(s)].
// For valid UTF-8 strings the result is a substring of s. Invalid UTF-8 strings are converted through
// runes, so the invalid bytes of the result are replaced with utf8.RuneError.
func runesDrop(s string, n int) string {
	if utf8.ValidString(s) {
		return s[runesOffset(s, n):]
	}
	return string([]rune(s)[n:])
}

// This is the CORRECT implementation of takeString function that handles runes in UTF-8 string correctly.
// The argument n must be in range [0, utf8.RuneCountInString(s)], see runesDrop for invalid UTF-8 handling.
func runesTake(s string, n int) string {
	if utf8.ValidString(s) {
		return s[:runesOffset(s, n)]
	}
	return string([]rune(s)[:n])
}

func takeRideString(s string, n int) rideString {
	l := utf8.RuneCountInString(s)
	t := max(min(n, l), 0)
	return rideString(runesTake(s, t))
}

// This is the WRONG implementation of takeString function that handles runes in UTF-8 string INCORRECTLY.
func takeRideStringWrong(s string, n int) rideString {
	b := utf16.Encode([]rune(s))
	l := len(b)
	t := max(min(n, l), 0)
	return rideString(strings.ReplaceAll(string(utf16.Decode(b[:t])), "�", "?"))
}

func dropRideString(s string, n int) rideString {
	l := utf8.RuneCountInString(s)
	d := max(min(n, l), 0)
	return rideString(runesDrop(s, d))
}

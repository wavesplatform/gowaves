package crypto

import (
	_ "embed"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"unicode/utf16"
)

// jdk21WordBreakIteratorData is the rule data file sun/text/resources/WordBreakIteratorData of the java.base
// module of JDK 21 (taken unmodified from the Temurin 21.0.13 runtime; OpenJDK, GPLv2 with the Classpath
// Exception). Java's String.toLowerCase uses the word break iterator built from it to decide whether a capital
// sigma is final. The code below ports OpenJDK 21 sun.text.RuleBasedBreakIterator.
//
//go:embed jdk21_word_break_iterator_data.bin
var jdk21WordBreakIteratorData []byte

// javaWordBreakTables are the tables of Java's sun.text.RuleBasedBreakIterator.
type javaWordBreakTables struct {
	stateTable         []int16
	backwardStateTable []int16
	endStates          []bool
	lookaheadStates    []bool
	bmpIndices         []uint16 // The indices of CompactByteArray.
	bmpCategories      []int8   // The values of CompactByteArray.
	supplementary      []int32  // The table of SupplementaryCharacterData.
	numCategories      int
}

const (
	javaBreakIgnore           = -1 // The category of characters that the state machine skips.
	javaBreakStartState       = 1
	javaBreakStopState        = 0
	javaBreakDone             = -1     // BreakIterator.DONE.
	javaCharDone              = 0xffff // CharacterIterator.DONE.
	javaBMPIndicesCount       = 512
	javaBMPBlockShift         = 7
	javaBMPBlockMask          = 1<<javaBMPBlockShift - 1
	javaBreakChecksumLength   = 8    // The length of the checksum in the rule data file.
	javaSupplementaryShift    = 8    // A value of SupplementaryCharacterData is the range start << 8 | category.
	javaSupplementaryMask     = 0xff // The category bits of a value of SupplementaryCharacterData.
	javaSupplementaryIgnore   = 0xff // The category value of the ignored characters in SupplementaryCharacterData.
	minSupplementaryCodePoint = 0x10000
)

var javaWordBreak = sync.OnceValue( //nolint:gochecknoglobals // Read-only tables, parsed once on first use.
	func() *javaWordBreakTables {
		t, err := parseJavaBreakIteratorData(jdk21WordBreakIteratorData)
		if err != nil {
			panic(fmt.Sprintf("invalid embedded word break data: %v", err))
		}
		return t
	})

var errJavaBreakData = errors.New("malformed break iterator data")

type javaBreakDataReader struct {
	b   []byte
	err error
}

func (r *javaBreakDataReader) take(n int) []byte {
	if r.err != nil || n < 0 || n > len(r.b) {
		r.err = errJavaBreakData
		return make([]byte, max(n, 0))
	}
	v := r.b[:n]
	r.b = r.b[n:]
	return v
}

func (r *javaBreakDataReader) uint16() uint16 { return binary.BigEndian.Uint16(r.take(2)) }
func (r *javaBreakDataReader) int32() int32 {
	const int32Size = 4
	return int32(binary.BigEndian.Uint32(r.take(int32Size))) //nolint:gosec // Java int.
}
func (r *javaBreakDataReader) length() int { return int(r.int32()) }

func (r *javaBreakDataReader) int16s(n int) []int16 {
	v := make([]int16, max(n, 0))
	for i := range v {
		v[i] = int16(r.uint16()) //nolint:gosec // Java short.
	}
	return v
}

func (r *javaBreakDataReader) bools(n int) []bool {
	v := make([]bool, max(n, 0))
	for i, b := range r.take(n) {
		v[i] = b == 1
	}
	return v
}

// parseJavaBreakIteratorData reads a rule data file as the constructor of RuleBasedBreakIterator does.
func parseJavaBreakIteratorData(data []byte) (*javaWordBreakTables, error) {
	const (
		label   = "BIdata\x00"
		version = 1
	)
	r := &javaBreakDataReader{b: data}
	if string(r.take(len(label))) != label || r.take(1)[0] != version {
		return nil, errJavaBreakData
	}
	if r.length() != len(r.b) {
		return nil, errJavaBreakData
	}
	stateTableLength := r.length()
	backwardStateTableLength := r.length()
	endStatesLength := r.length()
	lookaheadStatesLength := r.length()
	bmpDataLength := r.length()
	nonBMPDataLength := r.length()
	additionalDataLength := r.length()
	r.take(javaBreakChecksumLength)
	t := &javaWordBreakTables{
		stateTable:         r.int16s(stateTableLength),
		backwardStateTable: r.int16s(backwardStateTableLength),
		endStates:          r.bools(endStatesLength),
		lookaheadStates:    r.bools(lookaheadStatesLength),
	}
	t.bmpIndices = make([]uint16, javaBMPIndicesCount)
	for i := range t.bmpIndices {
		t.bmpIndices[i] = r.uint16()
	}
	t.bmpCategories = make([]int8, max(bmpDataLength, 0))
	for i, b := range r.take(bmpDataLength) {
		t.bmpCategories[i] = int8(b) //nolint:gosec // Java byte.
	}
	t.supplementary = make([]int32, max(nonBMPDataLength, 0))
	for i := range t.supplementary {
		t.supplementary[i] = r.int32()
	}
	r.take(additionalDataLength)
	if r.err != nil || len(r.b) != 0 || endStatesLength == 0 || lookaheadStatesLength != endStatesLength {
		return nil, errJavaBreakData
	}
	t.numCategories = stateTableLength / endStatesLength
	return t, nil
}

// backwardStates returns the number of states of the backward table, which differs from that of the forward one.
func (t *javaWordBreakTables) backwardStates() int {
	return len(t.backwardStateTable) / t.numCategories
}

// category returns the character category of a code point (RuleBasedBreakIterator.lookupCategory).
func (t *javaWordBreakTables) category(c int) int {
	if c <= maxBMPCodePoint {
		return int(t.bmpCategories[int(t.bmpIndices[c>>javaBMPBlockShift])+c&javaBMPBlockMask])
	}
	// SupplementaryCharacterData.getValue.
	i, j := 0, len(t.supplementary)-1
	for {
		k := (i + j) / 2
		start := int(t.supplementary[k] >> javaSupplementaryShift)
		end := int(t.supplementary[k+1] >> javaSupplementaryShift)
		switch {
		case c < start:
			j = k
		case c > end-1:
			i = k
		default:
			if v := t.supplementary[k] & javaSupplementaryMask; v != javaSupplementaryIgnore {
				return int(v)
			}
			return javaBreakIgnore
		}
	}
}

// javaWordBreaker is Java's sun.text.RuleBasedBreakIterator with a java.text.StringCharacterIterator as its text,
// as BreakIterator.setText(String) sets it. Only what isBoundary needs is ported. The iterator keeps the last
// break it found and starts from it on the next call, as Java's does, so the order of calls is kept as well.
//
// Unlike Java's iterator, it remembers the results of the scans of the text, which do not depend on the order of
// calls. Without this, every call scans the whole word again, and the time is quadratic in the length of a word.
// It also remembers how far it went over the breaks after a safe position, which can be far before the offset.
type javaWordBreaker struct {
	t                    *javaWordBreakTables
	text                 []uint16
	pos                  int
	cachedLastKnownBreak int

	// The results of the scans, increased by one; zero if not known.
	nextBreaks     []int32 // The results of handleNext by the start position.
	previousBreaks []int32 // The results of handlePrevious by the index of previousKey.
	visited        []int   // The keys met by the current call of handlePrevious.
	// The last break that following passed and the one before it, by the break from which it started. The second is
	// needed to check the start of a word after its other positions.
	reachedBreaks [][2]int32
}

func newJavaWordBreaker(text []uint16) *javaWordBreaker {
	t := javaWordBreak()
	return &javaWordBreaker{
		t:                    t,
		text:                 text,
		cachedLastKnownBreak: javaBreakDone,
		nextBreaks:           make([]int32, len(text)),
		previousBreaks:       make([]int32, 2*len(text)*t.backwardStates()),
		reachedBreaks:        make([][2]int32, len(text)+1),
	}
}

// reset returns the iterator to the state after BreakIterator.setText with the same text.
func (b *javaWordBreaker) reset() {
	b.pos = 0
	b.cachedLastKnownBreak = javaBreakDone
}

// The methods of StringCharacterIterator. A character U+FFFF in the text is not distinguishable from
// CharacterIterator.DONE, which Java's iterator does not handle either.

func (b *javaWordBreaker) current() int {
	if b.pos >= 0 && b.pos < len(b.text) {
		return int(b.text[b.pos])
	}
	return javaCharDone
}

func (b *javaWordBreaker) next() int {
	if b.pos < len(b.text)-1 {
		b.pos++
		return int(b.text[b.pos])
	}
	b.pos = len(b.text)
	return javaCharDone
}

func (b *javaWordBreaker) previous() int {
	if b.pos > 0 {
		b.pos--
		return int(b.text[b.pos])
	}
	return javaCharDone
}

func toCodePoint(high, low int) int {
	return int(utf16.DecodeRune(rune(high), rune(low))) //nolint:gosec // UTF-16 code units, at most 0xFFFF.
}

// The methods of RuleBasedBreakIterator.

func (b *javaWordBreaker) getPrevious() int {
	c2 := b.previous()
	if isLowSurrogate(c2) && b.pos > 0 {
		c1 := b.previous()
		if isHighSurrogate(c1) {
			return toCodePoint(c1, c2)
		}
		b.next()
	}
	return c2
}

func (b *javaWordBreaker) getCurrent() int {
	c1 := b.current()
	if isHighSurrogate(c1) && b.pos < len(b.text) {
		c2 := b.next()
		b.previous()
		if isLowSurrogate(c2) {
			return toCodePoint(c1, c2)
		}
	}
	return c1
}

func (b *javaWordBreaker) getCurrentCodePointCount() int {
	c1 := b.current()
	if isHighSurrogate(c1) && b.pos < len(b.text) {
		c2 := b.next()
		b.previous()
		if isLowSurrogate(c2) {
			return 2
		}
	}
	return 1
}

func (b *javaWordBreaker) getNext() int {
	index := b.pos
	end := len(b.text)
	if index == end {
		return javaCharDone
	}
	index += b.getCurrentCodePointCount()
	if index >= end {
		return javaCharDone
	}
	b.pos = index
	return b.getCurrent()
}

func (b *javaWordBreaker) getNextIndex() int {
	return min(b.pos+b.getCurrentCodePointCount(), len(b.text))
}

func (b *javaWordBreaker) following(offset int) int {
	b.pos = offset
	if offset == 0 {
		b.cachedLastKnownBreak = b.handleNext()
		return b.cachedLastKnownBreak
	}
	result := b.cachedLastKnownBreak
	if result >= offset || result <= javaBreakDone {
		result = b.handlePrevious()
	} else {
		b.pos = result
	}
	// The breaks after the start do not depend on the offset, so skip those passed by an earlier call.
	start := result
	var last, beforeLast int32 // Increased by one; zero if not known.
	reached := b.reachedBreaks[start]
	for i, known := range reached {
		if known != 0 && int(known)-1 <= offset {
			result = int(known) - 1
			b.pos = result
			if i == 0 {
				last = reached[1] // Becomes beforeLast at the first step below.
			}
			break
		}
	}
	for result != javaBreakDone && result <= offset {
		last, beforeLast = int32(result)+1, last //nolint:gosec // At most the length of the text.
		result = b.handleNext()
	}
	if last != 0 {
		b.reachedBreaks[start] = [2]int32{last, beforeLast}
	}
	b.cachedLastKnownBreak = result
	return result
}

// isBoundary reports whether the offset is a word boundary. The offset must be in [0, len(text)].
func (b *javaWordBreaker) isBoundary(offset int) bool {
	if offset == 0 {
		return true
	}
	return b.following(offset-1) == offset
}

func (b *javaWordBreaker) handleNext() int {
	if b.pos == len(b.text) {
		return javaBreakDone
	}
	start := b.pos
	if known := b.nextBreaks[start]; known != 0 {
		b.pos = int(known) - 1
		return b.pos
	}
	t := b.t
	result := b.getNextIndex()
	lookaheadResult := 0
	state := javaBreakStartState
	c := b.getCurrent()
	for c != javaCharDone && state != javaBreakStopState {
		if category := t.category(c); category != javaBreakIgnore {
			state = int(t.stateTable[state*t.numCategories+category])
		}
		switch {
		case t.lookaheadStates[state] && t.endStates[state]:
			result = lookaheadResult
		case t.lookaheadStates[state]:
			lookaheadResult = b.getNextIndex()
		case t.endStates[state]:
			result = b.getNextIndex()
		}
		c = b.getNext()
	}
	if c == javaCharDone && lookaheadResult == len(b.text) {
		result = lookaheadResult
	}
	b.pos = result
	b.nextBreaks[start] = int32(result) + 1
	return result
}

// previousKey returns the index in previousBreaks of a step of handlePrevious. The rest of the scan depends only
// on the position, the state and whether the character after the position is ignored.
func (b *javaWordBreaker) previousKey(state, category int) int {
	key := 2 * (b.pos*b.t.backwardStates() + state)
	if category == javaBreakIgnore {
		key++
	}
	return key
}

func (b *javaWordBreaker) handlePrevious() int {
	b.visited = b.visited[:0]
	b.pos = b.scanPrevious()
	for _, key := range b.visited {
		b.previousBreaks[key] = int32(b.pos) + 1 //nolint:gosec // At most the length of the text.
	}
	return b.pos
}

func (b *javaWordBreaker) scanPrevious() int {
	t := b.t
	state := javaBreakStartState
	category := 0
	lastCategory := 0
	c := b.getCurrent()
	for c != javaCharDone && state != javaBreakStopState {
		// A scan that starts in the middle of a surrogate pair reads its halves as separate characters, others
		// read the pair, so the steps at single surrogates are not remembered.
		if !isHighSurrogate(c) && !isLowSurrogate(c) {
			key := b.previousKey(state, category)
			if known := b.previousBreaks[key]; known != 0 {
				return int(known) - 1
			}
			b.visited = append(b.visited, key)
		}
		lastCategory = category
		category = t.category(c)
		if category != javaBreakIgnore {
			state = int(t.backwardStateTable[state*t.numCategories+category])
		}
		c = b.getPrevious()
	}
	if c != javaCharDone {
		b.getNext()
		if lastCategory != javaBreakIgnore {
			b.getNext()
		}
	}
	return b.pos
}

// javaCodePointAt and javaCodePointBefore are Java's String.codePointAt and codePointBefore.
func javaCodePointAt(s []uint16, i int) int {
	c1 := int(s[i])
	if isHighSurrogate(c1) && i+1 < len(s) {
		if c2 := int(s[i+1]); isLowSurrogate(c2) {
			return toCodePoint(c1, c2)
		}
	}
	return c1
}

func javaCodePointBefore(s []uint16, i int) int {
	c2 := int(s[i-1])
	if isLowSurrogate(c2) && i-2 >= 0 {
		if c1 := int(s[i-2]); isHighSurrogate(c1) {
			return toCodePoint(c1, c2)
		}
	}
	return c2
}

func javaCharCount(c int) int {
	if c > maxBMPCodePoint {
		return 2
	}
	return 1
}

// isFinalCased is ConditionalSpecialCasing.isFinalCased of JDK 21 with the word break iterator of Locale.US:
// the character at the index is final if a cased character precedes it and no cased character follows it within
// the word that contains it. Java makes a new iterator for every character, so the iterator is reset first.
func (b *javaWordBreaker) isFinalCased(index int) bool {
	b.reset()
	src := b.text
	for i := index; i >= 0 && !b.isBoundary(i); {
		ch := javaCodePointBefore(src, i)
		if isJavaCased(ch) {
			for i = index + javaCharCount(javaCodePointAt(src, index)); i < len(src) && !b.isBoundary(i); {
				ch = javaCodePointAt(src, i)
				if isJavaCased(ch) {
					return false
				}
				i += javaCharCount(ch)
			}
			return true
		}
		i -= javaCharCount(ch)
	}
	return false
}

package crypto

import (
	"crypto/sha256"
	"encoding/hex"
	"math/rand/v2" // nosemgrep: go.lang.security.audit.crypto.math_random.math-random-used
	"strings"
	"testing"
	"unicode"
	"unicode/utf16"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestJDK21WordBreakIteratorData(t *testing.T) {
	// SHA-256 of sun/text/resources/WordBreakIteratorData in the java.base module of Temurin 21.0.13.
	const digest = "5357c31b14c2c32cf958131c80991e8fd91b5dc1a36e6da365bc3e795bcc2c94"
	sum := sha256.Sum256(jdk21WordBreakIteratorData)
	assert.Equal(t, digest, hex.EncodeToString(sum[:]))
	tables, err := parseJavaBreakIteratorData(jdk21WordBreakIteratorData)
	require.NoError(t, err)
	assert.Equal(t, 22, tables.numCategories)
	assert.NoError(t, tables.validate())

	_, err = parseJavaBreakIteratorData(jdk21WordBreakIteratorData[:len(jdk21WordBreakIteratorData)-1])
	assert.Error(t, err)
	_, err = parseJavaBreakIteratorData(nil)
	assert.Error(t, err)
}

// TestJavaWordBreakerBoundaries checks the offsets where Java 21's BreakIterator.getWordInstance(Locale.US)
// reports isBoundary, called in increasing order on one iterator.
func TestJavaWordBreakerBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name       string
		text       []uint16
		boundaries []int
	}{
		{"ASCII", utf16.Encode([]rune("cn=a1" + cps(0x3a3) + " b.c-d'e:f")), []int{0, 2, 3, 6, 7, 14, 15, 16}},
		{"surrogates", []uint16{'x', 0xd801, 0xdc00, 0x301, 'y', ' ', 'z', 0xd801}, []int{0, 3, 5, 6, 7, 8}},
		{"U+FFFF", []uint16{'a', 0xffff, 'b', ' ', 'c'}, []int{0, 1, 2, 3, 4, 5}},
		{
			"ideographs, kana and Thai",
			[]uint16{0x6f22, 0x5b57, 'a', '1', 0x3042, 0x30ab, 0xe01, 0xe02},
			[]int{0, 2, 4, 5, 6, 8},
		},
		{"empty", []uint16{}, []int{0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newJavaWordBreaker(tc.text)
			var boundaries []int
			for i := 0; i <= len(tc.text); i++ {
				if b.isBoundary(i) {
					boundaries = append(boundaries, i)
				}
			}
			assert.Equal(t, tc.boundaries, boundaries)
		})
	}
}

// TestJavaCanonicalCase checks the conversion against Java 21's
// Normalizer.normalize(s.toUpperCase(Locale.US).toLowerCase(Locale.US), Normalizer.Form.NFKD).
func TestJavaCanonicalCase(t *testing.T) {
	sigma := cps(0x3a3)
	small := cps(0x3c3)
	final := cps(0x3c2)
	for _, tc := range []struct{ in, out string }{
		{"a1" + sigma, "a1" + final},
		{"a1" + cps(0x3f2), "a1" + final},
		{"a1" + small, "a1" + final},
		{"a1" + cps(0x1d6d3), "a1" + final},
		{"a " + sigma, "a " + small},
		{"a.b" + sigma, "a.b" + final},
		{"a:" + sigma, "a:" + small},
		{"a_" + sigma, "a_" + final},
		{"a," + sigma, "a," + small},
		{"1" + sigma, "1" + small},
		{sigma + "A", small + "a"},
		{"A" + sigma, "a" + final},
		{"a" + cps(0x301) + sigma, "a" + cps(0x301) + final},
		{"a" + sigma + cps(0x301), "a" + final + cps(0x301)},
		{"a" + sigma + cps(0x301) + "b", "a" + small + cps(0x301) + "b"},
		{"a" + sigma + cps(0xffff) + "b", "a" + final + cps(0xffff) + "b"},
		{"a" + cps(0xffff) + sigma, "a" + cps(0xffff) + small},
		{cps(0x6f22) + sigma, cps(0x6f22) + small},
		{"a" + sigma + cps(0x378) + "b", "a" + final + cps(0x378) + "b"},
		{"a" + cps(0x378) + sigma, "a" + cps(0x378) + small},
		{cps(0x2b0) + sigma, "h" + final},
		{cps(0x19b) + sigma, cps(0x19b) + final},
		{cps(0x295) + sigma, cps(0x295) + final},
		{"a" + sigma + "1", "a" + final + "1"},
		{"a" + sigma + "1b", "a" + small + "1b"},
		{"a" + cps(0x200d) + sigma, "a" + cps(0x200d) + final},
		{"a" + sigma + cps(0xad) + "b", "a" + small + cps(0xad) + "b"},
		{cps(0xe01) + sigma, cps(0xe01) + small},
		{"a" + cps(0xe01) + sigma, "a" + cps(0xe01) + final},
		{"a" + cps(0x30ab) + sigma, "a" + cps(0x30ab) + small},
		{"a" + sigma + cps(0x30ab), "a" + final + cps(0x30ab)},
		{"a1" + sigma + sigma, "a1" + small + final},
		{sigma, small},
		{cps(0x10400) + sigma, cps(0x10428) + final},
		{"a" + cps(0x1f600) + sigma, "a" + cps(0x1f600) + small},
		// Supplementary characters after the sigma, in two UTF-16 units.
		{"a" + sigma + cps(0x10400), "a" + small + cps(0x10428)},
		{"a" + sigma + cps(0x10428), "a" + small + cps(0x10428)},
		{"a" + sigma + cps(0x1f600) + "b", "a" + final + cps(0x1f600) + "b"},
		{"a" + sigma + cps(0x1d165) + "b", "a" + final + cps(0x1d165) + "b"},
		{"a" + sigma + cps(0x1d167) + "b", "a" + final + cps(0x1d167) + "b"},
		{"a" + sigma + cps(0x1d167), "a" + final + cps(0x1d167)},
		{"a" + sigma + cps(0xe0001) + "b", "a" + final + cps(0xe0001) + "b"},
		{"a" + sigma + cps(0xe0001), "a" + final + cps(0xe0001)},
		{"a" + cps(0x1d167) + sigma, "a" + cps(0x1d167) + small},
		{cps(0x10400) + sigma + cps(0x10400), cps(0x10428) + small + cps(0x10428)},
		{"a" + sigma + cps(0x1d167) + cps(0x10400), "a" + final + cps(0x1d167) + cps(0x10428)},
		{"a" + sigma + cps(0x1d7ca), "a" + small + cps(0x3dc)},
	} {
		assert.Equal(t, tc.out, javaCanonicalCase(tc.in), "%U", []rune(tc.in))
	}
}

// TestJavaWordBreakerMemory checks that the remembered scans do not change the results: an iterator that keeps them
// must answer as one that forgets them before every call.
func TestJavaWordBreakerMemory(t *testing.T) {
	alphabet := []uint16{
		0x600, 0x3099, '.', 0x3005, 'A', 0x964, '%', '\r', '"', '#', 0x309b, 0x300, '0', ' ', 0x3041, 0x30a1, '\n',
		'\t', 0xad, ',', '!', '-', 0x3a3, 0x3a3, 0x3a3, 0xd801, 0xdc00, 0xd834, 0xdd67, 0xffff,
	}
	r := rand.New(rand.NewPCG(1, 2))
	for range 20_000 {
		text := make([]uint16, 1+r.IntN(30))
		for i := range text {
			text[i] = alphabet[r.IntN(len(alphabet))]
		}
		b, forgetful := newJavaWordBreaker(text), newJavaWordBreaker(text)
		for range 2 * len(text) {
			i := r.IntN(len(text) + 1)
			clear(forgetful.nextBreaks)
			clear(forgetful.previousBreaks)
			clear(forgetful.reachedBreaks)
			require.Equal(t, forgetful.isBoundary(i), b.isBoundary(i), "%x at %d", text, i)
		}
		for i := range text {
			require.Equal(t, newJavaWordBreaker(text).isFinalCased(i), b.isFinalCased(i), "%x at %d", text, i)
		}
	}
}

// BenchmarkJavaLowerCaseSigmas shows that the time grows linearly with the number of capital sigmas, both in one word
// and in many words without a safe position between them.
func BenchmarkJavaLowerCaseSigmas(b *testing.B) {
	for _, bc := range []struct {
		name    string
		pattern string
		n       int
	}{
		{"one word 1000", cps(0x3a3), 1000}, {"one word 16000", cps(0x3a3), 16000},
		{"many words 500", cps(0x3a3) + ".0", 500}, {"many words 8000", cps(0x3a3) + ".0", 8000},
	} {
		s := strings.Repeat(bc.pattern, bc.n)
		b.Run(bc.name, func(b *testing.B) {
			for b.Loop() {
				javaLowerCase(s)
			}
		})
	}
}

func TestIsJavaCased(t *testing.T) {
	for c, cased := range map[int]bool{
		'a': true, 'Z': true, '1': false, ' ': false, 0x3a3: true, 0x1c5: true, 0x2b0: true, 0x345: true,
		0x2170: true, 0x24b6: true, 0x295: true, 0x19b: true, 0xa7dc: false, 0x10400: true, 0x6f22: false,
		0xaa: false, 0x301: false,
	} {
		assert.Equal(t, cased, isJavaCased(c), "%U", c)
	}
}

// validate checks that every table lookup stays in range, so that the iterator cannot fail on any text. The data
// is embedded in the binary, so checking it here is enough.
func (t *javaWordBreakTables) validate() error {
	if t.numCategories == 0 || len(t.stateTable) != len(t.endStates)*t.numCategories ||
		len(t.backwardStateTable)%t.numCategories != 0 {
		return errJavaBreakData
	}
	if err := t.validateStateTables(); err != nil {
		return err
	}
	if err := t.validateBMP(); err != nil {
		return err
	}
	return t.validateSupplementary()
}

func (t *javaWordBreakTables) validateStateTables() error {
	// The backward table has its own number of states.
	for _, tbl := range [][]int16{t.stateTable, t.backwardStateTable} {
		if len(tbl) <= javaBreakStartState*t.numCategories {
			return errJavaBreakData
		}
		for _, s := range tbl {
			if s < 0 || int(s)*t.numCategories >= len(tbl) {
				return errJavaBreakData
			}
		}
	}
	return nil
}

func (t *javaWordBreakTables) validateBMP() error {
	for _, idx := range t.bmpIndices {
		if int(idx)+javaBMPBlockMask >= len(t.bmpCategories) {
			return errJavaBreakData
		}
	}
	for _, c := range t.bmpCategories {
		if c < javaBreakIgnore || int(c) >= t.numCategories {
			return errJavaBreakData
		}
	}
	return nil
}

func (t *javaWordBreakTables) validateSupplementary() error {
	if len(t.supplementary) < 2 || t.supplementary[0]>>javaSupplementaryShift > minSupplementaryCodePoint ||
		t.supplementary[len(t.supplementary)-1]>>javaSupplementaryShift <= unicode.MaxRune {
		return errJavaBreakData
	}
	for i, v := range t.supplementary {
		if c := v & javaSupplementaryMask; c != javaSupplementaryIgnore && int(c) >= t.numCategories {
			return errJavaBreakData
		}
		if i > 0 && t.supplementary[i-1]>>javaSupplementaryShift > v>>javaSupplementaryShift { // Empty ranges occur.
			return errJavaBreakData
		}
	}
	return nil
}

package crypto

import (
	"bytes"
	"math/rand/v2" // nosemgrep: go.lang.security.audit.crypto.math_random.math-random-used
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/cryptobyte"
)

// readReferenceBERElement reads an element with an indefinite length as DerValue and DerIndefLenConverter do,
// step by step: the whole input is converted, the bytes after the element included, and the length of a section
// is found by adding up the sections closed inside it. It takes quadratic time.
func readReferenceBERElement(s *cryptobyte.String) (byte, cryptobyte.String, bool) {
	data := *s
	converted, ok := referenceConvertIndefinite(data)
	if !ok || len(converted) < 2 || converted[1] == javaIndefiniteLength {
		return 0, nil, false
	}
	length, n, ok := javaDefiniteLength(converted[1:])
	if !ok || len(converted)-1-n < length {
		return 0, nil, false
	}
	unused := len(converted) - (1 + n + length)
	if unused > len(data) {
		return 0, nil, false
	}
	*s = data[len(data)-unused:]
	return data[0], converted[1+n : 1+n+length], true
}

func referenceConvertIndefinite(data []byte) ([]byte, bool) {
	sections, size, totalLenBytes, ok := referenceIndefiniteSections(data)
	if !ok {
		return nil, false
	}
	out, ok := writeJavaDefinite(data[:size], sections, len(data))
	if !ok {
		return nil, false
	}
	gap := size + totalLenBytes - len(out)
	if gap < 0 {
		return nil, false
	}
	out = append(out, make([]byte, gap)...)
	return append(out, data[size:]...), true
}

func referenceIndefiniteSections(data []byte) ([]javaIndefiniteSection, int, int, bool) {
	var sections []javaIndefiniteSection
	unresolved, totalLenBytes, pos := 0, 0, 0
	for pos < len(data) {
		if pos+2 > len(data) {
			return nil, 0, 0, false
		}
		if data[pos] == 0 && data[pos+1] == 0 {
			lenBytes, ok := closeReferenceSection(sections, pos)
			if !ok {
				return nil, 0, 0, false
			}
			unresolved--
			totalLenBytes += len(lenBytes) - javaEOCSize
		}
		lenByte := data[pos+1]
		pos += 2
		if lenByte == javaIndefiniteLength {
			sections = append(sections, javaIndefiniteSection{start: pos})
			unresolved++
		} else {
			length, n, ok := javaInnerLength(data[pos-1:])
			if !ok {
				return nil, 0, 0, false
			}
			pos += n - 1 + length
		}
		if unresolved == 0 {
			break
		}
	}
	return sections, pos, totalLenBytes, unresolved == 0
}

func closeReferenceSection(sections []javaIndefiniteSection, pos int) ([]byte, bool) {
	i, encapsulated := len(sections)-1, 0
	for ; i >= 0 && sections[i].lenBytes != nil; i-- {
		encapsulated += len(sections[i].lenBytes) - javaEOCSize
	}
	if i < 0 {
		return nil, false
	}
	length := pos - sections[i].start + encapsulated
	if length < 0 {
		return nil, false
	}
	sections[i].lenBytes = appendJavaLength(nil, uint32(length))
	return sections[i].lenBytes, true
}

// randomBERElement builds an element with indefinite, minimal and non-minimal definite lengths.
func randomBERElement(rnd *rand.Rand, depth int) []byte {
	const maxChildren = 4
	if depth == 0 || rnd.IntN(3) == 0 {
		content := make([]byte, []int{0, 1, 3, 126, 127, 128, 200, 256}[rnd.IntN(8)])
		out := []byte{0x04}
		switch rnd.IntN(4) {
		case 0:
			out = append(out, 0x82, byte(len(content)>>8), byte(len(content)))
		case 1:
			out = append(out, 0x84, 0, 0, byte(len(content)>>8), byte(len(content)))
		default:
			out = appendJavaLength(out, uint32(len(content)))
		}
		return append(out, content...)
	}
	var content []byte
	for range rnd.IntN(maxChildren) {
		content = append(content, randomBERElement(rnd, depth-1)...)
	}
	if rnd.IntN(4) == 0 {
		return append(appendJavaLength([]byte{0x24}, uint32(len(content))), content...)
	}
	return append(append([]byte{0x24, 0x80}, content...), 0, 0)
}

func TestReadJavaBERElementMatchesReference(t *testing.T) {
	const (
		iterations = 200_000
		maxDepth   = 5
	)
	rnd := rand.New(rand.NewPCG(1, 2))
	accepted, rejected := 0, 0
	for range iterations {
		data := append([]byte{0x24, 0x80}, randomBERElement(rnd, rnd.IntN(maxDepth))...)
		data = append(data, randomBERElement(rnd, rnd.IntN(maxDepth))...)
		data = append(data, 0, 0)
		if rnd.IntN(2) == 0 { // Bytes after the element.
			data = append(data, randomBERElement(rnd, 1)...)
		}
		if rnd.IntN(2) == 0 { // Damage a byte after the header.
			interesting := []byte{0x00, 0x01, 0x04, 0x24, 0x7f, 0x80, 0x81, 0x82, 0x84, 0x85, 0xff}
			data[2+rnd.IntN(len(data)-2)] = interesting[rnd.IntN(len(interesting))]
		}
		if rnd.IntN(8) == 0 {
			data = data[:2+rnd.IntN(len(data)-2)]
		}
		want, got := cryptobyte.String(data), cryptobyte.String(data)
		wantTag, wantContent, wantOK := readReferenceBERElement(&want)
		gotTag, gotContent, gotOK := readJavaBERElement(&got)
		if wantOK != gotOK || wantTag != gotTag || !bytes.Equal(wantContent, gotContent) || !bytes.Equal(want, got) {
			t.Fatalf("different results for %x", data)
		}
		if wantOK {
			accepted++
		} else {
			rejected++
		}
	}
	require.Greater(t, accepted, iterations/4)
	require.Greater(t, rejected, iterations/20)
}

// siblingIndefiniteElements returns an OCTET STRING of n empty ones, all with indefinite lengths. Its own length
// is definite, so that every inner element is converted separately.
func siblingIndefiniteElements(n int) []byte {
	content := bytes.Repeat([]byte{0x24, 0x80, 0, 0}, n)
	return append(appendJavaLength([]byte{0x24}, uint32(len(content))), content...)
}

// nestedIndefiniteElements returns n OCTET STRINGs with indefinite lengths, one inside another.
func nestedIndefiniteElements(n int) []byte {
	return append(bytes.Repeat([]byte{0x24, 0x80}, n), make([]byte, 2*n)...)
}

func TestSiblingIndefiniteElementsAreNotCopiedRepeatedly(t *testing.T) {
	const allocatedPerByte = 100 // Copying the rest of the input for every element gives about 16,000.
	value := siblingIndefiniteElements(8000)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	require.True(t, parseJavaSubjectKeyID(value))
	runtime.ReadMemStats(&after)
	require.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(allocatedPerByte*len(value)))
}

func TestDeeplyNestedIndefiniteElements(t *testing.T) {
	require.True(t, parseJavaSubjectKeyID(nestedIndefiniteElements(30)))
	require.False(t, parseJavaSubjectKeyID(nestedIndefiniteElements(31)))
	require.False(t, parseJavaSubjectKeyID(nestedIndefiniteElements(8000)))
}

func BenchmarkIndefiniteElements(b *testing.B) {
	for _, bc := range []struct {
		name  string
		value []byte
	}{
		{"siblings", siblingIndefiniteElements(8000)},
		{"nested", nestedIndefiniteElements(8000)},
	} {
		b.Run(bc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				parseJavaSubjectKeyID(bc.value)
			}
		})
	}
}

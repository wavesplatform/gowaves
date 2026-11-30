package gentest

import (
	"math"
	"math/rand/v2"
	"testing"

	"github.com/fxamacker/cbor/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto"
)

type cborRecord[T any] interface {
	*T
	appendCBOR(dst []byte) []byte
	decodeCBOR(data []byte) bool
}

// checkDecoding checks that the generated decoder accepts the canonical encoding of v and decodes exactly what
// cbor.Unmarshal decodes, into both a zero value and the given initial value.
func checkDecoding[T any, P cborRecord[T]](t *testing.T, v P, initial func() P) {
	t.Helper()
	data := v.appendCBOR(nil)
	for _, mk := range []func() P{func() P { return new(T) }, initial} {
		got, exp := mk(), mk()
		require.True(t, got.decodeCBOR(data), "data %x", data)
		require.NoError(t, cbor.Unmarshal(data, exp))
		assert.Equal(t, exp, got, "data %x", data)
	}
	got := new(T)
	require.True(t, P(got).decodeCBOR(data))
	assert.Equal(t, v, P(got))
}

// checkDecodingSameAsUnmarshal checks the fast-path contract for arbitrary data: if the generated decoder accepts
// the data, cbor.Unmarshal must decode it to the same value; otherwise the target must stay unchanged.
func checkDecodingSameAsUnmarshal[T any, P cborRecord[T]](t *testing.T, data []byte, initial func() P) bool {
	t.Helper()
	got, exp, orig := initial(), initial(), initial()
	if !got.decodeCBOR(data) {
		assert.Equal(t, orig, got, "data %x", data)
		return false
	}
	require.NoError(t, cbor.Unmarshal(data, exp), "data %x", data)
	assert.Equal(t, exp, got, "data %x", data)
	return true
}

func initialMixed() *mixed {
	return &mixed{SenderPK: crypto.PublicKey{9}, Amount: 7, OriginHeight: 5, Status: 3,
		OriginID: &crypto.Digest{1, 1}, CancelHeight: 6}
}

func initialAllOmitEmpty() *allOmitEmpty {
	return &allOmitEmpty{U8: 1, I64: -1, Flag: true, Version: 3, PK: crypto.PublicKey{4}, ID: &crypto.Digest{5},
		Small: &digest{6}}
}

func initialAllRequired() *allRequired {
	return &allRequired{U64: 11, I8: -3, Flag: true, Skipped: 99}
}

func TestDecodeRoundTrip(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	for range 1000 {
		var pk crypto.PublicKey
		for i := range pk {
			pk[i] = byte(r.Uint32())
		}
		small := digest{byte(r.Uint32()), byte(r.Uint32()), byte(r.Uint32())}
		var smallPtr *digest
		if r.IntN(2) == 0 {
			smallPtr = &small
		}
		checkDecoding(t, &allRequired{U8: uint8(randomUint(r)), U16: uint16(randomUint(r)),
			U32: uint32(randomUint(r)), U64: randomUint(r), I8: int8(randomInt(r)), I16: int16(randomInt(r)),
			I32: int32(randomInt(r)), I64: randomInt(r), Flag: r.IntN(2) == 0, Status: status(randomUint(r)),
			Amount: amount(randomUint(r)), Delta: delta(randomInt(r)), Height: randomUint(r), PK: pk,
			Small: small}, initialAllRequired)
		checkDecoding(t, &allOmitEmpty{U8: uint8(randomUint(r)), U16: uint16(randomUint(r)),
			U32: uint32(randomUint(r)), U64: randomUint(r), I8: int8(randomInt(r)), I16: int16(randomInt(r)),
			I32: int32(randomInt(r)), I64: randomInt(r), Flag: r.IntN(2) == 0, Status: status(randomUint(r)),
			Height: randomUint(r), Version: 4, PK: pk, ID: randomDigest(r), Small: smallPtr},
			initialAllOmitEmpty)
		checkDecoding(t, &mixed{SenderPK: pk, Amount: randomUint(r), OriginHeight: randomUint(r),
			Status: status(randomUint(r)), OriginID: randomDigest(r), CancelHeight: randomUint(r),
			CancelID: randomDigest(r)}, initialMixed)
		checkDecoding(t, &wideKeys{A: randomUint(r), B: r.IntN(2) == 0, C: randomInt(r), D: small},
			func() *wideKeys { return &wideKeys{A: 1, B: true} })
		checkDecoding(t, &single{Balance: randomUint(r)}, func() *single { return &single{Balance: 1} })
	}
}

func TestDecodeEdgeValues(t *testing.T) {
	for _, u := range interesting() {
		for _, i := range signed(u) {
			checkDecoding(t, &allRequired{U8: uint8(u), U16: uint16(u), U32: uint32(u), U64: u, I8: int8(i),
				I16: int16(i), I32: int32(i), I64: i, Status: status(u), Amount: amount(u), Delta: delta(i),
				Height: u, Version: math.MaxUint8}, initialAllRequired)
			checkDecoding(t, &allOmitEmpty{U8: uint8(u), U16: uint16(u), U32: uint32(u), U64: u, I8: int8(i),
				I16: int16(i), I32: int32(i), I64: i, Status: status(u), Height: u}, initialAllOmitEmpty)
		}
	}
	minV := allRequired{I8: math.MinInt8, I16: math.MinInt16, I32: math.MinInt32, I64: math.MinInt64,
		Delta: math.MinInt32}
	checkDecoding(t, &minV, initialAllRequired)
}

func TestDecodeReusesPointer(t *testing.T) {
	d := crypto.Digest{1}
	data := (&mixed{OriginID: &crypto.Digest{2}}).appendCBOR(nil)
	v := mixed{OriginID: &d}
	require.True(t, v.decodeCBOR(data))
	assert.Same(t, &d, v.OriginID)
	assert.Equal(t, crypto.Digest{2}, d)
	assert.Nil(t, v.CancelID)
	// A failed decoding doesn't change the pointed value.
	bad := append(append([]byte{}, (&mixed{OriginID: &crypto.Digest{3}}).appendCBOR(nil)...), 0x00)
	require.False(t, v.decodeCBOR(bad))
	assert.Equal(t, crypto.Digest{2}, d)
}

func TestDecodeAbsentFieldsKept(t *testing.T) {
	// An empty map sets no fields, as cbor.Unmarshal does.
	v := initialMixed()
	require.True(t, v.decodeCBOR([]byte{0xa0}))
	assert.Equal(t, initialMixed(), v)
	assert.True(t, checkDecodingSameAsUnmarshal(t, []byte{0xa0}, initialMixed))
	// Only the balance key of the single record.
	assert.True(t, checkDecodingSameAsUnmarshal(t, []byte{0xa1, 0x00, 0x05}, func() *single {
		return &single{Balance: 1}
	}))
}

func TestDecodeNonShortestHeads(t *testing.T) {
	for _, data := range [][]byte{
		{0xb8, 0x01, 0x00, 0x18, 0x05},                         // One-byte map length.
		{0xa1, 0x18, 0x00, 0x05},                               // One-byte key.
		{0xa1, 0x19, 0x00, 0x00, 0x05},                         // Two-byte key.
		{0xa1, 0x00, 0x1b, 0, 0, 0, 0, 0, 0, 0, 0x05},          // Eight-byte value.
		{0xba, 0x00, 0x00, 0x00, 0x01, 0x00, 0x1a, 0, 0, 0, 5}, // Four-byte map length and value.
	} {
		assert.True(t, checkDecodingSameAsUnmarshal(t, data, func() *single { return &single{Balance: 1} }),
			"data %x", data)
	}
	// Non-shortest negative integer, byte string length and keys of the wide record.
	data := []byte{0xa3, 0x17, 0x01, 0x18, 0xc8, 0x39, 0x00, 0x00, 0x18, 0xfe, 0x58, 0x03, 1, 2, 3}
	assert.True(t, checkDecodingSameAsUnmarshal(t, data, func() *wideKeys { return &wideKeys{} }))
}

func TestDecodeRejected(t *testing.T) {
	for _, test := range []struct {
		name string
		data []byte
	}{
		{"empty", nil},
		{"not a map", []byte{0x80}},
		{"indefinite map", []byte{0xbf, 0x00, 0x05, 0xff}},
		{"reserved head", []byte{0xbc}},
		{"truncated head", []byte{0xb9, 0x00}},
		{"too many entries", []byte{0xa2, 0x00, 0x05, 0x01, 0x05}},
		{"unknown key", []byte{0xa1, 0x01, 0x05}},
		{"negative key", []byte{0xa1, 0x20, 0x05}},
		{"string key", []byte{0xa1, 0x61, 0x30, 0x05}},
		{"tagged value", []byte{0xa1, 0x00, 0xc2, 0x41, 0x05}},
		{"negative value", []byte{0xa1, 0x00, 0x20}},
		{"missing value", []byte{0xa1, 0x00}},
		{"trailing bytes", []byte{0xa1, 0x00, 0x05, 0x00}},
	} {
		t.Run(test.name, func(t *testing.T) {
			v := &single{Balance: 1}
			assert.False(t, v.decodeCBOR(test.data))
			assert.Equal(t, &single{Balance: 1}, v)
		})
	}
	mixedData := (&mixed{Amount: 1, OriginHeight: 2, Status: 3}).appendCBOR(nil)
	for _, test := range []struct {
		name string
		data []byte
	}{
		{"duplicate key", []byte{0xa2, 0x02, 0x01, 0x02, 0x02}},
		{"descending keys", []byte{0xa2, 0x03, 0x01, 0x02, 0x02}},
		{"status out of range", []byte{0xa1, 0x04, 0x19, 0x01, 0x00}},
		{"short byte string", []byte{0xa1, 0x00, 0x41, 0x01}},
		{"long digest", append([]byte{0xa1, 0x05, 0x58, 0x21}, make([]byte, 33)...)},
		{"truncated digest", append([]byte{0xa1, 0x05, 0x58, 0x20}, make([]byte, 31)...)},
		{"indefinite byte string", []byte{0xa1, 0x05, 0x5f, 0xff}},
		{"null digest", []byte{0xa1, 0x05, 0xf6}},
		{"truncated record", mixedData[:len(mixedData)-1]},
	} {
		t.Run(test.name, func(t *testing.T) {
			checkDecodingSameAsUnmarshal(t, test.data, initialMixed)
			v := initialMixed()
			assert.False(t, v.decodeCBOR(test.data))
		})
	}
	for _, test := range []struct {
		name string
		data []byte
	}{
		{"uint8 overflow", []byte{0xa1, 0x00, 0x19, 0x01, 0x00}},
		{"uint16 overflow", []byte{0xa1, 0x01, 0x1a, 0x00, 0x01, 0x00, 0x00}},
		{"uint32 overflow", []byte{0xa1, 0x02, 0x1b, 0, 0, 0, 1, 0, 0, 0, 0}},
		{"int8 overflow", []byte{0xa1, 0x04, 0x18, 0x80}},
		{"int8 underflow", []byte{0xa1, 0x04, 0x38, 0x80}},
		{"int64 overflow", []byte{0xa1, 0x07, 0x1b, 0x80, 0, 0, 0, 0, 0, 0, 0}},
		{"int64 underflow", []byte{0xa1, 0x07, 0x3b, 0x80, 0, 0, 0, 0, 0, 0, 0}},
		{"int64 missing", []byte{0xa1, 0x07}},
		{"bool as int", []byte{0xa1, 0x08, 0x01}},
		{"bool null", []byte{0xa1, 0x08, 0xf6}},
		{"bool missing", []byte{0xa1, 0x08}},
		{"pointer to small array", []byte{0xa1, 0x0e, 0x42, 0x01, 0x02}},
	} {
		t.Run(test.name, func(t *testing.T) {
			checkDecodingSameAsUnmarshal(t, test.data, initialAllOmitEmpty)
			v := initialAllOmitEmpty()
			assert.False(t, v.decodeCBOR(test.data))
		})
	}
}

func TestDecodeBooleans(t *testing.T) {
	assert.True(t, checkDecodingSameAsUnmarshal(t, []byte{0xa1, 0x08, 0xf4}, initialAllOmitEmpty))
	assert.True(t, checkDecodingSameAsUnmarshal(t, []byte{0xa1, 0x08, 0xf5}, initialAllOmitEmpty))
	v := initialAllOmitEmpty()
	require.True(t, v.decodeCBOR([]byte{0xa1, 0x08, 0xf4}))
	assert.False(t, v.Flag)
}

func FuzzDecodeMixed(f *testing.F) {
	f.Add([]byte{0xa0})
	f.Add((&mixed{Amount: 1, OriginHeight: 2, Status: 3, OriginID: &crypto.Digest{1}, CancelHeight: 4,
		CancelID: &crypto.Digest{2}}).appendCBOR(nil))
	f.Add([]byte{0xa1, 0x04, 0x19, 0x01, 0x00})
	f.Fuzz(func(t *testing.T, data []byte) {
		checkDecodingSameAsUnmarshal(t, data, initialMixed)
	})
}

func FuzzDecodeAllOmitEmpty(f *testing.F) {
	f.Add([]byte{0xa0})
	f.Add((&allOmitEmpty{U8: 1, U16: 2, U32: 3, U64: 4, I8: -5, I16: 6, I32: -7, I64: 8, Flag: true, Status: 9,
		Height: 10, Version: 11, ID: &crypto.Digest{12}, Small: &digest{13}}).appendCBOR(nil))
	f.Fuzz(func(t *testing.T, data []byte) {
		checkDecodingSameAsUnmarshal(t, data, initialAllOmitEmpty)
	})
}

func initialWideKeys() *wideKeys {
	return &wideKeys{A: 1, B: true, C: -2, D: digest{3}}
}

func TestDecodeReservedKey(t *testing.T) {
	data := []byte{0xa1, 0x18, 0xff, 0x00} // Key 255 is not supported by the generated decoders.
	checkDecodingSameAsUnmarshal(t, data, initialWideKeys)
	assert.False(t, initialWideKeys().decodeCBOR(data))
}

func FuzzDecodeWideKeys(f *testing.F) {
	f.Add([]byte{0xa0})
	f.Add((&wideKeys{A: 1, B: true, C: -2, D: digest{3}}).appendCBOR(nil))
	f.Add([]byte{0xa1, 0x18, 0xff, 0x00})
	f.Fuzz(func(t *testing.T, data []byte) {
		checkDecodingSameAsUnmarshal(t, data, initialWideKeys)
	})
}

func FuzzDecodeAllRequired(f *testing.F) {
	f.Add([]byte{0xa0})
	f.Add((&allRequired{U8: 1, U16: 2, U32: 3, U64: 4, I8: -5, I16: 6, I32: -7, I64: 8, Flag: true}).appendCBOR(nil))
	f.Fuzz(func(t *testing.T, data []byte) {
		checkDecodingSameAsUnmarshal(t, data, initialAllRequired)
	})
}

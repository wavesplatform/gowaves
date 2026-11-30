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

type cborAppender interface {
	appendCBOR(dst []byte) []byte
}

// checkEncoding checks that the generated encoder produces exactly the bytes of cbor.Marshal, appends to the
// given prefix and doesn't exceed the max size.
func checkEncoding(t *testing.T, v cborAppender, maxSize int) {
	t.Helper()
	exp, err := cbor.Marshal(v)
	require.NoError(t, err)
	got := v.appendCBOR(nil)
	assert.Equal(t, exp, got, "value %+v", v)
	assert.LessOrEqual(t, len(got), maxSize)
	prefix := []byte{0xde, 0xad}
	withPrefix := v.appendCBOR(append(make([]byte, 0, len(prefix)), prefix...))
	assert.Equal(t, append(prefix, exp...), withPrefix)
}

func fill[T ~[]byte](b T, c byte) T {
	for i := range b {
		b[i] = c
	}
	return b
}

// interesting returns the boundary values of the shortest-form integer heads.
func interesting() []uint64 {
	return []uint64{0, 1, 23, 24, 255, 256, math.MaxUint16, math.MaxUint16 + 1, math.MaxUint32,
		math.MaxUint32 + 1, math.MaxInt64, math.MaxUint64}
}

func signed(u uint64) []int64 {
	if u > math.MaxInt64 {
		return []int64{math.MinInt64}
	}
	return []int64{int64(u), -int64(u), -int64(u) - 1}
}

func TestAllRequiredEdgeValues(t *testing.T) {
	checkEncoding(t, &allRequired{}, allRequiredCBORMaxSize)
	for _, u := range interesting() {
		for _, i := range signed(u) {
			v := allRequired{
				U8: uint8(u), U16: uint16(u), U32: uint32(u), U64: u,
				I8: int8(i), I16: int16(i), I32: int32(i), I64: i,
				Flag: u%2 == 1, Status: status(u), Amount: amount(u), Delta: delta(i), Height: u,
				Version: 6, Skipped: u,
			}
			fill(v.PK[:], byte(u))
			fill(v.Addr[:], byte(u))
			fill(v.Tail[:], byte(u))
			fill(v.Small[:], byte(u))
			checkEncoding(t, &v, allRequiredCBORMaxSize)
		}
	}
	maxV := allRequired{U8: math.MaxUint8, U16: math.MaxUint16, U32: math.MaxUint32, U64: math.MaxUint64,
		I8: math.MinInt8, I16: math.MinInt16, I32: math.MinInt32, I64: math.MinInt64, Flag: true,
		Status: math.MaxUint8, Amount: math.MaxUint64, Delta: math.MinInt32, Height: math.MaxUint64,
		Version: math.MaxUint8}
	checkEncoding(t, &maxV, allRequiredCBORMaxSize)
	assert.Len(t, maxV.appendCBOR(nil), allRequiredCBORMaxSize)
}

func TestAllOmitEmptyEdgeValues(t *testing.T) {
	checkEncoding(t, &allOmitEmpty{}, allOmitEmptyCBORMaxSize)
	id := crypto.Digest{}
	small := digest{1, 2, 3}
	checkEncoding(t, &allOmitEmpty{ID: &id}, allOmitEmptyCBORMaxSize)       // Zero digest is not empty.
	checkEncoding(t, &allOmitEmpty{Small: &small}, allOmitEmptyCBORMaxSize) // Pointer to array is written.
	for _, u := range interesting() {
		for _, i := range signed(u) {
			v := allOmitEmpty{
				U8: uint8(u), U16: uint16(u), U32: uint32(u), U64: u,
				I8: int8(i), I16: int16(i), I32: int32(i), I64: i,
				Flag: u%2 == 1, Status: status(u), Height: u, Version: 5,
			}
			if u%2 == 0 {
				d := crypto.Digest(fill(make([]byte, crypto.DigestSize), byte(u)))
				v.ID = &d
			}
			checkEncoding(t, &v, allOmitEmptyCBORMaxSize)
		}
	}
	maxV := allOmitEmpty{U8: math.MaxUint8, U16: math.MaxUint16, U32: math.MaxUint32, U64: math.MaxUint64,
		I8: math.MinInt8, I16: math.MinInt16, I32: math.MinInt32, I64: math.MinInt64, Flag: true,
		Status: math.MaxUint8, Height: math.MaxUint64, Version: math.MaxUint8, ID: &id, Small: &small}
	checkEncoding(t, &maxV, allOmitEmptyCBORMaxSize)
	assert.Len(t, maxV.appendCBOR(nil), allOmitEmptyCBORMaxSize)
}

func TestMixedAndWideKeysEdgeValues(t *testing.T) {
	d1, d2 := crypto.Digest{1}, crypto.Digest{2}
	for _, u := range interesting() {
		checkEncoding(t, &mixed{Amount: u, Status: status(u)}, mixedCBORMaxSize)
		checkEncoding(t, &mixed{Amount: u, OriginHeight: u, Status: 1, OriginID: &d1}, mixedCBORMaxSize)
		checkEncoding(t, &mixed{Amount: u, CancelHeight: u, CancelID: &d2}, mixedCBORMaxSize)
		checkEncoding(t, &mixed{Amount: u, OriginHeight: u, OriginID: &d1, CancelHeight: u, CancelID: &d2},
			mixedCBORMaxSize)
		for _, i := range signed(u) {
			checkEncoding(t, &wideKeys{A: u, B: u%2 == 0, C: i, D: digest{byte(u)}}, wideKeysCBORMaxSize)
		}
		checkEncoding(t, &single{Balance: u}, singleCBORMaxSize)
	}
}

func randomUint(r *rand.Rand) uint64 {
	// Values of every head length, and zero to exercise omitempty.
	switch r.IntN(6) {
	case 0:
		return 0
	case 1:
		return r.Uint64N(24)
	case 2:
		return r.Uint64N(math.MaxUint8 + 1)
	case 3:
		return r.Uint64N(math.MaxUint16 + 1)
	case 4:
		return r.Uint64N(math.MaxUint32 + 1)
	default:
		return r.Uint64()
	}
}

func randomInt(r *rand.Rand) int64 {
	u := randomUint(r)
	if r.IntN(2) == 0 {
		return int64(u)
	}
	return -int64(u>>1) - 1
}

func randomDigest(r *rand.Rand) *crypto.Digest {
	if r.IntN(2) == 0 {
		return nil
	}
	d := new(crypto.Digest)
	for i := range d {
		d[i] = byte(r.Uint32())
	}
	return d
}

func TestRandomValues(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for range 2000 {
		var pk crypto.PublicKey
		for i := range pk {
			pk[i] = byte(r.Uint32())
		}
		var small digest
		for i := range small {
			small[i] = byte(r.Uint32())
		}
		u, i := randomUint(r), randomInt(r)
		checkEncoding(t, &allRequired{U8: uint8(randomUint(r)), U16: uint16(randomUint(r)),
			U32: uint32(randomUint(r)), U64: u, I8: int8(randomInt(r)), I16: int16(randomInt(r)),
			I32: int32(randomInt(r)), I64: i, Flag: r.IntN(2) == 0, Status: status(randomUint(r)),
			Amount: amount(randomUint(r)), Delta: delta(randomInt(r)), Height: randomUint(r), PK: pk,
			Small: small}, allRequiredCBORMaxSize)
		var smallPtr *digest
		if r.IntN(2) == 0 {
			smallPtr = &small
		}
		checkEncoding(t, &allOmitEmpty{U8: uint8(randomUint(r)), U16: uint16(randomUint(r)),
			U32: uint32(randomUint(r)), U64: randomUint(r), I8: int8(randomInt(r)), I16: int16(randomInt(r)),
			I32: int32(randomInt(r)), I64: randomInt(r), Flag: r.IntN(2) == 0, Status: status(randomUint(r)),
			Height: randomUint(r), Version: 4, PK: pk, ID: randomDigest(r), Small: smallPtr},
			allOmitEmptyCBORMaxSize)
		checkEncoding(t, &mixed{SenderPK: pk, Amount: randomUint(r), OriginHeight: randomUint(r),
			Status: status(randomUint(r)), OriginID: randomDigest(r), CancelHeight: randomUint(r),
			CancelID: randomDigest(r)}, mixedCBORMaxSize)
		checkEncoding(t, &wideKeys{A: u, B: r.IntN(2) == 0, C: i, D: small}, wideKeysCBORMaxSize)
		checkEncoding(t, &single{Balance: u}, singleCBORMaxSize)
	}
}

func FuzzMixed(f *testing.F) {
	f.Add([]byte{}, uint64(0), uint64(0), byte(0), uint64(0), false, false)
	f.Add([]byte{1, 2, 3}, uint64(math.MaxUint64), uint64(24), byte(255), uint64(1), true, true)
	f.Fuzz(func(t *testing.T, pk []byte, amount, origin uint64, st byte, cancel uint64, hasOrigin, hasCancel bool) {
		v := mixed{Amount: amount, OriginHeight: origin, Status: status(st), CancelHeight: cancel}
		copy(v.SenderPK[:], pk)
		if hasOrigin {
			v.OriginID = &crypto.Digest{st}
		}
		if hasCancel {
			v.CancelID = &crypto.Digest{byte(amount)}
		}
		checkEncoding(t, &v, mixedCBORMaxSize)
	})
}

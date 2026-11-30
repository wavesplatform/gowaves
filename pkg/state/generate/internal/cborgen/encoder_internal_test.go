package cborgen

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHead(t *testing.T) {
	for _, test := range []struct {
		major byte
		n     uint64
		exp   []byte
	}{
		{majorUint, 0, []byte{0x00}},
		{majorUint, 23, []byte{0x17}},
		{majorUint, 24, []byte{0x18, 0x18}},
		{majorUint, math.MaxUint8, []byte{0x18, 0xff}},
		{majorUint, math.MaxUint8 + 1, []byte{0x19, 0x01, 0x00}},
		{majorBytes, math.MaxUint16, []byte{0x59, 0xff, 0xff}},
		{majorBytes, math.MaxUint16 + 1, []byte{0x5a, 0x00, 0x01, 0x00, 0x00}},
		{majorMap, math.MaxUint32, []byte{0xba, 0xff, 0xff, 0xff, 0xff}},
		{majorUint, math.MaxUint32 + 1, []byte{0x1b, 0, 0, 0, 1, 0, 0, 0, 0}},
		{majorUint, math.MaxUint64, []byte{0x1b, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}},
	} {
		assert.Equal(t, test.exp, head(test.major, test.n), "major %x n %d", test.major, test.n)
	}
}

func TestByteList(t *testing.T) {
	assert.Empty(t, byteList())
	assert.Equal(t, "0x01, 0x58, 0x20, 0xf5", byteList([]byte{0x01}, []byte{0x58, 0x20}, nil, []byte{0xf5}))
}

func TestFieldStatements(t *testing.T) {
	const src = `
type status byte
type digest [32]byte
type rec struct {
	U8 uint8 ` + "`cbor:\"0,keyasint\"`" + `
	U64 uint64 ` + "`cbor:\"1,keyasint,omitempty\"`" + `
	S status ` + "`cbor:\"2,keyasint\"`" + `
	I int16 ` + "`cbor:\"3,keyasint\"`" + `
	I64 int64 ` + "`cbor:\"4,keyasint,omitempty\"`" + `
	B bool ` + "`cbor:\"5,keyasint\"`" + `
	BO bool ` + "`cbor:\"30,keyasint,omitempty\"`" + `
	D digest ` + "`cbor:\"31,keyasint,omitempty\"`" + `
	P *digest ` + "`cbor:\"32,keyasint,omitempty\"`" + `
	A [300]byte ` + "`cbor:\"33,keyasint\"`" + `
}
`
	gti, err := parseType(t, src, "rec")
	require.NoError(t, err)
	exp := []struct {
		stmt     string
		cond     string
		maxValue int
	}{
		{"dst = cbgAppendUint(append(dst, 0x00), uint64(v))\n", "", 2},
		{"dst = cbgAppendUint(append(dst, 0x01), v)\n", "v != 0", 9},
		{"dst = cbgAppendUint(append(dst, 0x02), uint64(v))\n", "", 2},
		{"dst = cbgAppendInt(append(dst, 0x03), int64(v))\n", "", 3},
		{"dst = cbgAppendInt(append(dst, 0x04), v)\n", "v != 0", 9},
		{"if v {\ndst = append(dst, 0x05, 0xf5)\n} else {\ndst = append(dst, 0x05, 0xf4)\n}\n", "", 1},
		{"dst = append(dst, 0x18, 0x1e, 0xf5)\n", "v", 1},
		{"dst = append(append(dst, 0x18, 0x1f, 0x58, 0x20), v[:]...)\n", "", 34},
		{"dst = append(append(dst, 0x18, 0x20, 0x58, 0x20), v[:]...)\n", "v != nil", 34},
		{"dst = append(append(dst, 0x18, 0x21, 0x59, 0x01, 0x2c), v[:]...)\n", "", 303},
	}
	require.Len(t, gti.Fields, len(exp))
	for i, f := range gti.Fields {
		assert.Equal(t, exp[i].stmt, f.appendStmts("v"), f.Name)
		assert.Equal(t, exp[i].maxValue, f.maxValueSize(), f.Name)
		if exp[i].cond == "" {
			assert.False(t, f.Omittable(), f.Name)
		} else {
			assert.True(t, f.Omittable(), f.Name)
			assert.Equal(t, exp[i].cond, f.nonEmptyCond("v"), f.Name)
		}
	}
	// Map head 1 + keys 6*1 + 4*2 + values.
	assert.Equal(t, 1+6+4*2+2+9+2+3+9+1+1+34+34+303, gti.MaxEncodedSize())
	assert.Equal(t, 6, gti.MandatoryFieldCount())
}

func TestUnexpectedKindPanics(t *testing.T) {
	f := Field{Name: "X", Kind: FieldKind(100)}
	assert.Panics(t, func() { f.appendStmts("v") })
	assert.Panics(t, func() { f.maxValueSize() })
}

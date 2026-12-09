package cborgen

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDecodeStatements(t *testing.T) {
	const src = `
type status byte
type flag bool
type amount int64
type digest [32]byte
type rec struct {
	U8 uint8 ` + "`cbor:\"0,keyasint\"`" + `
	U16 uint16 ` + "`cbor:\"1,keyasint\"`" + `
	U32 uint32 ` + "`cbor:\"2,keyasint\"`" + `
	U64 uint64 ` + "`cbor:\"3,keyasint,omitempty\"`" + `
	S status ` + "`cbor:\"4,keyasint\"`" + `
	I8 int8 ` + "`cbor:\"5,keyasint\"`" + `
	I32 int32 ` + "`cbor:\"6,keyasint\"`" + `
	I64 int64 ` + "`cbor:\"7,keyasint\"`" + `
	A amount ` + "`cbor:\"8,keyasint\"`" + `
	B bool ` + "`cbor:\"9,keyasint\"`" + `
	F flag ` + "`cbor:\"10,keyasint\"`" + `
	D digest ` + "`cbor:\"11,keyasint\"`" + `
	P *digest ` + "`cbor:\"12,keyasint,omitempty\"`" + `
}
`
	gti, err := parseType(t, src, "rec")
	require.NoError(t, err)
	exp := []struct {
		stmt     string
		typeName bool
	}{
		{"v.U8 = uint8(r.uintMax(0xff))\n", true},
		{"v.U16 = uint16(r.uintMax(0xffff))\n", true},
		{"v.U32 = uint32(r.uintMax(0xffffffff))\n", true},
		{"v.U64 = r.uint64()\n", false},
		{"v.S = status(r.uintMax(0xff))\n", true},
		{"v.I8 = int8(r.intRange(-128, 127))\n", true},
		{"v.I32 = int32(r.intRange(-2147483648, 2147483647))\n", true},
		{"v.I64 = r.int64()\n", false},
		{"v.A = amount(r.int64())\n", true},
		{"v.B = r.bool()\n", false},
		{"v.F = flag(r.bool())\n", true},
		{"r.bytes(v.D[:])\n", false},
		{"r.bytes(pP[:])\nhasP = true\n", true},
	}
	require.Len(t, gti.Fields, len(exp))
	for i, f := range gti.Fields {
		assert.Equal(t, exp[i].stmt, f.decodeStmts(), f.Name)
		assert.Equal(t, exp[i].typeName, f.usesTypeName(), f.Name)
	}
	// The types are local, so no imports are needed.
	assert.Empty(t, decoderImports(gti))
	body := decoderBody(gti)
	assert.Contains(t, body, "for range r.mapLen(13) {\nswitch r.key() {\ncase 0:\n")
	assert.Contains(t, body, "var pP digest\nvar hasP bool\n")
	assert.Contains(t, body, "if hasP {\nif v.P == nil {\nv.P = new(digest)\n}\n*v.P = pP\n}\n*t = v\nreturn true\n")
}

func TestDecoderImports(t *testing.T) {
	pkg, err := Load(recordsDir, "", []string{"record"})
	require.NoError(t, err)
	// The public key is decoded by slicing and needs no import, the digest pointer does.
	assert.Equal(t, []Import{{Name: "crypto", PkgPath: "github.com/wavesplatform/gowaves/pkg/crypto"}},
		decoderImports(pkg.TypeInfos[0]))
	gti, err := parseType(t, "type rec struct {\n\tA uint64 `cbor:\"0,keyasint\"`\n}\n", "rec")
	require.NoError(t, err)
	assert.Empty(t, decoderImports(gti))
}

func TestUnexpectedKindPanicsDecoder(t *testing.T) {
	f := Field{Name: "X", Kind: FieldKind(100)}
	assert.Panics(t, func() { f.readExpr() })
	assert.Panics(t, func() { Field{Name: "X", Kind: KindByteArray}.readExpr() })
	assert.Panics(t, func() { f.usesTypeName() })
	assert.Panics(t, func() { f.decodeStmts() })
}

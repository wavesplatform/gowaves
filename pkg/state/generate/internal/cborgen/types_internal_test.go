package cborgen

import (
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// checkSource type-checks the source of a package without imports of non-standard packages.
func checkSource(t *testing.T, src string) *types.Package {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "src.go", "package p\n\n"+src, 0)
	require.NoError(t, err)
	conf := types.Config{Importer: importer.Default()}
	pkg, err := conf.Check("example.com/p", fset, []*ast.File{f}, nil)
	require.NoError(t, err)
	return pkg
}

func parseType(t *testing.T, src, name string) (*GenTypeInfo, error) {
	t.Helper()
	pkg := checkSource(t, src)
	obj := pkg.Scope().Lookup(name)
	require.NotNil(t, obj)
	named, ok := obj.Type().(*types.Named)
	require.True(t, ok)
	return ParseTypeInfo(named)
}

func TestParseTypeInfo(t *testing.T) {
	const src = `
type status byte
type digest [32]byte
type height = uint64

type rec struct {
	U8     uint8   ` + "`cbor:\"0,keyasint\"`" + `
	U16    uint16  ` + "`cbor:\"1,keyasint,omitempty\"`" + `
	U32    uint32  ` + "`cbor:\"2,keyasint\"`" + `
	U64    height  ` + "`cbor:\"3,keyasint,omitempty\"`" + `
	I8     int8    ` + "`cbor:\"4,keyasint\"`" + `
	I16    int16   ` + "`cbor:\"5,keyasint\"`" + `
	I32    int32   ` + "`cbor:\"6,keyasint\"`" + `
	I64    int64   ` + "`cbor:\"7,keyasint,omitempty\"`" + `
	B      bool    ` + "`cbor:\"8,keyasint,omitempty\"`" + `
	S      status  ` + "`cbor:\"9,keyasint\"`" + `
	Arr    [4]byte ` + "`cbor:\"10,keyasint,omitempty\"`" + `
	D      digest  ` + "`cbor:\"12,keyasint\"`" + `
	P      *digest ` + "`cbor:\"20,keyasint,omitempty\"`" + `
	Skip   string  ` + "`cbor:\"-\"`" + `
	hidden string
}
`
	gti, err := parseType(t, src, "rec")
	require.NoError(t, err)
	assert.Equal(t, "rec", gti.Name)

	type exp struct {
		name      string
		key       int
		kind      FieldKind
		bits      int
		length    int
		pointer   bool
		omitEmpty bool
		omittable bool
		typeName  string
	}
	expected := []exp{
		{"U8", 0, KindUint, 8, 0, false, false, false, "uint8"},
		{"U16", 1, KindUint, 16, 0, false, true, true, "uint16"},
		{"U32", 2, KindUint, 32, 0, false, false, false, "uint32"},
		{"U64", 3, KindUint, 64, 0, false, true, true, "height"},
		{"I8", 4, KindInt, 8, 0, false, false, false, "int8"},
		{"I16", 5, KindInt, 16, 0, false, false, false, "int16"},
		{"I32", 6, KindInt, 32, 0, false, false, false, "int32"},
		{"I64", 7, KindInt, 64, 0, false, true, true, "int64"},
		{"B", 8, KindBool, 0, 0, false, true, true, "bool"},
		{"S", 9, KindUint, 8, 0, false, false, false, "status"},
		{"Arr", 10, KindByteArray, 0, 4, false, true, false, "[4]byte"},
		{"D", 12, KindByteArray, 0, 32, false, false, false, "digest"},
		{"P", 20, KindByteArray, 0, 32, true, true, true, "digest"},
	}
	require.Len(t, gti.Fields, len(expected))
	for i, e := range expected {
		f := gti.Fields[i]
		assert.Equal(t, e.name, f.Name)
		assert.Equal(t, e.key, f.Key, e.name)
		assert.Equal(t, e.kind, f.Kind, e.name)
		assert.Equal(t, e.bits, f.Bits, e.name)
		assert.Equal(t, e.length, f.Len, e.name)
		assert.Equal(t, e.pointer, f.Pointer, e.name)
		assert.Equal(t, e.omitEmpty, f.OmitEmpty, e.name)
		assert.Equal(t, e.omittable, f.Omittable(), e.name)
		assert.Equal(t, e.typeName, f.TypeName, e.name)
	}
	assert.Equal(t, 8, gti.MandatoryFieldCount())
	assert.Equal(t, "{0: U8, 1: U16?, 2: U32, 3: U64?, 4: I8, 5: I16, 6: I32, 7: I64?, 8: B?, 9: S, "+
		"10: Arr, 12: D, 20: P?}", layout(gti))
}

func TestParseTypeInfoErrors(t *testing.T) {
	const prefix = `
type digest [32]byte
type marshaler [32]byte
func (marshaler) MarshalCBOR() ([]byte, error) { return nil, nil }
type unmarshaler uint64
func (*unmarshaler) UnmarshalCBOR([]byte) error { return nil }
type inner struct{ A uint64 }
type gen[T any] struct{ A T ` + "`cbor:\"0,keyasint\"`" + ` }
type notStruct uint64
type octet byte
`
	for _, test := range []struct {
		name   string
		body   string
		errMsg string
	}{
		{"untagged", "A uint64", "missing cbor tag"},
		{"string key", "A uint64 `cbor:\"a\"`", "string keys are not supported"},
		{"no keyasint", "A uint64 `cbor:\"0\"`", "option \"keyasint\" is required"},
		{"unsupported option", "A uint64 `cbor:\"0,keyasint,omitzero\"`", "unsupported option"},
		{"duplicate key", "A uint64 `cbor:\"0,keyasint\"`\nB uint64 `cbor:\"0,keyasint\"`",
			"key 0 must be greater than the previous key 0"},
		{"unordered keys", "A uint64 `cbor:\"2,keyasint\"`\nB uint64 `cbor:\"1,keyasint\"`",
			"key 1 must be greater than the previous key 2"},
		{"unordered after skip", "A uint64 `cbor:\"2,keyasint\"`\nS uint64 `cbor:\"-\"`\nB uint64 `cbor:\"2,keyasint\"`",
			"key 2 must be greater than the previous key 2"},
		{"embedded", "inner", "embedded field inner is not supported"},
		{"string", "A string `cbor:\"0,keyasint\"`", "unsupported type string"},
		{"platform int", "A int `cbor:\"0,keyasint\"`", "unsupported type int"},
		{"platform uint", "A uint `cbor:\"0,keyasint\"`", "unsupported type uint"},
		{"float", "A float64 `cbor:\"0,keyasint\"`", "unsupported type float64"},
		{"slice", "A []byte `cbor:\"0,keyasint\"`", "unsupported type []byte"},
		{"map", "A map[int]int `cbor:\"0,keyasint\"`", "unsupported type map[int]int"},
		{"struct", "A inner `cbor:\"0,keyasint\"`", "unsupported type example.com/p.inner"},
		{"non-byte array", "A [4]uint16 `cbor:\"0,keyasint\"`", "only byte arrays are supported"},
		{"defined byte element array", "A [3]octet `cbor:\"0,keyasint\"`", "only byte arrays are supported"},
		{"pointer without omitempty", "A *digest `cbor:\"0,keyasint\"`", "pointer fields must have"},
		{"pointer to integer", "A *uint64 `cbor:\"0,keyasint,omitempty\"`", "pointers are supported only to byte"},
		{"pointer to pointer", "A **digest `cbor:\"0,keyasint,omitempty\"`", "unsupported type"},
		{"custom marshaler", "A marshaler `cbor:\"0,keyasint\"`", "custom CBOR (un)marshaler"},
		{"custom unmarshaler", "A unmarshaler `cbor:\"0,keyasint\"`", "custom CBOR (un)marshaler"},
		{"no fields", "S uint64 `cbor:\"-\"`\nh uint64", "no fields to encode"},
		{"zero-length array", "A [0]byte `cbor:\"0,keyasint\"`", "zero-length arrays are not supported"},
		{"too many fields", manyFields(MaxFields + 1), "24 fields to encode, at most 23 are supported"},
		{"toarray", "_ struct{} `cbor:\",toarray\"`\nA uint64 `cbor:\"0,keyasint\"`",
			"unexported field _ with a cbor tag is not supported"},
		{"tagged unexported", "a uint64 `cbor:\"0,keyasint\"`\nB uint64 `cbor:\"1,keyasint\"`",
			"unexported field a with a cbor tag is not supported"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := parseType(t, prefix+"type rec struct {\n"+test.body+"\n}\n", "rec")
			require.Error(t, err)
			assert.ErrorContains(t, err, test.errMsg)
		})
	}
	t.Run("generic", func(t *testing.T) {
		_, err := parseType(t, prefix, "gen")
		assert.ErrorContains(t, err, "generic types are not supported")
	})
	t.Run("not a struct", func(t *testing.T) {
		_, err := parseType(t, prefix, "notStruct")
		assert.ErrorContains(t, err, "not a struct")
	})
}

func TestFieldKindString(t *testing.T) {
	assert.Equal(t, "uint", KindUint.String())
	assert.Equal(t, "int", KindInt.String())
	assert.Equal(t, "bool", KindBool.String())
	assert.Equal(t, "bytes", KindByteArray.String())
	assert.Equal(t, "FieldKind(0)", FieldKind(0).String())
}

// manyFields returns the body of a struct with n uint64 fields.
func manyFields(n int) string {
	var sb strings.Builder
	for i := range n {
		_, _ = fmt.Fprintf(&sb, "F%d uint64 `cbor:\"%d,keyasint\"`\n", i, i)
	}
	return sb.String()
}

func TestMaxFields(t *testing.T) {
	gti, err := parseType(t, "type rec struct {\n"+manyFields(MaxFields)+"}\n", "rec")
	require.NoError(t, err)
	assert.Len(t, gti.Fields, MaxFields)
}

func TestParseByteAliasArrays(t *testing.T) {
	gti, err := parseType(t, "type b = byte\ntype rec struct {\nA [2]uint8 `cbor:\"0,keyasint\"`\n"+
		"B [3]b `cbor:\"1,keyasint\"`\n}\n", "rec")
	require.NoError(t, err)
	require.Len(t, gti.Fields, 2)
	assert.Equal(t, KindByteArray, gti.Fields[0].Kind)
	assert.Equal(t, 2, gti.Fields[0].Len)
	assert.Equal(t, KindByteArray, gti.Fields[1].Kind)
	assert.Equal(t, 3, gti.Fields[1].Len)
}

func TestFieldImport(t *testing.T) {
	gti, err := parseType(t, "type d [2]byte\ntype rec struct {\nA d `cbor:\"0,keyasint\"`\n"+
		"B *d `cbor:\"1,keyasint,omitempty\"`\nC uint8 `cbor:\"2,keyasint\"`\n}\n", "rec")
	require.NoError(t, err)
	for _, f := range gti.Fields {
		assert.Nil(t, f.Import, f.Name)
	}
}

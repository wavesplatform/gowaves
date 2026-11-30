package cborgen

import (
	"encoding/binary"
	"fmt"
	"go/types"
	"math"
	"strings"
)

// CBOR major types and simple values used by the generated code.
const (
	majorUint   byte = 0 << 5
	majorBytes  byte = 2 << 5
	majorMap    byte = 5 << 5
	simpleFalse byte = 0xf4
	simpleTrue  byte = 0xf5

	infoUint8  = 24
	infoUint16 = 25
	infoUint32 = 26
	infoUint64 = 27
)

// head returns the shortest-form CBOR data item head of the given major type with the argument n, the encoding
// fxamacker/cbor uses for integers, lengths and map keys.
func head(major byte, n uint64) []byte {
	switch {
	case n < infoUint8:
		return []byte{major | byte(n)}
	case n <= math.MaxUint8:
		return []byte{major | infoUint8, byte(n)}
	case n <= math.MaxUint16:
		return binary.BigEndian.AppendUint16([]byte{major | infoUint16}, uint16(n))
	case n <= math.MaxUint32:
		return binary.BigEndian.AppendUint32([]byte{major | infoUint32}, uint32(n))
	default:
		return binary.BigEndian.AppendUint64([]byte{major | infoUint64}, n)
	}
}

// byteList formats bytes as a list of Go hex literals, e.g. "0x01, 0x58, 0x20".
func byteList(bs ...[]byte) string {
	var sb strings.Builder
	for _, b := range bs {
		for _, c := range b {
			if sb.Len() > 0 {
				sb.WriteString(", ")
			}
			_, _ = fmt.Fprintf(&sb, "0x%02x", c)
		}
	}
	return sb.String()
}

// keyHead returns the encoded integer map key of the field.
func (f Field) keyHead() []byte {
	return head(majorUint, uint64(f.Key)) //nolint:gosec // Keys are in [0, MaxKey].
}

// maxValueSize returns the largest encoded size of the field value.
func (f Field) maxValueSize() int {
	switch f.Kind {
	case KindUint, KindInt:
		return len(head(majorUint, 1<<(f.Bits-1))) // The largest head of the integer size.
	case KindBool:
		return 1
	case KindByteArray:
		return len(head(majorBytes, uint64(f.Len))) + f.Len //nolint:gosec // Array lengths are non-negative.
	default:
		panic(fmt.Sprintf("unexpected field kind %s", f.Kind))
	}
}

// MaxEncodedSize returns the largest size of the encoded struct, the map head and all the fields.
func (gti *GenTypeInfo) MaxEncodedSize() int {
	n := len(head(majorMap, uint64(len(gti.Fields))))
	for _, f := range gti.Fields {
		n += len(f.keyHead()) + f.maxValueSize()
	}
	return n
}

// isBasic reports whether the type is the builtin basic type of the given kind, so it needs no conversion.
func isBasic(t types.Type, kind types.BasicKind) bool {
	b, ok := types.Unalias(t).(*types.Basic)
	return ok && b.Kind() == kind
}

// conv returns the expression v converted to the builtin type typ, unless v already has that type.
func conv(f Field, kind types.BasicKind, typ, v string) string {
	if isBasic(f.Type, kind) {
		return v
	}
	return typ + "(" + v + ")"
}

// nonEmptyCond returns the condition of a non-empty omittable field value, as fxamacker/cbor checks it.
func (f Field) nonEmptyCond(v string) string {
	switch {
	case f.Pointer:
		return v + " != nil"
	case f.Kind == KindBool:
		return v
	default:
		return v + " != 0"
	}
}

// appendStmts returns the statements appending the key and the value v of the field to dst.
func (f Field) appendStmts(v string) string {
	key := f.keyHead()
	switch f.Kind {
	case KindUint:
		return fmt.Sprintf("dst = cbgAppendUint(append(dst, %s), %s)\n", byteList(key),
			conv(f, types.Uint64, "uint64", v))
	case KindInt:
		return fmt.Sprintf("dst = cbgAppendInt(append(dst, %s), %s)\n", byteList(key),
			conv(f, types.Int64, "int64", v))
	case KindBool:
		if f.Omittable() { // The value is known to be true.
			return fmt.Sprintf("dst = append(dst, %s)\n", byteList(key, []byte{simpleTrue}))
		}
		return fmt.Sprintf("if %s {\ndst = append(dst, %s)\n} else {\ndst = append(dst, %s)\n}\n", v,
			byteList(key, []byte{simpleTrue}), byteList(key, []byte{simpleFalse}))
	case KindByteArray:
		h := head(majorBytes, uint64(f.Len)) //nolint:gosec // Array lengths are non-negative.
		return fmt.Sprintf("dst = append(append(dst, %s), %s[:]...)\n", byteList(key, h), v)
	default:
		panic(fmt.Sprintf("unexpected field kind %s", f.Kind))
	}
}

// encoderBody returns the body of the appendCBOR method with the receiver t.
func encoderBody(gti *GenTypeInfo) string {
	var sb strings.Builder
	mandatory := uint64(gti.MandatoryFieldCount()) //nolint:gosec // Non-negative count.
	if mandatory == uint64(len(gti.Fields)) {
		// All the fields are always written, the map head is a constant.
		_, _ = fmt.Fprintf(&sb, "dst = append(dst, %s)\n", byteList(head(majorMap, mandatory)))
		for _, f := range gti.Fields {
			sb.WriteString(f.appendStmts("t." + f.Name))
		}
		sb.WriteString("return dst\n")
		return sb.String()
	}
	// The map head is a single byte (at most MaxFields entries), it is written for the mandatory fields first
	// and patched once the number of the written fields is known.
	_, _ = fmt.Fprintf(&sb, "start := len(dst)\nn := byte(%s)\ndst = append(dst, n)\n",
		byteList(head(majorMap, mandatory)))
	for _, f := range gti.Fields {
		v := "t." + f.Name
		if !f.Omittable() {
			sb.WriteString(f.appendStmts(v))
			continue
		}
		_, _ = fmt.Fprintf(&sb, "if %s {\nn++\n%s}\n", f.nonEmptyCond(v), f.appendStmts(v))
	}
	sb.WriteString("dst[start] = n\nreturn dst\n")
	return sb.String()
}

// encoderRuntime is the source of the helpers the generated encoders use. It is written once per file.
const encoderRuntime = `
// cbgAppendHead appends a CBOR data item head of the given major type with the argument n in the shortest form.
func cbgAppendHead(dst []byte, major byte, n uint64) []byte {
	switch {
	case n < 24:
		return append(dst, major|byte(n))
	case n <= math.MaxUint8:
		return append(dst, major|24, byte(n))
	case n <= math.MaxUint16:
		return binary.BigEndian.AppendUint16(append(dst, major|25), uint16(n))
	case n <= math.MaxUint32:
		return binary.BigEndian.AppendUint32(append(dst, major|26), uint32(n))
	default:
		return binary.BigEndian.AppendUint64(append(dst, major|27), n)
	}
}

// cbgAppendUint appends the unsigned integer v in the shortest form.
func cbgAppendUint(dst []byte, v uint64) []byte {
	return cbgAppendHead(dst, 0x00, v)
}

// cbgAppendInt appends the signed integer v: a non-negative value as an unsigned integer, a negative one as a
// negative integer with the argument -1-v, both in the shortest form.
func cbgAppendInt(dst []byte, v int64) []byte {
	if v >= 0 {
		return cbgAppendHead(dst, 0x00, uint64(v))
	}
	return cbgAppendHead(dst, 0x20, uint64(^v))
}
`

// encoderRuntimeImports returns the packages encoderRuntime uses.
func encoderRuntimeImports() []Import {
	return []Import{
		{Name: "binary", PkgPath: "encoding/binary"},
		{Name: "math", PkgPath: "math"},
	}
}

package cborgen

import (
	"fmt"
	"go/types"
	"strings"
)

// readExpr returns the expression reading the value of an integer or boolean field, converted to the field type.
func (f Field) readExpr() string {
	switch f.Kind {
	case KindUint:
		if f.Bits == 64 { //nolint:mnd // The reader returns uint64.
			return conv(f, types.Uint64, f.TypeName, "r.uint64()")
		}
		maxV := uint64(1)<<f.Bits - 1
		return conv(f, types.Uint64, f.TypeName, fmt.Sprintf("r.uintMax(%#x)", maxV))
	case KindInt:
		if f.Bits == 64 { //nolint:mnd // The reader returns int64.
			return conv(f, types.Int64, f.TypeName, "r.int64()")
		}
		maxV := int64(1)<<(f.Bits-1) - 1
		return conv(f, types.Int64, f.TypeName, fmt.Sprintf("r.intRange(%d, %d)", -maxV-1, maxV))
	case KindBool:
		return conv(f, types.Bool, f.TypeName, "r.bool()")
	case KindByteArray:
		panic("byte arrays are decoded in place")
	default:
		panic(fmt.Sprintf("unexpected field kind %s", f.Kind))
	}
}

// usesTypeName reports whether the decoder of the field refers to the field type by its name.
func (f Field) usesTypeName() bool {
	switch f.Kind {
	case KindUint:
		return !isBasic(f.Type, types.Uint64)
	case KindInt:
		return !isBasic(f.Type, types.Int64)
	case KindBool:
		return !isBasic(f.Type, types.Bool)
	case KindByteArray:
		return f.Pointer
	default:
		panic(fmt.Sprintf("unexpected field kind %s", f.Kind))
	}
}

// ptrVar and hasVar return the names of the local variables holding a decoded pointer field value and the flag
// of its presence. Field names are exported, so the names don't clash with the other local identifiers.
func (f Field) ptrVar() string { return "p" + f.Name }
func (f Field) hasVar() string { return "has" + f.Name }

// decodeStmts returns the statements decoding the value of the field into v.
func (f Field) decodeStmts() string {
	if f.Kind != KindByteArray {
		return fmt.Sprintf("v.%s = %s\n", f.Name, f.readExpr())
	}
	if f.Pointer {
		return fmt.Sprintf("r.bytes(%s[:])\n%s = true\n", f.ptrVar(), f.hasVar())
	}
	return fmt.Sprintf("r.bytes(v.%s[:])\n", f.Name)
}

// decoderBody returns the body of the decodeCBOR method with the receiver t. The fields are decoded into a copy
// of the struct, which is stored only if the whole input is decoded. Pointer fields are decoded into local
// arrays and stored into the existing pointers (or into newly allocated ones) at the end, as fxamacker/cbor does,
// so the pointed values are not changed by a failed decoding either.
func decoderBody(gti *GenTypeInfo) string {
	var sb strings.Builder
	sb.WriteString("r := cbgNewReader(data)\nv := *t\n")
	for _, f := range gti.Fields {
		if f.Pointer {
			_, _ = fmt.Fprintf(&sb, "var %s %s\nvar %s bool\n", f.ptrVar(), f.TypeName, f.hasVar())
		}
	}
	_, _ = fmt.Fprintf(&sb, "for range r.mapLen(%d) {\nswitch r.key() {\n", len(gti.Fields))
	for _, f := range gti.Fields {
		_, _ = fmt.Fprintf(&sb, "case %d:\n%s", f.Key, f.decodeStmts())
	}
	sb.WriteString("default:\nr.fail()\n}\n}\nif !r.done() {\nreturn false\n}\n")
	for _, f := range gti.Fields {
		if f.Pointer {
			_, _ = fmt.Fprintf(&sb, "if %s {\nif v.%s == nil {\nv.%s = new(%s)\n}\n*v.%s = %s\n}\n",
				f.hasVar(), f.Name, f.Name, f.TypeName, f.Name, f.ptrVar())
		}
	}
	sb.WriteString("*t = v\nreturn true\n")
	return sb.String()
}

// decoderImports returns the packages the decoder of the type refers to.
func decoderImports(gti *GenTypeInfo) []Import {
	var res []Import
	for _, f := range gti.Fields {
		if f.Import != nil && f.usesTypeName() {
			res = append(res, *f.Import)
		}
	}
	return res
}

// decoderRuntime is the source of the reader the generated decoders use. It is written once per file.
const decoderRuntime = `
// cbgReader is a minimal decoder of the canonical integer-key map layout. Once any read fails, ok becomes false
// and all the subsequent reads fail.
type cbgReader struct {
	b       []byte
	ok      bool
	prevKey int // The last read key, -1 before the first key.
}

func cbgNewReader(data []byte) cbgReader {
	return cbgReader{b: data, ok: true, prevKey: -1}
}

func (r *cbgReader) fail() {
	r.ok = false
	r.b = nil
}

// head reads a data item head of the given major type and returns its argument. Any head length is accepted,
// as fxamacker/cbor does by default.
func (r *cbgReader) head(major byte) uint64 {
	if !r.ok || len(r.b) == 0 || r.b[0]&0xe0 != major {
		r.fail()
		return 0
	}
	info := r.b[0] & 0x1f
	arg := r.b[1:]
	var v uint64
	var size int
	switch {
	case info < 24:
		r.b = arg
		return uint64(info)
	case info == 24 && len(arg) >= 1:
		v, size = uint64(arg[0]), 1
	case info == 25 && len(arg) >= 2:
		v, size = uint64(binary.BigEndian.Uint16(arg)), 2
	case info == 26 && len(arg) >= 4:
		v, size = uint64(binary.BigEndian.Uint32(arg)), 4
	case info == 27 && len(arg) >= 8:
		v, size = binary.BigEndian.Uint64(arg), 8
	default: // Truncated input, reserved values and indefinite lengths.
		r.fail()
		return 0
	}
	r.b = arg[size:]
	return v
}

// mapLen reads a definite-length map head and checks that it has no more than maxLen entries.
func (r *cbgReader) mapLen(maxLen uint64) uint64 {
	n := r.head(0xa0)
	if n > maxLen {
		r.fail()
		return 0
	}
	return n
}

// key reads the next map key. Keys must be non-negative integers less than 0xff in strictly ascending order.
// On failure the key 0xff, which matches no field, is returned.
func (r *cbgReader) key() int {
	k := r.head(0x00)
	if !r.ok || k >= math.MaxUint8 || int(k) <= r.prevKey {
		r.fail()
		return math.MaxUint8
	}
	r.prevKey = int(k)
	return int(k)
}

func (r *cbgReader) uint64() uint64 {
	return r.head(0x00)
}

// uintMax reads an unsigned integer not greater than maxV.
func (r *cbgReader) uintMax(maxV uint64) uint64 {
	v := r.head(0x00)
	if v > maxV {
		r.fail()
		return 0
	}
	return v
}

func (r *cbgReader) int64() int64 {
	if !r.ok || len(r.b) == 0 {
		r.fail()
		return 0
	}
	if r.b[0]&0xe0 == 0x20 {
		n := r.head(0x20)
		if n > math.MaxInt64 {
			r.fail()
			return 0
		}
		return -1 - int64(n)
	}
	v := r.head(0x00)
	if v > math.MaxInt64 {
		r.fail()
		return 0
	}
	return int64(v)
}

// intRange reads a signed integer in the range [minV, maxV].
func (r *cbgReader) intRange(minV, maxV int64) int64 {
	v := r.int64()
	if v < minV || v > maxV {
		r.fail()
		return 0
	}
	return v
}

func (r *cbgReader) bool() bool {
	if !r.ok || len(r.b) == 0 {
		r.fail()
		return false
	}
	switch r.b[0] {
	case 0xf5:
		r.b = r.b[1:]
		return true
	case 0xf4:
		r.b = r.b[1:]
		return false
	default:
		r.fail()
		return false
	}
}

// bytes reads a byte string of exactly len(dst) bytes into dst.
func (r *cbgReader) bytes(dst []byte) {
	n := r.head(0x40)
	if !r.ok || n != uint64(len(dst)) || len(r.b) < len(dst) {
		r.fail()
		return
	}
	copy(dst, r.b)
	r.b = r.b[len(dst):]
}

// done reports whether all the reads succeeded and the whole input was consumed.
func (r *cbgReader) done() bool {
	return r.ok && len(r.b) == 0
}
`

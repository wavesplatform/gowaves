package cborgen

import (
	"fmt"
	"go/types"
	"reflect"
)

// FieldKind is the CBOR encoding class of a struct field.
type FieldKind int

const (
	// KindUint is an unsigned fixed-size integer, encoded as major type 0.
	KindUint FieldKind = iota + 1
	// KindInt is a signed fixed-size integer, encoded as major type 0 or 1.
	KindInt
	// KindBool is a boolean, encoded as a simple value.
	KindBool
	// KindByteArray is a fixed-size byte array or a pointer to one, encoded as a byte string.
	KindByteArray
)

func (k FieldKind) String() string {
	switch k {
	case KindUint:
		return "uint"
	case KindInt:
		return "int"
	case KindBool:
		return "bool"
	case KindByteArray:
		return "bytes"
	default:
		return fmt.Sprintf("FieldKind(%d)", int(k))
	}
}

// Field describes a struct field to encode.
type Field struct {
	Name      string     // The Go field name.
	Key       int        // The integer map key.
	OmitEmpty bool       // The field is skipped when it is empty, as fxamacker/cbor does with omitempty.
	Pointer   bool       // The field is a pointer to a byte array (KindByteArray only).
	Kind      FieldKind  // The encoding class.
	Bits      int        // The integer size in bits (KindUint and KindInt only).
	Len       int        // The array length (KindByteArray only).
	Type      types.Type // The field type, the pointer element type for pointer fields.
	TypeName  string     // The Go expression of Type in the generated package.
	Import    *Import    // The package TypeName refers to, nil if it is the generated package or a builtin type.
}

// Omittable reports whether the field may be skipped by the encoder. As fxamacker/cbor does, fixed-size arrays
// (zero-length arrays are rejected by the parser) are never empty, so omitempty has no effect on them.
func (f Field) Omittable() bool {
	if !f.OmitEmpty {
		return false
	}
	return f.Kind != KindByteArray || f.Pointer
}

// MaxFields is the largest supported number of encoded fields of a struct. The map head of up to MaxFields
// entries is a single byte, which the generated encoders write first and then patch with the number of the
// written fields.
const MaxFields = 23

// Import is a package the generated code refers to.
type Import struct {
	Name    string
	PkgPath string
}

// GenTypeInfo describes a struct type to generate the encoder and the decoder for.
type GenTypeInfo struct {
	Name   string
	Fields []Field
}

// MandatoryFieldCount returns the number of fields the encoder always writes.
func (gti *GenTypeInfo) MandatoryFieldCount() int {
	n := 0
	for _, f := range gti.Fields {
		if !f.Omittable() {
			n++
		}
	}
	return n
}

// ParseTypeInfo builds the type info for the named struct type. It is a go/types based fork of the upstream
// reflection based ParseTypeInfo. Every exported field must be tagged with `cbor:"N,keyasint[,omitempty]"` or
// `cbor:"-"`, the keys must be unique and declared in strictly ascending order, because the encoder writes the
// fields in the declaration order and the decoder accepts the keys only in ascending order.
func ParseTypeInfo(named *types.Named) (*GenTypeInfo, error) {
	if named.TypeParams().Len() > 0 {
		return nil, fmt.Errorf("type %s: generic types are not supported", named.Obj().Name())
	}
	st, ok := named.Underlying().(*types.Struct)
	if !ok {
		return nil, fmt.Errorf("type %s: not a struct", named.Obj().Name())
	}
	pkg := named.Obj().Pkg()
	name := named.Obj().Name()
	out := &GenTypeInfo{Name: name}
	qualifier := func(p *types.Package) string {
		if p == pkg {
			return ""
		}
		return p.Name()
	}
	fields, err := parseFields(st, name, qualifier)
	if err != nil {
		return nil, err
	}
	out.Fields = fields
	if len(out.Fields) == 0 {
		return nil, fmt.Errorf("type %s: no fields to encode", name)
	}
	if len(out.Fields) > MaxFields {
		return nil, fmt.Errorf("type %s: %d fields to encode, at most %d are supported", name, len(out.Fields),
			MaxFields)
	}
	return out, nil
}

// parseFields parses the encoded fields of the struct in the declaration order.
func parseFields(st *types.Struct, name string, qualifier types.Qualifier) ([]Field, error) {
	var fields []Field
	prevKey := -1
	for i := range st.NumFields() {
		v := st.Field(i)
		if v.Embedded() {
			return nil, fmt.Errorf("type %s: embedded field %s is not supported", name, v.Name())
		}
		if !v.Exported() {
			if err := checkUnexportedField(v, st.Tag(i)); err != nil {
				return nil, fmt.Errorf("type %s: %w", name, err)
			}
			continue // fxamacker/cbor ignores unexported fields.
		}
		tag, err := ParseStructTag(reflect.StructTag(st.Tag(i)))
		if err != nil {
			return nil, fmt.Errorf("type %s: field %s: %w", name, v.Name(), err)
		}
		if tag.Skip {
			continue
		}
		if tag.Key <= prevKey {
			return nil, fmt.Errorf("type %s: field %s: key %d must be greater than the previous key %d",
				name, v.Name(), tag.Key, prevKey)
		}
		prevKey = tag.Key
		f, err := parseField(v, tag, qualifier)
		if err != nil {
			return nil, fmt.Errorf("type %s: %w", name, err)
		}
		fields = append(fields, f)
	}
	return fields, nil
}

// checkUnexportedField rejects unexported fields with a cbor tag. fxamacker/cbor ignores unexported fields, except
// the special `_` field with the toarray option, which switches the struct to the array encoding the generator
// doesn't support.
func checkUnexportedField(v *types.Var, tag string) error {
	if _, tagged := reflect.StructTag(tag).Lookup("cbor"); tagged {
		return fmt.Errorf("unexported field %s with a cbor tag is not supported", v.Name())
	}
	return nil
}

func parseField(v *types.Var, tag Tag, qualifier types.Qualifier) (Field, error) {
	f := Field{Name: v.Name(), Key: tag.Key, OmitEmpty: tag.OmitEmpty}
	t := v.Type()
	if p, ok := types.Unalias(t).(*types.Pointer); ok {
		if !tag.OmitEmpty {
			// fxamacker/cbor encodes a nil pointer as null, which the generator doesn't support.
			return Field{}, fmt.Errorf("field %s: pointer fields must have the %q option", v.Name(), tagOmitEmpty)
		}
		f.Pointer = true
		t = p.Elem()
	}
	if hasMethod(t, "MarshalCBOR") || hasMethod(t, "UnmarshalCBOR") {
		return Field{}, fmt.Errorf("field %s: type %s implements a custom CBOR (un)marshaler", v.Name(), t)
	}
	f.Type = t
	f.TypeName = types.TypeString(t, func(p *types.Package) string {
		name := qualifier(p)
		if name != "" {
			f.Import = &Import{Name: name, PkgPath: p.Path()}
		}
		return name
	})
	switch u := t.Underlying().(type) {
	case *types.Basic:
		if f.Pointer {
			return Field{}, fmt.Errorf("field %s: pointers are supported only to byte arrays", v.Name())
		}
		kind, bits, ok := basicKind(u)
		if !ok {
			return Field{}, fmt.Errorf("field %s: unsupported type %s", v.Name(), t)
		}
		f.Kind, f.Bits = kind, bits
	case *types.Array:
		if !isByte(u.Elem()) {
			return Field{}, fmt.Errorf("field %s: unsupported array type %s, only byte arrays are supported",
				v.Name(), t)
		}
		if u.Len() == 0 {
			return Field{}, fmt.Errorf("field %s: zero-length arrays are not supported", v.Name())
		}
		f.Kind, f.Len = KindByteArray, int(u.Len())
	default:
		return Field{}, fmt.Errorf("field %s: unsupported type %s", v.Name(), t)
	}
	return f, nil
}

func basicKind(b *types.Basic) (FieldKind, int, bool) {
	switch b.Kind() { //nolint:exhaustive // Only fixed-size integers and booleans are supported.
	case types.Bool:
		return KindBool, 0, true
	case types.Uint8:
		return KindUint, 8, true //nolint:mnd // Integer size in bits.
	case types.Uint16:
		return KindUint, 16, true //nolint:mnd // Integer size in bits.
	case types.Uint32:
		return KindUint, 32, true //nolint:mnd // Integer size in bits.
	case types.Uint64:
		return KindUint, 64, true //nolint:mnd // Integer size in bits.
	case types.Int8:
		return KindInt, 8, true //nolint:mnd // Integer size in bits.
	case types.Int16:
		return KindInt, 16, true //nolint:mnd // Integer size in bits.
	case types.Int32:
		return KindInt, 32, true //nolint:mnd // Integer size in bits.
	case types.Int64:
		return KindInt, 64, true //nolint:mnd // Integer size in bits.
	default: // Platform dependent integers, floats, strings, complex numbers and untyped values.
		return 0, 0, false
	}
}

// isByte reports whether t is the predeclared byte (uint8) type or an alias of it. Defined types with the byte
// underlying type are rejected, because slices of them are not assignable to []byte in the generated code.
func isByte(t types.Type) bool {
	b, ok := types.Unalias(t).(*types.Basic)
	return ok && b.Kind() == types.Uint8
}

func hasMethod(t types.Type, name string) bool {
	obj, _, _ := types.LookupFieldOrMethod(types.NewPointer(t), true, nil, name)
	_, ok := obj.(*types.Func)
	return ok
}

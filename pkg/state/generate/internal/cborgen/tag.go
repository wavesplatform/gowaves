package cborgen

import (
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
)

const (
	// TagName is the struct tag key the generator reads, the one fxamacker/cbor uses.
	TagName = "cbor"

	// MaxKey is the largest supported integer map key. Keys fit in a byte, the value math.MaxUint8 is reserved
	// by the generated decoders as an invalid key marker.
	MaxKey = 254

	tagSkip      = "-"
	tagKeyAsInt  = "keyasint"
	tagOmitEmpty = "omitempty"
)

var errNoTag = errors.New("missing cbor tag")

// Tag is a parsed `cbor:"N,keyasint[,omitempty]"` struct tag.
type Tag struct {
	Skip      bool // The field is tagged with "-" and is not encoded.
	Key       int  // The integer map key.
	OmitEmpty bool // The field is not encoded when it is empty.
}

// ParseStructTag parses the cbor tag of the given struct field tag. Fields without a cbor tag are rejected,
// because fxamacker/cbor encodes them with string keys, which the generator doesn't support.
func ParseStructTag(st reflect.StructTag) (Tag, error) {
	v, ok := st.Lookup(TagName)
	if !ok {
		return Tag{}, errNoTag
	}
	return parseTag(v)
}

// parseTag parses the value of a cbor tag, it is a fork of the upstream tagparse that accepts only integer keys.
func parseTag(v string) (Tag, error) {
	if v == tagSkip {
		return Tag{Skip: true}, nil
	}
	name, opts, _ := strings.Cut(v, ",")
	if name == "" {
		return Tag{}, fmt.Errorf("cbor tag %q: missing key", v)
	}
	key, err := strconv.Atoi(name)
	if err != nil {
		return Tag{}, fmt.Errorf("cbor tag %q: key %q is not an integer, string keys are not supported", v, name)
	}
	if key < 0 || key > MaxKey {
		return Tag{}, fmt.Errorf("cbor tag %q: key %d is out of range [0, %d]", v, key, MaxKey)
	}
	if name != strconv.Itoa(key) {
		return Tag{}, fmt.Errorf("cbor tag %q: key %q is not in canonical form", v, name)
	}
	t := Tag{Key: key}
	keyAsInt, omitEmpty, err := parseOptions(v, opts)
	if err != nil {
		return Tag{}, err
	}
	if !keyAsInt {
		return Tag{}, fmt.Errorf("cbor tag %q: option %q is required, string keys are not supported", v, tagKeyAsInt)
	}
	t.OmitEmpty = omitEmpty
	return t, nil
}

// parseOptions parses the comma separated options of the cbor tag v.
func parseOptions(v, opts string) (bool, bool, error) {
	var keyAsInt, omitEmpty bool
	if opts == "" {
		return false, false, nil
	}
	for opt := range strings.SplitSeq(opts, ",") {
		var dup bool
		switch opt {
		case tagKeyAsInt:
			dup, keyAsInt = keyAsInt, true
		case tagOmitEmpty:
			dup, omitEmpty = omitEmpty, true
		default:
			return false, false, fmt.Errorf("cbor tag %q: unsupported option %q", v, opt)
		}
		if dup {
			return false, false, fmt.Errorf("cbor tag %q: duplicate option %q", v, opt)
		}
	}
	return keyAsInt, omitEmpty, nil
}

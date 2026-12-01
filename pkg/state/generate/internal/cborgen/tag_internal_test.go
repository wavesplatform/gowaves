package cborgen

import (
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseTag(t *testing.T) {
	for _, test := range []struct {
		tag string
		exp Tag
	}{
		{"-", Tag{Skip: true}},
		{"0,keyasint", Tag{Key: 0}},
		{"7,keyasint", Tag{Key: 7}},
		{"254,keyasint", Tag{Key: MaxKey}},
		{"3,keyasint,omitempty", Tag{Key: 3, OmitEmpty: true}},
		{"3,omitempty,keyasint", Tag{Key: 3, OmitEmpty: true}},
	} {
		t.Run(test.tag, func(t *testing.T) {
			tag, err := parseTag(test.tag)
			require.NoError(t, err)
			assert.Equal(t, test.exp, tag)
		})
	}
}

func TestParseTagErrors(t *testing.T) {
	for _, test := range []struct {
		tag    string
		errMsg string
	}{
		{"", "missing key"},
		{",keyasint", "missing key"},
		{"name", "not an integer"},
		{"name,keyasint", "not an integer"},
		{"1", "option \"keyasint\" is required"},
		{"1,omitempty", "option \"keyasint\" is required"},
		{"-1,keyasint", "out of range"},
		{"255,keyasint", "out of range"},
		{"1000000000000000000000,keyasint", "not an integer"},
		{"01,keyasint", "not in canonical form"},
		{"+1,keyasint", "not in canonical form"},
		{"1,keyasint,keyasint", "duplicate option \"keyasint\""},
		{"1,keyasint,omitempty,omitempty", "duplicate option \"omitempty\""},
		{"1,keyasint,omitzero", "unsupported option \"omitzero\""},
		{"1,keyasint,toarray", "unsupported option \"toarray\""},
		{"1,keyasint,", "unsupported option \"\""},
		{"1, keyasint", "unsupported option \" keyasint\""},
		{"-,keyasint", "not an integer"},
	} {
		t.Run(test.tag, func(t *testing.T) {
			_, err := parseTag(test.tag)
			require.Error(t, err)
			assert.ErrorContains(t, err, test.errMsg)
		})
	}
}

func TestParseStructTag(t *testing.T) {
	tag, err := ParseStructTag(`json:"x" cbor:"2,keyasint,omitempty"`)
	require.NoError(t, err)
	assert.Equal(t, Tag{Key: 2, OmitEmpty: true}, tag)

	_, err = ParseStructTag(`json:"x"`)
	require.ErrorIs(t, err, errNoTag)

	_, err = ParseStructTag(reflect.StructTag(""))
	require.ErrorIs(t, err, errNoTag)

	_, err = ParseStructTag(`cbor:""`)
	require.ErrorContains(t, err, "missing key")
}

package internal

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRemoveVersionFromString(t *testing.T) {
	for _, test := range []struct {
		in, out string
	}{
		{"Foo", "Foo"},
		{"FooV1", "Foo"},
		{"FooV5", "Foo"},
		{"FooV9", "Foo"},
		{"FooV10", "Foo"},
		{"ScriptTransferV3", "ScriptTransfer"},
		{"FooV", "FooV"},
		{"FooV0", "FooV0"},
		{"FooV99", "FooV99"},
		{"FooVx", "FooVx"},
		{"V1", "V1"},
	} {
		assert.Equal(t, test.out, removeVersionFromString(test.in), test.in)
	}
}

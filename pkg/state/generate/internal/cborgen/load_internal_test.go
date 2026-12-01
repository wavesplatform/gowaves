package cborgen

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const recordsDir = "testdata/records"

func TestLoad(t *testing.T) {
	pkg, err := Load(recordsDir, "", []string{"record"})
	require.NoError(t, err)
	assert.Equal(t, "records", pkg.Name)
	assert.Equal(t, "github.com/wavesplatform/gowaves/pkg/state/generate/internal/cborgen/testdata/records",
		pkg.PkgPath)
	require.Len(t, pkg.TypeInfos, 1)
	gti := pkg.TypeInfos[0]
	assert.Equal(t, "record", gti.Name)
	assert.Equal(t, "{0: Amount, 1: Delta?, 2: Status, 3: Key, 5: ID?, 6: Flag?}", layout(gti))
	assert.Equal(t, "crypto.PublicKey", gti.Fields[3].TypeName)
	assert.Equal(t, "crypto.Digest", gti.Fields[4].TypeName)
	assert.Equal(t, "status", gti.Fields[2].TypeName)
	assert.Nil(t, gti.Fields[2].Import)
	assert.Equal(t, &Import{Name: "crypto", PkgPath: "github.com/wavesplatform/gowaves/pkg/crypto"},
		gti.Fields[4].Import)
}

func TestLoadIgnoresBrokenOutput(t *testing.T) {
	// The output file is replaced while loading, so a broken generated file doesn't break the generator.
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/tmp\n\ngo 1.27\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "records.go"), []byte(`package records

type record struct {
	Amount uint64 `+"`cbor:\"0,keyasint\"`"+`
}

var _ = (&record{}).appendCBOR
`), 0o600))
	out := filepath.Join(dir, "cbor_gen.go")
	require.NoError(t, os.WriteFile(out, []byte("package records\n\nthis is not Go\n"), 0o600))
	pkg, err := Load(dir, out, []string{"record"})
	require.NoError(t, err)
	require.Len(t, pkg.TypeInfos, 1)
	assert.Equal(t, "{0: Amount}", layout(pkg.TypeInfos[0]))

	_, err = Load(dir, "", []string{"record"})
	require.ErrorContains(t, err, "cbor_gen.go")
}

func TestLoadErrors(t *testing.T) {
	for _, test := range []struct {
		name   string
		dir    string
		types  []string
		errMsg string
	}{
		{"no types", recordsDir, nil, "no types to generate"},
		{"missing type", recordsDir, []string{"missing"}, "type missing not found"},
		{"duplicate type", recordsDir, []string{"record", "record"}, "listed more than once"},
		{"alias", recordsDir, []string{"alias"}, "alias is not a defined type"},
		{"constant", recordsDir, []string{"notAType"}, "notAType is not a defined type"},
		{"invalid record", recordsDir, []string{"badRecord"}, "key 0 must be greater than the previous key 1"},
		{"missing dir", filepath.Join(recordsDir, "missing"), []string{"record"}, "failed to load package"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := Load(test.dir, "", test.types)
			require.Error(t, err)
			assert.ErrorContains(t, err, test.errMsg)
		})
	}
}

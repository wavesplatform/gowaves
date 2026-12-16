package dcap_test

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto/dcap"
)

func TestParseDstackMrConfigFixtures(t *testing.T) {
	for _, tc := range []struct {
		path    string
		compose string
		kms     string
	}{
		{"dstack-v3/a.mr-config.json", "a9f41f87d4e170e377c3b11d63d30ec41491d074279d6ecd891de0036b5871d1",
			"3059301306072a8648ce3d020106082a8648ce3d03010703420004e8e325a477b0bf22800dc927a46c68638938d283fe73d1f9" +
				"028eeac7028193f3470122193875f598b7addc503e534712ab437b4120776bbac32ddf8897f844ee"},
		{"dstack-v3/b.mr-config.json", "a9f41f87d4e170e377c3b11d63d30ec41491d074279d6ecd891de0036b5871d1",
			"3059301306072a8648ce3d020106082a8648ce3d03010703420004e8e325a477b0bf22800dc927a46c68638938d283fe73d1f9" +
				"028eeac7028193f3470122193875f598b7addc503e534712ab437b4120776bbac32ddf8897f844ee"},
		{"devnet/mr-config.json", strings.Repeat("01", 32), "02"},
	} {
		doc, err := os.ReadFile(filepath.Join("testdata", "hearth", tc.path))
		require.NoError(t, err)
		compose, kms, err := dcap.ParseDstackMrConfig(doc)
		require.NoError(t, err, tc.path)
		assert.Equal(t, tc.compose, hex.EncodeToString(compose), tc.path)
		assert.Equal(t, tc.kms, hex.EncodeToString(kms), tc.path)
	}
}

// mrConfig builds an MR config document from the members of devnet/mr-config.json, replacing members by raw JSON
// values and dropping the members whose replacement is empty.
func mrConfig(over map[string]string) []byte {
	names := []string{"app_id", "compose_hash", "init_script_hashes", "instance_id", "key_provider",
		"key_provider_id", "version"}
	values := map[string]string{
		"app_id": `"devnet"`, "compose_hash": `"` + strings.Repeat("01", 32) + `"`, "init_script_hashes": `[]`,
		"instance_id": `"devnet"`, "key_provider": `"kms"`, "key_provider_id": `"02"`, "version": `3`,
	}
	for k, v := range over {
		if _, ok := values[k]; !ok {
			names = append(names, k)
		}
		values[k] = v
	}
	parts := make([]string, 0, len(names))
	for _, n := range names {
		if v := values[n]; v != "" {
			parts = append(parts, `"`+n+`":`+v)
		}
	}
	return []byte("{" + strings.Join(parts, ",") + "}")
}

func TestParseDstackMrConfigAccepted(t *testing.T) {
	for _, tc := range []struct {
		name    string
		over    map[string]string
		compose string
		kms     string
	}{
		{"devnet", nil, strings.Repeat("01", 32), "02"},
		{"upper-case hex", map[string]string{"compose_hash": `"` + strings.Repeat("AB", 32) + `"`,
			"key_provider_id": `"0A0b"`}, strings.Repeat("ab", 32), "0a0b"},
		{"empty strings", map[string]string{"app_id": `""`, "instance_id": `""`, "key_provider": `""`},
			strings.Repeat("01", 32), "02"},
		{"whitespace", map[string]string{"init_script_hashes": "[ \n ]"}, strings.Repeat("01", 32), "02"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			compose, kms, err := dcap.ParseDstackMrConfig(mrConfig(tc.over))
			require.NoError(t, err)
			assert.Equal(t, tc.compose, hex.EncodeToString(compose))
			assert.Equal(t, tc.kms, hex.EncodeToString(kms))
		})
	}
}

func TestParseDstackMrConfigRejected(t *testing.T) {
	for _, tc := range []struct {
		name string
		over map[string]string
		err  string
	}{
		{"six members", map[string]string{"app_id": ""}, "expected a dstack MR config object with seven fields"},
		{"eight members", map[string]string{"extra": `1`}, "expected a dstack MR config object with seven fields"},
		{"seven members, one unknown", map[string]string{"app_id": "", "extra": `"devnet"`}, "invalid DCAP app_id"},
		{"version 2", map[string]string{"version": `2`}, "unsupported dstack MR config version"},
		{"version 4", map[string]string{"version": `4`}, "unsupported dstack MR config version"},
		{"version 3.0", map[string]string{"version": `3.0`}, "invalid DCAP version"},
		{"version string", map[string]string{"version": `"3"`}, "invalid DCAP version"},
		{"version null", map[string]string{"version": `null`}, "invalid DCAP version"},
		{"app_id number", map[string]string{"app_id": `1`}, "invalid DCAP app_id"},
		{"instance_id null", map[string]string{"instance_id": `null`}, "invalid DCAP instance_id"},
		{"key_provider array", map[string]string{"key_provider": `["kms"]`}, "invalid DCAP key_provider"},
		{"init_script_hashes not empty", map[string]string{"init_script_hashes": `["00"]`},
			"expected empty dstack init_script_hashes"},
		{"init_script_hashes object", map[string]string{"init_script_hashes": `{}`},
			"expected empty dstack init_script_hashes"},
		{"init_script_hashes null", map[string]string{"init_script_hashes": `null`},
			"expected empty dstack init_script_hashes"},
		{"compose_hash 31 bytes", map[string]string{"compose_hash": `"` + strings.Repeat("01", 31) + `"`},
			"invalid dstack compose hash"},
		{"compose_hash 33 bytes", map[string]string{"compose_hash": `"` + strings.Repeat("01", 33) + `"`},
			"invalid dstack compose hash"},
		{"compose_hash odd", map[string]string{"compose_hash": `"` + strings.Repeat("01", 32) + `0"`},
			"invalid DCAP compose_hash"},
		{"compose_hash not hex", map[string]string{"compose_hash": `"` + strings.Repeat("0g", 32) + `"`},
			"invalid DCAP compose_hash"},
		{"compose_hash prefix", map[string]string{"compose_hash": `"0x` + strings.Repeat("01", 31) + `"`},
			"invalid DCAP compose_hash"},
		{"compose_hash empty", map[string]string{"compose_hash": `""`}, "invalid dstack compose hash"},
		{"key_provider_id empty", map[string]string{"key_provider_id": `""`}, "invalid dstack key provider ID"},
		{"key_provider_id odd", map[string]string{"key_provider_id": `"021"`}, "invalid DCAP key_provider_id"},
		{"key_provider_id null", map[string]string{"key_provider_id": `null`}, "invalid DCAP key_provider_id"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := dcap.ParseDstackMrConfig(mrConfig(tc.over))
			assert.EqualError(t, err, tc.err)
		})
	}
}

func TestParseDstackMrConfigInvalidDocument(t *testing.T) {
	good := string(mrConfig(nil))
	for _, in := range []string{
		"", " ", "null", "[]", "3", "[" + good + "]", good + good, good + ",",
		strings.Replace(good, `"version":3`, `"version":3,"version":3`, 1)[:len(good)+12],
		strings.Replace(good, `"app_id":"devnet",`, `"app_id":"devnet","app_id":"devnet",`, 1),
		"\ufeff" + good, strings.Replace(good, `"devnet"`, "\"dev\xffnet\"", 1),
	} {
		_, _, err := dcap.ParseDstackMrConfig([]byte(in))
		assert.Error(t, err, "%q", in)
	}
}

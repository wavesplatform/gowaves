package dcap

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func readTestdata(t testing.TB, elem ...string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(append([]string{"testdata"}, elem...)...))
	require.NoError(t, err)
	return data
}

func millis(t *testing.T, s string) int64 {
	t.Helper()
	tm, err := time.Parse(time.RFC3339, s)
	require.NoError(t, err)
	return tm.UnixMilli()
}

// signedObject returns the signed object that an Intel PCS response holds under the given member.
func signedObject(t testing.TB, name string, elem ...string) *jsonValue {
	t.Helper()
	v, err := parseJSON(readTestdata(t, elem...))
	require.NoError(t, err)
	inner := v.get(name)
	require.True(t, inner.isObject())
	return inner
}

func TestCollateralMetadataTestnetTCBInfo(t *testing.T) {
	v := signedObject(t, "tcbInfo", "dcap", "testnet-tcb-info-b0c06f000000.json")
	m, err := collateralMetadata(CollateralTDXTCBInfo, v)
	require.NoError(t, err)
	assert.Equal(t, "b0c06f000000", hex.EncodeToString(m.FMSPC))
	assert.Equal(t, int64(20), m.EvaluationNumber)
	assert.Equal(t, millis(t, "2026-10-14T05:08:51Z"), m.IssueDate)
	assert.Equal(t, millis(t, "2026-11-13T05:08:51Z"), m.NextUpdate)

	_, err = collateralMetadata(CollateralTDQEIdentity, v)
	assert.Error(t, err)
}

func TestCollateralMetadataTestnetQEIdentity(t *testing.T) {
	v := signedObject(t, "enclaveIdentity", "dcap", "testnet-qe-identity.json")
	m, err := collateralMetadata(CollateralTDQEIdentity, v)
	require.NoError(t, err)
	assert.NotNil(t, m.FMSPC)
	assert.Empty(t, m.FMSPC)
	assert.Equal(t, int64(20), m.EvaluationNumber)
	assert.Equal(t, millis(t, "2026-10-14T04:33:08Z"), m.IssueDate)
	assert.Equal(t, millis(t, "2026-11-13T04:33:08Z"), m.NextUpdate)

	_, err = collateralMetadata(CollateralTDXTCBInfo, v)
	assert.Error(t, err)
}

func TestCollateralMetadataTestnetSGXQEIdentityRejected(t *testing.T) {
	// QeIdentityTest "rejects the identity of an SGX Quoting Enclave": the SGX QE identity has the id "QE".
	text := string(readTestdata(t, "dcap", "testnet-qe-identity.json"))
	sgx := strings.Replace(text, `"TD_QE"`, `"QE"`, 1)
	require.NotEqual(t, text, sgx)
	v, err := parseJSON([]byte(sgx))
	require.NoError(t, err)
	inner := v.get("enclaveIdentity")
	require.True(t, inner.isObject())
	_, err = collateralMetadata(CollateralTDQEIdentity, inner)
	assert.Error(t, err)
}

func TestCollateralMetadataSGXRejected(t *testing.T) {
	v := signedObject(t, "tcbInfo", "dcap", "tcb_info_v3_sgx.json")
	require.Equal(t, "SGX", v.get("id").text)
	for _, kind := range []int64{CollateralTDXTCBInfo, CollateralTDQEIdentity} {
		_, err := collateralMetadata(kind, v)
		assert.Error(t, err)
	}
}

func TestParseCollateralMetadataBodies(t *testing.T) {
	m, err := ParseCollateralMetadata(CollateralTDXTCBInfo, readTestdata(t, "hearth", "pcs-test-tcb-info.body.json"))
	require.NoError(t, err)
	assert.Equal(t, "b0c06f000000", hex.EncodeToString(m.FMSPC))
	assert.Equal(t, int64(20), m.EvaluationNumber)
	assert.Equal(t, millis(t, "2026-11-23T00:00:00Z"), m.IssueDate)
	assert.Equal(t, millis(t, "2026-12-23T00:00:00Z"), m.NextUpdate)

	qe := readTestdata(t, "hearth", "intel-qe-identity.body.json")
	m, err = ParseCollateralMetadata(CollateralTDQEIdentity, qe)
	require.NoError(t, err)
	assert.Empty(t, m.FMSPC)
	assert.Equal(t, int64(16), m.EvaluationNumber)
	assert.Equal(t, millis(t, "2024-09-10T06:27:30Z"), m.IssueDate)
	assert.Equal(t, millis(t, "2024-10-10T06:27:30Z"), m.NextUpdate)

	// An SGX QE identity has the id "QE".
	sgx := strings.Replace(string(qe), `"id":"TD_QE"`, `"id":"QE"`, 1)
	require.NotEqual(t, string(qe), sgx)
	_, err = ParseCollateralMetadata(CollateralTDQEIdentity, []byte(sgx))
	assert.Error(t, err)
}

// collateralDoc builds a collateral body from default members, replacing members by raw JSON values and
// dropping the members whose replacement is empty.
func collateralDoc(kind int64, over map[string]string) []byte {
	names := []string{"id", "version", "issueDate", "nextUpdate", "fmspc", "tcbEvaluationDataNumber"}
	values := map[string]string{
		"id": `"TDX"`, "version": `3`, "issueDate": `"2026-10-14T05:08:51Z"`, "nextUpdate": `"2026-11-13T05:08:51Z"`,
		"fmspc": `"b0c06f000000"`, "tcbEvaluationDataNumber": `20`,
	}
	if kind == CollateralTDQEIdentity {
		values["id"], values["version"] = `"TD_QE"`, `2`
		delete(values, "fmspc")
	}
	for k, v := range over {
		if !slices.Contains(names, k) {
			names = append(names, k)
		}
		values[k] = v
	}
	var sb strings.Builder
	sb.WriteString("{")
	first := true
	for _, n := range names {
		v, ok := values[n]
		if !ok || v == "" {
			continue
		}
		if !first {
			sb.WriteString(",")
		}
		first = false
		sb.WriteString(`"` + n + `":` + v)
	}
	sb.WriteString("}")
	return []byte(sb.String())
}

func TestParseCollateralMetadataAccepted(t *testing.T) {
	for _, tc := range []struct {
		name   string
		kind   int64
		over   map[string]string
		fmspc  string
		number int64
		issue  int64
		expiry int64
	}{
		{"tdx", CollateralTDXTCBInfo, nil, "b0c06f000000", 20, 1791954531000, 1794546531000},
		{"qe", CollateralTDQEIdentity, nil, "", 20, 1791954531000, 1794546531000},
		{"upper-case fmspc", CollateralTDXTCBInfo, map[string]string{"fmspc": `"B0C06F00000A"`}, "b0c06f00000a", 20,
			1791954531000, 1794546531000},
		{"qe ignores fmspc", CollateralTDQEIdentity, map[string]string{"fmspc": `"xyz"`}, "", 20,
			1791954531000, 1794546531000},
		{"extra members", CollateralTDXTCBInfo, map[string]string{"tcbLevels": `[{}]`, "x": `null`}, "b0c06f000000",
			20, 1791954531000, 1794546531000},
		{"number zero", CollateralTDXTCBInfo, map[string]string{"tcbEvaluationDataNumber": `0`}, "b0c06f000000", 0,
			1791954531000, 1794546531000},
		{"number minus zero", CollateralTDXTCBInfo, map[string]string{"tcbEvaluationDataNumber": `-0`},
			"b0c06f000000", 0, 1791954531000, 1794546531000},
		{"number max int64", CollateralTDXTCBInfo,
			map[string]string{"tcbEvaluationDataNumber": `9223372036854775807`}, "b0c06f000000",
			9223372036854775807, 1791954531000, 1794546531000},
		{"equal dates", CollateralTDXTCBInfo, map[string]string{"nextUpdate": `"2026-10-14T05:08:51Z"`},
			"b0c06f000000", 20, 1791954531000, 1791954531000},
		{"offsets", CollateralTDXTCBInfo, map[string]string{
			"issueDate": `"2026-10-14T06:08:51+01:00"`, "nextUpdate": `"2026-10-14t05:08:51.999z"`,
		}, "b0c06f000000", 20, 1791954531000, 1791954531999},
		{"escaped strings", CollateralTDXTCBInfo, map[string]string{
			"id": `"\u0054DX"`, "fmspc": `"b0c06f00000\u0030"`, "issueDate": `"2026-10-14T05:08:51\u005a"`,
		}, "b0c06f000000", 20, 1791954531000, 1794546531000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, err := ParseCollateralMetadata(tc.kind, collateralDoc(tc.kind, tc.over))
			require.NoError(t, err)
			assert.Equal(t, tc.fmspc, hex.EncodeToString(m.FMSPC))
			assert.NotNil(t, m.FMSPC)
			assert.Equal(t, tc.number, m.EvaluationNumber)
			assert.Equal(t, tc.issue, m.IssueDate)
			assert.Equal(t, tc.expiry, m.NextUpdate)
		})
	}
}

func TestParseCollateralMetadataRejected(t *testing.T) {
	for _, tc := range []struct {
		name string
		kind int64
		over map[string]string
		err  string
	}{
		{"kind 2", 2, nil, "unsupported DCAP collateral profile"},
		{"kind -1", -1, nil, "unsupported DCAP collateral profile"},
		{"kind 1 for tdx", CollateralTDQEIdentity, map[string]string{"id": `"TDX"`, "version": `3`},
			"unsupported DCAP collateral profile"},
		{"kind 0 for qe", CollateralTDXTCBInfo, map[string]string{"id": `"TD_QE"`, "version": `2`},
			"unsupported DCAP collateral profile"},
		{"sgx", CollateralTDXTCBInfo, map[string]string{"id": `"SGX"`}, "unsupported DCAP collateral profile"},
		{"lower-case id", CollateralTDXTCBInfo, map[string]string{"id": `"tdx"`},
			"unsupported DCAP collateral profile"},
		{"id with space", CollateralTDXTCBInfo, map[string]string{"id": `"TDX "`},
			"unsupported DCAP collateral profile"},
		{"id missing", CollateralTDXTCBInfo, map[string]string{"id": ""}, "invalid DCAP id"},
		{"id null", CollateralTDXTCBInfo, map[string]string{"id": `null`}, "invalid DCAP id"},
		{"id number", CollateralTDXTCBInfo, map[string]string{"id": `3`}, "invalid DCAP id"},
		{"tdx version 2", CollateralTDXTCBInfo, map[string]string{"version": `2`},
			"unsupported DCAP collateral profile"},
		{"tdx version 4", CollateralTDXTCBInfo, map[string]string{"version": `4`},
			"unsupported DCAP collateral profile"},
		{"qe version 3", CollateralTDQEIdentity, map[string]string{"version": `3`},
			"unsupported DCAP collateral profile"},
		{"version 3.0", CollateralTDXTCBInfo, map[string]string{"version": `3.0`}, "invalid DCAP version"},
		{"version 3e0", CollateralTDXTCBInfo, map[string]string{"version": `3e0`}, "invalid DCAP version"},
		{"version string", CollateralTDXTCBInfo, map[string]string{"version": `"3"`}, "invalid DCAP version"},
		{"version too large", CollateralTDXTCBInfo, map[string]string{"version": `18446744073709551619`},
			"invalid DCAP version"},
		{"version missing", CollateralTDXTCBInfo, map[string]string{"version": ""}, "invalid DCAP version"},
		{"fmspc missing", CollateralTDXTCBInfo, map[string]string{"fmspc": ""}, "invalid DCAP fmspc"},
		{"fmspc null", CollateralTDXTCBInfo, map[string]string{"fmspc": `null`}, "invalid DCAP fmspc"},
		{"fmspc short", CollateralTDXTCBInfo, map[string]string{"fmspc": `"b0c06f00000"`}, "invalid DCAP FMSPC"},
		{"fmspc long", CollateralTDXTCBInfo, map[string]string{"fmspc": `"b0c06f0000000"`}, "invalid DCAP FMSPC"},
		{"fmspc 14 digits", CollateralTDXTCBInfo, map[string]string{"fmspc": `"b0c06f00000000"`}, "invalid DCAP FMSPC"},
		{"fmspc not hex", CollateralTDXTCBInfo, map[string]string{"fmspc": `"b0c06f00000g"`}, "invalid DCAP FMSPC"},
		{"fmspc non-ASCII", CollateralTDXTCBInfo, map[string]string{"fmspc": "\"b0c06f00000\u00e9\""},
			"invalid DCAP FMSPC"},
		{"fmspc number", CollateralTDXTCBInfo, map[string]string{"fmspc": `123456789012`}, "invalid DCAP fmspc"},
		{"number negative", CollateralTDXTCBInfo, map[string]string{"tcbEvaluationDataNumber": `-1`},
			"invalid DCAP evaluation number"},
		{"number above int64", CollateralTDXTCBInfo,
			map[string]string{"tcbEvaluationDataNumber": `9223372036854775808`},
			"invalid DCAP tcbEvaluationDataNumber"},
		{"number 20.0", CollateralTDXTCBInfo, map[string]string{"tcbEvaluationDataNumber": `20.0`},
			"invalid DCAP tcbEvaluationDataNumber"},
		{"number string", CollateralTDXTCBInfo, map[string]string{"tcbEvaluationDataNumber": `"20"`},
			"invalid DCAP tcbEvaluationDataNumber"},
		{"number missing", CollateralTDXTCBInfo, map[string]string{"tcbEvaluationDataNumber": ""},
			"invalid DCAP tcbEvaluationDataNumber"},
		{"issue missing", CollateralTDXTCBInfo, map[string]string{"issueDate": ""}, "invalid DCAP issueDate"},
		{"expiry missing", CollateralTDQEIdentity, map[string]string{"nextUpdate": ""}, "invalid DCAP nextUpdate"},
		{"issue number", CollateralTDXTCBInfo, map[string]string{"issueDate": `1791954531000`},
			"invalid DCAP issueDate"},
		{"issue bad", CollateralTDXTCBInfo, map[string]string{"issueDate": `"2026-10-14T05:08:51"`},
			"invalid DCAP collateral JSON or timestamp: issueDate: invalid ISO-8601 instant"},
		{"expiry bad", CollateralTDXTCBInfo, map[string]string{"nextUpdate": `"2026-11-13T05:08:51+01"`},
			"invalid DCAP collateral JSON or timestamp: nextUpdate: invalid ISO-8601 instant"},
		{"issue after expiry", CollateralTDXTCBInfo, map[string]string{"issueDate": `"2026-11-13T05:08:51.001Z"`,
			"nextUpdate": `"2026-11-13T05:08:51Z"`}, "invalid DCAP validity window"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseCollateralMetadata(tc.kind, collateralDoc(tc.kind, tc.over))
			assert.EqualError(t, err, tc.err)
		})
	}
}

func TestParseCollateralMetadataNotOneObject(t *testing.T) {
	good := collateralDoc(CollateralTDXTCBInfo, nil)
	for _, in := range [][]byte{
		nil, []byte(" "), []byte("[]"), []byte("null"), []byte(`"TDX"`), []byte("[" + string(good) + "]"),
		append(append([]byte{}, good...), good...),
		[]byte(strings.Replace(string(good), `"version":3`, `"version":3,"version":3`, 1)),
		append([]byte{0xef, 0xbb, 0xbf}, good...),
		[]byte(strings.Replace(string(good), `"TDX"`, "\"TDX\xff\"", 1)),
	} {
		_, err := ParseCollateralMetadata(CollateralTDXTCBInfo, in)
		assert.Error(t, err, "%q", in)
	}
}

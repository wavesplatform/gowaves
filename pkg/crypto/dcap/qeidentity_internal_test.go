package dcap

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testnetQEReport returns the QE report of the Hearth testnet StartBoost quote, Scala's
// testnetQuote.signature.qeReportBody.
func testnetQEReport(t testing.TB) EnclaveReportBody {
	t.Helper()
	return testnetQuote(t).Signature.QEReportBody
}

// testnetQEIdentity returns the QE Identity that testnet holds for the StartBoost quote.
func testnetQEIdentity(t testing.TB) *QEIdentity {
	t.Helper()
	q, err := parseQEIdentity(signedObject(t, "enclaveIdentity", "dcap", "testnet-qe-identity.json"))
	require.NoError(t, err)
	return q
}

func TestParseQEIdentityTestnet(t *testing.T) {
	q := testnetQEIdentity(t)
	assert.Equal(t, &QEIdentity{
		Attributes:     mustHex(t, "11000000000000000000000000000000"),
		AttributesMask: mustHex(t, "fbffffffffffffff0000000000000000"),
		MRSigner:       mustHex(t, "dc9e2a7c6f948f17474e34a7fc43ed030f7c1563f1babddf6340c82e0e54a8c5"),
		TCBLevels:      []QELevel{{Level: TCBLevel{AdvisoryIDs: []string{}, Status: TCBStatusUpToDate}, ISVSVN: 4}},
		ISVProdID:      2,
		MiscSelect:     0,
		MiscSelectMask: 0xffffffff,
	}, q)

	// The exported function takes the signed body as bytes.
	response := readTestdata(t, "dcap", "testnet-qe-identity.json")
	fromBytes, err := ParseQEIdentity(rawMember(t, response))
	require.NoError(t, err)
	assert.Equal(t, q, fromBytes)
	// The whole PCS response is not the signed body.
	_, err = ParseQEIdentity(response)
	assert.EqualError(t, err, "invalid DCAP miscselect")
}

// rawMember cuts the "enclaveIdentity" object out of a PCS response, byte for byte.
func rawMember(t testing.TB, response []byte) []byte {
	t.Helper()
	var m map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(response, &m))
	return m["enclaveIdentity"]
}

// Ported from Scala's QeIdentityTest, "evaluate".
func TestQEIdentityEvaluate(t *testing.T) {
	report := testnetQEReport(t)
	identity := testnetQEIdentity(t)

	t.Run("rates testnet's Quoting Enclave UpToDate", func(t *testing.T) {
		level, err := identity.Evaluate(&report)
		require.NoError(t, err)
		assert.Equal(t, TCBStatusUpToDate, level.Status)
		assert.Empty(t, level.AdvisoryIDs)
	})
	t.Run("rates an older Quoting Enclave by the first level at or below its ISVSVN", func(t *testing.T) {
		q := *identity
		q.TCBLevels = []QELevel{
			{ISVSVN: 8, Level: TCBLevel{Status: TCBStatusUpToDate}},
			{ISVSVN: 4, Level: TCBLevel{Status: TCBStatusOutOfDate, AdvisoryIDs: []string{"INTEL-SA-00615"}}},
		}
		level, err := q.Evaluate(&report)
		require.NoError(t, err)
		assert.Equal(t, TCBLevel{Status: TCBStatusOutOfDate, AdvisoryIDs: []string{"INTEL-SA-00615"}}, level)
	})
	t.Run("rejects a Quoting Enclave below every level", func(t *testing.T) {
		r := report
		r.ISVSVN = 3
		_, err := identity.Evaluate(&r)
		assert.EqualError(t, err, "QE ISVSVN 3 is below every TCB level")
	})
	t.Run("rejects a Quoting Enclave not signed by Intel", func(t *testing.T) {
		r := report
		r.MRSigner = bytes.Repeat([]byte{1}, 32)
		_, err := identity.Evaluate(&r)
		assert.Error(t, err)
	})
	t.Run("rejects a different enclave product", func(t *testing.T) {
		r := report
		r.ISVProdID++
		_, err := identity.Evaluate(&r)
		assert.Error(t, err)
	})
	t.Run("compares MISCSELECT and attributes under their masks", func(t *testing.T) {
		// Bit 0x04 of attribute byte 0 is masked out, bit 0x01 is not.
		r := report
		r.SGXAttributes = slices.Clone(report.SGXAttributes)
		r.SGXAttributes[0] |= 0x04
		level, err := identity.Evaluate(&r)
		require.NoError(t, err)
		assert.Equal(t, TCBStatusUpToDate, level.Status)

		r.SGXAttributes = slices.Clone(report.SGXAttributes)
		r.SGXAttributes[0] ^= 0x01
		_, err = identity.Evaluate(&r)
		assert.Error(t, err)

		r = report
		r.MiscSelect = 1
		_, err = identity.Evaluate(&r)
		assert.Error(t, err)
	})
}

func TestQEIdentityEvaluateOrderAndBounds(t *testing.T) {
	report := testnetQEReport(t)
	require.EqualValues(t, 2, report.ISVProdID)
	identity := testnetQEIdentity(t)

	t.Run("an ISVSVN equal to the level's meets it", func(t *testing.T) {
		q := *identity
		q.TCBLevels = []QELevel{{ISVSVN: int(report.ISVSVN), Level: TCBLevel{Status: TCBStatusRevoked}}}
		level, err := q.Evaluate(&report)
		require.NoError(t, err)
		assert.Equal(t, TCBStatusRevoked, level.Status)
		q.TCBLevels[0].ISVSVN++
		_, err = q.Evaluate(&report)
		assert.Error(t, err)
	})
	t.Run("the first level that is met wins, not the highest", func(t *testing.T) {
		q := *identity
		q.TCBLevels = []QELevel{
			{ISVSVN: 0, Level: TCBLevel{Status: TCBStatusRevoked}},
			{ISVSVN: int(report.ISVSVN), Level: TCBLevel{Status: TCBStatusUpToDate}},
		}
		level, err := q.Evaluate(&report)
		require.NoError(t, err)
		assert.Equal(t, TCBStatusRevoked, level.Status)
	})
	t.Run("no levels", func(t *testing.T) {
		q := *identity
		q.TCBLevels = nil
		_, err := q.Evaluate(&report)
		assert.Error(t, err)
	})
	t.Run("MISCSELECT is compared under its mask", func(t *testing.T) {
		q := *identity
		q.MiscSelectMask = 0xfffffffe
		r := report
		r.MiscSelect = 1
		_, err := q.Evaluate(&r)
		require.NoError(t, err)
		q.MiscSelect = 1
		_, err = q.Evaluate(&r)
		assert.EqualError(t, err, "QE MISCSELECT 1 does not match")
	})
	t.Run("checks run in Scala's order", func(t *testing.T) {
		r := report
		r.MiscSelect = 1
		r.MRSigner = make([]byte, 32)
		r.ISVSVN = 0
		_, err := identity.Evaluate(&r)
		assert.EqualError(t, err, "QE MISCSELECT 1 does not match")
		r.MiscSelect = 0
		_, err = identity.Evaluate(&r)
		assert.ErrorContains(t, err, "QE signer ")
		r.MRSigner = report.MRSigner
		r.ISVProdID = 7
		_, err = identity.Evaluate(&r)
		assert.EqualError(t, err, "QE ISVPRODID 7 is not 2")
	})
}

// The mask is applied as Scala's masked does: the result has the length of the shorter operand.
func TestQEIdentityShortMask(t *testing.T) {
	report := testnetQEReport(t)
	require.Equal(t, byte(0x11), report.SGXAttributes[0]&0xfb)
	identity := testnetQEIdentity(t)

	for _, tc := range []struct {
		attributes, mask string
		ok               bool
	}{
		{"11000000000000000000000000000000", "fbffffffffffffff0000000000000000", true},
		{"11", "fb", true}, // A one-byte mask gives a one-byte value.
		{"11000000000000000000000000000000", "fb", false},
		{"", "", true}, // An empty mask matches any report against empty attributes.
		{"00", "", false},
		{"11000000000000000000000000000000", "fbffffffffffffff0000000000000000ffff", true}, // A longer mask is cut.
		{"11000000000000000000000000000000ff", "fbffffffffffffff0000000000000000ff", false},
	} {
		q := *identity
		q.Attributes = mustHex(t, tc.attributes)
		q.AttributesMask = mustHex(t, tc.mask)
		_, err := q.Evaluate(&report)
		if tc.ok {
			assert.NoError(t, err, "%s/%s", tc.attributes, tc.mask)
		} else {
			assert.Error(t, err, "%s/%s", tc.attributes, tc.mask)
		}
	}
}

func TestMasked(t *testing.T) {
	assert.Equal(t, []byte{0x01, 0x02}, masked([]byte{0x0f, 0xf2, 0xff}, []byte{0x31, 0x0f}))
	assert.Equal(t, []byte{0x01, 0x02}, masked([]byte{0x31, 0x0f}, []byte{0x0f, 0xf2, 0xff}))
	assert.Empty(t, masked(nil, []byte{1}))
	assert.Empty(t, masked([]byte{1}, []byte{}))
}

// qeIdentityDoc returns the testnet QE Identity body with members replaced; a value of "-" removes the member.
// The values are raw JSON.
func qeIdentityDoc(over map[string]string) string {
	members := []struct{ name, value string }{
		{"id", `"TD_QE"`},
		{"version", `2`},
		{"miscselect", `"00000000"`},
		{"miscselectMask", `"FFFFFFFF"`},
		{"attributes", `"11000000000000000000000000000000"`},
		{"attributesMask", `"FBFFFFFFFFFFFFFF0000000000000000"`},
		{"mrsigner", `"DC9E2A7C6F948F17474E34A7FC43ED030F7C1563F1BABDDF6340C82E0E54A8C5"`},
		{"isvprodid", `2`},
		{"tcbLevels", `[{"tcb":{"isvsvn":4},"tcbStatus":"UpToDate"}]`},
	}
	var sb strings.Builder
	sb.WriteByte('{')
	first := true
	for _, m := range members {
		value := m.value
		if v, ok := over[m.name]; ok {
			value = v
		}
		if value == "-" {
			continue
		}
		if !first {
			sb.WriteByte(',')
		}
		first = false
		sb.WriteString(`"` + m.name + `":` + value)
	}
	sb.WriteByte('}')
	return sb.String()
}

func TestParseQEIdentityAccepted(t *testing.T) {
	for _, tc := range []struct {
		name string
		over map[string]string
		test func(t *testing.T, q *QEIdentity)
	}{
		{"defaults", nil, func(t *testing.T, q *QEIdentity) {
			assert.Equal(t, testnetQEIdentity(t), q)
		}},
		{"MISCSELECT is little-endian", map[string]string{"miscselect": `"01020304"`, "miscselectMask": `"fffffffe"`},
			func(t *testing.T, q *QEIdentity) {
				assert.Equal(t, uint32(0x04030201), q.MiscSelect)
				assert.Equal(t, uint32(0xfeffffff), q.MiscSelectMask)
			}},
		{"empty and odd-sized byte strings", map[string]string{"attributes": `""`, "attributesMask": `"ab"`,
			"mrsigner": `""`}, func(t *testing.T, q *QEIdentity) {
			assert.Empty(t, q.Attributes)
			assert.Equal(t, []byte{0xab}, q.AttributesMask)
			assert.Empty(t, q.MRSigner)
		}},
		{"no levels", map[string]string{"tcbLevels": `[]`}, func(t *testing.T, q *QEIdentity) {
			assert.Empty(t, q.TCBLevels)
		}},
		{"every valid status, with advisories", map[string]string{"tcbLevels": `[
			{"tcb":{"isvsvn":9},"tcbStatus":"UpToDate","advisoryIDs":[]},
			{"tcb":{"isvsvn":8},"tcbStatus":"OutOfDate","advisoryIDs":["INTEL-SA-00615","INTEL-SA-00837"]},
			{"tcb":{"isvsvn":7},"tcbStatus":"ConfigurationNeeded"},
			{"tcb":{"isvsvn":6},"tcbStatus":"Revoked"},
			{"tcb":{"isvsvn":0},"tcbStatus":"OutOfDateConfigurationNeeded"}]`},
			func(t *testing.T, q *QEIdentity) {
				assert.Equal(t, []QELevel{
					{ISVSVN: 9, Level: TCBLevel{Status: TCBStatusUpToDate, AdvisoryIDs: []string{}}},
					{ISVSVN: 8, Level: TCBLevel{Status: TCBStatusOutOfDate,
						AdvisoryIDs: []string{"INTEL-SA-00615", "INTEL-SA-00837"}}},
					{ISVSVN: 7, Level: TCBLevel{Status: TCBStatusConfigurationNeeded, AdvisoryIDs: []string{}}},
					{ISVSVN: 6, Level: TCBLevel{Status: TCBStatusRevoked, AdvisoryIDs: []string{}}},
					{ISVSVN: 0, Level: TCBLevel{Status: TCBStatusOutOfDateConfigurationNeeded, AdvisoryIDs: []string{}}},
				}, q.TCBLevels)
			}},
		{"levels are kept in their order", map[string]string{"tcbLevels": `[
			{"tcb":{"isvsvn":1},"tcbStatus":"Revoked"},{"tcb":{"isvsvn":5},"tcbStatus":"UpToDate"}]`},
			func(t *testing.T, q *QEIdentity) {
				require.Len(t, q.TCBLevels, 2)
				assert.Equal(t, 1, q.TCBLevels[0].ISVSVN)
				assert.Equal(t, 5, q.TCBLevels[1].ISVSVN)
			}},
		{"the largest Int", map[string]string{"isvprodid": `2147483647`,
			"tcbLevels": `[{"tcb":{"isvsvn":2147483647},"tcbStatus":"UpToDate"}]`},
			func(t *testing.T, q *QEIdentity) {
				assert.Equal(t, 2147483647, q.ISVProdID)
				assert.Equal(t, 2147483647, q.TCBLevels[0].ISVSVN)
			}},
		{"metadata is not checked here", map[string]string{"id": `"QE"`, "version": "-"},
			func(t *testing.T, q *QEIdentity) { assert.Equal(t, 2, q.ISVProdID) }},
		{"unknown members are ignored", map[string]string{"version": `{"x":[null]}`,
			"tcbLevels": `[{"tcb":{"isvsvn":4,"x":1},"tcbStatus":"UpToDate","tcbDate":5}]`},
			func(t *testing.T, q *QEIdentity) { assert.Len(t, q.TCBLevels, 1) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q, err := ParseQEIdentity([]byte(qeIdentityDoc(tc.over)))
			require.NoError(t, err)
			tc.test(t, q)
		})
	}
}

func TestParseQEIdentityRejected(t *testing.T) {
	for _, tc := range []struct {
		name string
		over map[string]string
		err  string
	}{
		{"no miscselect", map[string]string{"miscselect": "-"}, "invalid DCAP miscselect"},
		{"miscselect is a number", map[string]string{"miscselect": `0`}, "invalid DCAP miscselect"},
		{"miscselect is not hex", map[string]string{"miscselect": `"0000000g"`}, "invalid DCAP miscselect"},
		{"miscselect of odd length", map[string]string{"miscselect": `"0000000"`}, "invalid DCAP miscselect"},
		{"miscselect of 3 bytes", map[string]string{"miscselect": `"000000"`}, "'miscselect' must be 4 bytes"},
		{"miscselect of 5 bytes", map[string]string{"miscselect": `"0000000000"`}, "'miscselect' must be 4 bytes"},
		{"miscselectMask is null", map[string]string{"miscselectMask": `null`}, "invalid DCAP miscselectMask"},
		{"miscselectMask of 8 bytes", map[string]string{"miscselectMask": `"ffffffffffffffff"`},
			"'miscselectMask' must be 4 bytes"},
		{"attributes with a space", map[string]string{"attributes": `" 11"`}, "invalid DCAP attributes"},
		{"no attributesMask", map[string]string{"attributesMask": "-"}, "invalid DCAP attributesMask"},
		{"mrsigner is an array", map[string]string{"mrsigner": `["00"]`}, "invalid DCAP mrsigner"},
		{"no isvprodid", map[string]string{"isvprodid": "-"}, "invalid DCAP isvprodid"},
		{"negative isvprodid", map[string]string{"isvprodid": `-1`}, "invalid DCAP isvprodid"},
		{"isvprodid is a string", map[string]string{"isvprodid": `"2"`}, "invalid DCAP isvprodid"},
		{"fractional isvprodid", map[string]string{"isvprodid": `2.0`}, "invalid DCAP isvprodid"},
		{"isvprodid above Int", map[string]string{"isvprodid": `2147483648`}, "invalid DCAP isvprodid"},
		{"no tcbLevels", map[string]string{"tcbLevels": "-"}, "invalid DCAP tcbLevels"},
		{"tcbLevels is an object", map[string]string{"tcbLevels": `{}`}, "invalid DCAP tcbLevels"},
		{"level without tcb", map[string]string{"tcbLevels": `[{"tcbStatus":"UpToDate"}]`}, "invalid DCAP isvsvn"},
		{"level is not an object", map[string]string{"tcbLevels": `[4]`}, "invalid DCAP isvsvn"},
		{"negative isvsvn", map[string]string{"tcbLevels": `[{"tcb":{"isvsvn":-1},"tcbStatus":"UpToDate"}]`},
			"invalid DCAP isvsvn"},
		{"isvsvn before status", map[string]string{"tcbLevels": `[{"tcb":{},"tcbStatus":"Bad"}]`},
			"invalid DCAP isvsvn"},
		{"no status", map[string]string{"tcbLevels": `[{"tcb":{"isvsvn":4}}]`}, "invalid DCAP tcbStatus"},
		{"unknown status", map[string]string{"tcbLevels": `[{"tcb":{"isvsvn":4},"tcbStatus":"upToDate"}]`},
			"unknown TCB status upToDate"},
		{"SWHardeningNeeded", map[string]string{"tcbLevels": `[{"tcb":{"isvsvn":4},"tcbStatus":"SWHardeningNeeded"}]`},
			"unexpected TCB status SWHardeningNeeded"},
		{"ConfigurationAndSWHardeningNeeded",
			map[string]string{"tcbLevels": `[{"tcb":{"isvsvn":4},"tcbStatus":"ConfigurationAndSWHardeningNeeded"}]`},
			"unexpected TCB status ConfigurationAndSWHardeningNeeded"},
		{"TDRelaunchAdvised", map[string]string{"tcbLevels": `[{"tcb":{"isvsvn":4},"tcbStatus":"TDRelaunchAdvised"}]`},
			"unexpected TCB status TDRelaunchAdvised"},
		{"TDRelaunchAdvisedConfigurationNeeded", map[string]string{
			"tcbLevels": `[{"tcb":{"isvsvn":4},"tcbStatus":"TDRelaunchAdvisedConfigurationNeeded"}]`},
			"unexpected TCB status TDRelaunchAdvisedConfigurationNeeded"},
		{"advisories are null", map[string]string{
			"tcbLevels": `[{"tcb":{"isvsvn":4},"tcbStatus":"UpToDate","advisoryIDs":null}]`}, "invalid DCAP advisoryIDs"},
		{"advisory is a number", map[string]string{
			"tcbLevels": `[{"tcb":{"isvsvn":4},"tcbStatus":"UpToDate","advisoryIDs":[1]}]`}, "invalid DCAP advisory ID"},
		{"a bad second level", map[string]string{
			"tcbLevels": `[{"tcb":{"isvsvn":4},"tcbStatus":"UpToDate"},{"tcb":{"isvsvn":3}}]`}, "invalid DCAP tcbStatus"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseQEIdentity([]byte(qeIdentityDoc(tc.over)))
			assert.EqualError(t, err, tc.err)
		})
	}
}

func TestParseQEIdentityNotAnObject(t *testing.T) {
	for _, doc := range []string{``, ` `, `[]`, `null`, `"x"`, `1`} {
		_, err := ParseQEIdentity([]byte(doc))
		assert.EqualError(t, err, "invalid DCAP miscselect", doc)
	}
	for _, doc := range []string{`{`, `{"miscselect":"00000000","miscselect":"00000000"}`, `{} {}`, "\xff"} {
		_, err := ParseQEIdentity([]byte(doc))
		assert.ErrorIs(t, err, errInvalidJSON, doc)
	}
}

func TestTCBStatus(t *testing.T) {
	// The names and order of Scala's TcbStatus enum.
	names := []string{"UpToDate", "SWHardeningNeeded", "ConfigurationNeeded", "ConfigurationAndSWHardeningNeeded",
		"OutOfDate", "OutOfDateConfigurationNeeded", "Revoked", "TDRelaunchAdvised",
		"TDRelaunchAdvisedConfigurationNeeded"}
	require.Len(t, names, tcbStatusCount)
	for i, name := range names {
		s, err := parseTCBStatus(name)
		require.NoError(t, err)
		assert.Equal(t, TCBStatus(i), s)
		assert.Equal(t, name, s.String())
	}
	assert.Equal(t, "TCBStatus(9)", TCBStatus(tcbStatusCount).String())
	for _, name := range []string{"", "uptodate", "UPTODATE", " UpToDate", "UpToDate "} {
		_, err := parseTCBStatus(name)
		assert.EqualError(t, err, "unknown TCB status "+name)
	}
	set := tcbStatusSet(1<<TCBStatusUpToDate | 1<<TCBStatusRevoked)
	assert.True(t, set.contains(TCBStatusUpToDate))
	assert.True(t, set.contains(TCBStatusRevoked))
	assert.False(t, set.contains(TCBStatusOutOfDate))
	assert.False(t, set.contains(TCBStatus(tcbStatusCount)))
	assert.True(t, qeValidStatuses.contains(TCBStatusOutOfDateConfigurationNeeded))
	assert.False(t, qeValidStatuses.contains(TCBStatusSWHardeningNeeded))
}

func FuzzParseQEIdentity(f *testing.F) {
	f.Add([]byte(qeIdentityDoc(nil)))
	f.Add([]byte(qeIdentityDoc(map[string]string{"tcbLevels": `[{"tcb":{"isvsvn":1},"tcbStatus":"Revoked",` +
		`"advisoryIDs":["a"]}]`})))
	report := testnetQEReport(f)
	f.Fuzz(func(t *testing.T, data []byte) {
		q, err := ParseQEIdentity(data)
		if err != nil {
			return
		}
		_, _ = q.Evaluate(&report)
	})
}

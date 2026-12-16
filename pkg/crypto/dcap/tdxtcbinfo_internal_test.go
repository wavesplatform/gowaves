package dcap

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testnetTCBInfoFixture = "testnet-tcb-info-b0c06f000000.json"

// testnetTCBInfo returns the TCB Info that testnet holds for the StartBoost platform.
func testnetTCBInfo(t testing.TB) *TDXTCBInfo {
	t.Helper()
	info, err := parseTDXTCBInfo(signedObject(t, "tcbInfo", "dcap", testnetTCBInfoFixture))
	require.NoError(t, err)
	return info
}

// tcbInfoFixture is the context of Scala's TdxTcbInfoTest: the testnet StartBoost quote, its PCK TCB and the
// TCB Info held for its platform.
type tcbInfoFixture struct {
	quote     *Quote
	report    TD10ReportBody
	pck       PCKTCB
	info      *TDXTCBInfo
	currentQE TCBLevel
}

func newTCBInfoFixture(t testing.TB) *tcbInfoFixture {
	t.Helper()
	q := testnetQuote(t)
	report, ok := q.Body.(*TD10ReportBody)
	require.True(t, ok, "expected a TD 1.0 quote")
	certs := pckChain(t, "testnet-startboost-51018.hex")
	pck, err := ReadPCKTCB(certs[0])
	require.NoError(t, err)
	return &tcbInfoFixture{quote: q, report: *report, pck: pck, info: testnetTCBInfo(t),
		currentQE: TCBLevel{Status: TCBStatusUpToDate}}
}

func (f *tcbInfoFixture) quoteOf(body QuoteBody) *Quote {
	q := *f.quote
	q.Body = body
	return &q
}

func (f *tcbInfoFixture) rate(pck PCKTCB, report TD10ReportBody, qe TCBLevel) (TCBLevel, error) {
	return f.info.Evaluate(&pck, f.quoteOf(&report), qe)
}

// withTEETCBSVN returns the report with the TEE TCB SVN made of the leading bytes and zeros.
func (f *tcbInfoFixture) withTEETCBSVN(leading ...byte) TD10ReportBody {
	r := f.report
	r.TEETCBSVN = make([]byte, tcbComponentCount)
	copy(r.TEETCBSVN, leading)
	return r
}

func (f *tcbInfoFixture) td15(launch, current TD10ReportBody) *Quote {
	return f.quoteOf(&TD15ReportBody{TD10: launch, TEETCBSVN2: current.TEETCBSVN, MRServiceTD: make([]byte, 48)})
}

// Ported from Scala's TdxTcbInfoTest, "evaluate".
func TestTDXTCBInfoEvaluate(t *testing.T) {
	f := newTCBInfoFixture(t)

	t.Run("rates testnet's StartBoost platform UpToDate", func(t *testing.T) {
		level, err := f.rate(f.pck, f.report, f.currentQE)
		require.NoError(t, err)
		assert.Equal(t, TCBStatusUpToDate, level.Status)
		assert.Empty(t, level.AdvisoryIDs)
	})
	t.Run("rates a platform behind the newest SGX components by the first level it meets, "+
		"with that level's advisories", func(t *testing.T) {
		older := f.pck
		older.CPUSVN[0], older.CPUSVN[1] = 3, 3
		level, err := f.rate(older, f.report, f.currentQE)
		require.NoError(t, err)
		assert.Equal(t, TCBLevel{Status: TCBStatusOutOfDate,
			AdvisoryIDs: []string{"INTEL-SA-01192", "INTEL-SA-01245", "INTEL-SA-01312", "INTEL-SA-01313"}}, level)
	})
	t.Run("rates a platform behind the newest TDX components by the first level it meets", func(t *testing.T) {
		level, err := f.rate(f.pck, f.withTEETCBSVN(0x0e, 0x01, 0x03), f.currentQE)
		require.NoError(t, err)
		assert.Equal(t, TCBStatusOutOfDate, level.Status)
	})
	t.Run("rejects a platform below every level", func(t *testing.T) {
		low := f.pck
		low.PCESVN = 4
		_, err := f.rate(low, f.report, f.currentQE)
		assert.EqualError(t, err, "platform TCB is below every TCB level")
	})
	t.Run("rates the TDX module by its identity, making a current platform out of date "+
		"and adding the module's advisories", func(t *testing.T) {
		level, err := f.rate(f.pck, f.withTEETCBSVN(0x06, 0x01, 0x04), f.currentQE)
		require.NoError(t, err)
		assert.Equal(t, TCBLevel{Status: TCBStatusOutOfDate,
			AdvisoryIDs: []string{"INTEL-SA-01192", "INTEL-SA-01245", "INTEL-SA-01312"}}, level)
	})
	t.Run("leaves the module's SVN to its identity rather than the platform levels' TDX components",
		func(t *testing.T) {
			// 4 is below every platform level's TDX component 0 (5), but TDX_01 rates it.
			level, err := f.rate(f.pck, f.withTEETCBSVN(0x04, 0x01, 0x04), f.currentQE)
			require.NoError(t, err)
			assert.Equal(t, TCBStatusOutOfDate, level.Status)
		})
	t.Run("rejects a TDX module version the TCB Info has no identity for", func(t *testing.T) {
		_, err := f.rate(f.pck, f.withTEETCBSVN(0x0e, 0x02, 0x04), f.currentQE)
		assert.EqualError(t, err, "no TDX module identity TDX_02")
	})
	t.Run("rejects a TDX module not signed by the module identity's signer", func(t *testing.T) {
		r := f.report
		r.MRSignerSeam = bytes.Repeat([]byte{1}, 48)
		_, err := f.rate(f.pck, r, f.currentQE)
		assert.ErrorContains(t, err, "TDX module signer ")
	})
	t.Run("makes a platform that needs configuration OutOfDateConfigurationNeeded "+
		"when the module is out of date", func(t *testing.T) {
		info := *f.info
		info.TCBLevels = make([]PlatformLevel, len(f.info.TCBLevels))
		for i, l := range f.info.TCBLevels {
			l.Level.Status = TCBStatusConfigurationNeeded
			info.TCBLevels[i] = l
		}
		r := f.withTEETCBSVN(0x06, 0x01, 0x04)
		level, err := info.Evaluate(&f.pck, f.quoteOf(&r), f.currentQE)
		require.NoError(t, err)
		assert.Equal(t, TCBStatusOutOfDateConfigurationNeeded, level.Status)
	})
	t.Run("makes a current platform out of date when the Quoting Enclave is, adding the QE's advisories",
		func(t *testing.T) {
			qe := TCBLevel{Status: TCBStatusOutOfDate, AdvisoryIDs: []string{"INTEL-SA-00615"}}
			level, err := f.rate(f.pck, f.report, qe)
			require.NoError(t, err)
			assert.Equal(t, qe, level)
		})
	t.Run("revokes the platform when the Quoting Enclave is revoked", func(t *testing.T) {
		level, err := f.rate(f.pck, f.report, TCBLevel{Status: TCBStatusRevoked})
		require.NoError(t, err)
		assert.Equal(t, TCBStatusRevoked, level.Status)
	})
	t.Run("leaves the platform's status alone for a Quoting Enclave that needs configuration, as QVL does",
		func(t *testing.T) {
			level, err := f.rate(f.pck, f.report, TCBLevel{Status: TCBStatusConfigurationNeeded})
			require.NoError(t, err)
			assert.Equal(t, TCBStatusUpToDate, level.Status)
		})
	t.Run("rejects a TDX module with any SEAM attribute set", func(t *testing.T) {
		r := f.report
		r.SeamAttributes = []byte{1, 0, 0, 0, 0, 0, 0, 0}
		_, err := f.rate(f.pck, r, f.currentQE)
		assert.ErrorContains(t, err, "TDX module attributes ")
	})
	t.Run("rejects a PCK certificate for another PCE than the TCB Info's", func(t *testing.T) {
		other := f.pck
		other.PCEID = []byte{0, 1}
		_, err := f.rate(other, f.report, f.currentQE)
		assert.EqualError(t, err, "PCE ID 0001 is not the TCB Info's 0000")
	})
	t.Run("rejects an SGX quote", func(t *testing.T) {
		sgx, err := ParseQuote(quoteV3(t))
		require.NoError(t, err)
		_, err = f.info.Evaluate(&f.pck, sgx, f.currentQE)
		assert.EqualError(t, err, "TDX TCB Info can't rate an SGX quote")
	})
}

// Ported from Scala's TdxTcbInfoTest, "evaluate a TD 1.5 quote".
func TestTDXTCBInfoEvaluateTD15(t *testing.T) {
	f := newTCBInfoFixture(t)
	outdated := f.withTEETCBSVN(0x06, 0x01, 0x04)

	t.Run("advises relaunching a TD launched on an out-of-date module since updated in place to a current one",
		func(t *testing.T) {
			level, err := f.info.Evaluate(&f.pck, f.td15(outdated, f.report), f.currentQE)
			require.NoError(t, err)
			assert.Equal(t, TCBStatusTDRelaunchAdvised, level.Status)
			// The advisories are the launch's.
			assert.Equal(t, []string{"INTEL-SA-01192", "INTEL-SA-01245", "INTEL-SA-01312"}, level.AdvisoryIDs)
		})
	t.Run("rates a TD whose module is still out of date out of date", func(t *testing.T) {
		level, err := f.info.Evaluate(&f.pck, f.td15(outdated, outdated), f.currentQE)
		require.NoError(t, err)
		assert.Equal(t, TCBStatusOutOfDate, level.Status)
	})
	t.Run("rates a TD launched on a current module by its launch", func(t *testing.T) {
		level, err := f.info.Evaluate(&f.pck, f.td15(f.report, f.report), f.currentQE)
		require.NoError(t, err)
		assert.Equal(t, TCBStatusUpToDate, level.Status)
		assert.Empty(t, level.AdvisoryIDs)
	})
	t.Run("rejects a current TEE TCB SVN with no module identity", func(t *testing.T) {
		_, err := f.info.Evaluate(&f.pck, f.td15(f.report, f.withTEETCBSVN(0x0e, 0x02, 0x04)), f.currentQE)
		assert.EqualError(t, err, "no TDX module identity TDX_02")
	})
}

func TestTDXTCBInfoEvaluateDetails(t *testing.T) {
	f := newTCBInfoFixture(t)

	t.Run("module version 0 uses the TCB Info's module and all TDX components", func(t *testing.T) {
		info := *f.info
		info.TDXModuleIdentities = nil
		// Component 0 is the module SVN, which the platform levels rate (5) when the version is 0.
		r := f.withTEETCBSVN(0x05, 0x00, 0x04)
		level, err := info.Evaluate(&f.pck, f.quoteOf(&r), f.currentQE)
		require.NoError(t, err)
		assert.Equal(t, TCBStatusUpToDate, level.Status)
		r = f.withTEETCBSVN(0x04, 0x00, 0x04)
		_, err = info.Evaluate(&f.pck, f.quoteOf(&r), f.currentQE)
		assert.EqualError(t, err, "platform TCB is below every TCB level")
		r = f.withTEETCBSVN(0x05, 0x00, 0x04)
		r.MRSignerSeam = bytes.Repeat([]byte{1}, 48)
		_, err = info.Evaluate(&f.pck, f.quoteOf(&r), f.currentQE)
		assert.ErrorContains(t, err, "TDX module signer ")
	})
	t.Run("a module SVN below every identity level", func(t *testing.T) {
		_, err := f.rate(f.pck, f.withTEETCBSVN(0x01, 0x01, 0x04), f.currentQE)
		assert.EqualError(t, err, "TDX module SVN 1 is below every TCB level")
	})
	t.Run("SEAM attributes must equal the module's byte for byte", func(t *testing.T) {
		info := *f.info
		info.TDXModuleIdentities = map[string]TDXModuleIdentity{}
		for k, v := range f.info.TDXModuleIdentities {
			v.Module.Attributes = make([]byte, 4)
			info.TDXModuleIdentities[k] = v
		}
		_, err := info.Evaluate(&f.pck, f.quoteOf(&f.report), f.currentQE)
		assert.ErrorContains(t, err, "TDX module attributes ")
	})
	t.Run("SEAM attributes equal to the module's must still be all zero", func(t *testing.T) {
		attributes := []byte{1, 0, 0, 0, 0, 0, 0, 0}
		info := *f.info
		info.TDXModuleIdentities = map[string]TDXModuleIdentity{}
		for k, v := range f.info.TDXModuleIdentities {
			v.Module.Attributes = attributes
			info.TDXModuleIdentities[k] = v
		}
		r := f.report
		r.SeamAttributes = attributes
		_, err := info.Evaluate(&f.pck, f.quoteOf(&r), f.currentQE)
		assert.EqualError(t, err, "TDX module attributes 0100000000000000 do not match 0100000000000000")
	})
	t.Run("checks run in Scala's order", func(t *testing.T) {
		other := f.pck
		other.PCEID = []byte{0, 1}
		r := f.withTEETCBSVN(0x0e, 0x02, 0x04)
		_, err := f.rate(other, r, f.currentQE)
		assert.ErrorContains(t, err, "PCE ID ")
		low := f.pck
		low.PCESVN = 0
		_, err = f.rate(low, r, f.currentQE)
		assert.EqualError(t, err, "no TDX module identity TDX_02") // The module check comes first.
	})
	t.Run("advisories are the platform's, the QE's, then the module's", func(t *testing.T) {
		qe := TCBLevel{Status: TCBStatusUpToDate, AdvisoryIDs: []string{"QE"}}
		older := f.pck
		older.CPUSVN[0] = 3
		level, err := f.rate(older, f.withTEETCBSVN(0x06, 0x01, 0x04), qe)
		require.NoError(t, err)
		assert.Equal(t, []string{"INTEL-SA-01192", "INTEL-SA-01245", "INTEL-SA-01312", "INTEL-SA-01313", "QE",
			"INTEL-SA-01192", "INTEL-SA-01245", "INTEL-SA-01312"}, level.AdvisoryIDs)
	})
}

func TestTDXTCBInfoConverge(t *testing.T) {
	for _, tc := range []struct {
		platform   TCBStatus
		components []TCBStatus
		want       TCBStatus
	}{
		{TCBStatusUpToDate, []TCBStatus{TCBStatusUpToDate}, TCBStatusUpToDate},
		{TCBStatusUpToDate, []TCBStatus{TCBStatusOutOfDate}, TCBStatusOutOfDate},
		{TCBStatusSWHardeningNeeded, []TCBStatus{TCBStatusOutOfDate}, TCBStatusOutOfDate},
		{TCBStatusConfigurationNeeded, []TCBStatus{TCBStatusOutOfDate}, TCBStatusOutOfDateConfigurationNeeded},
		{TCBStatusConfigurationAndSWHardeningNeeded, []TCBStatus{TCBStatusOutOfDate},
			TCBStatusOutOfDateConfigurationNeeded},
		{TCBStatusOutOfDateConfigurationNeeded, []TCBStatus{TCBStatusOutOfDate}, TCBStatusOutOfDateConfigurationNeeded},
		{TCBStatusRevoked, []TCBStatus{TCBStatusOutOfDate}, TCBStatusRevoked},
		{TCBStatusUpToDate, []TCBStatus{TCBStatusOutOfDate, TCBStatusRevoked}, TCBStatusRevoked},
		{TCBStatusConfigurationNeeded, []TCBStatus{TCBStatusRevoked}, TCBStatusRevoked},
		{TCBStatusSWHardeningNeeded, []TCBStatus{TCBStatusConfigurationNeeded, TCBStatusOutOfDateConfigurationNeeded},
			TCBStatusSWHardeningNeeded},
	} {
		assert.Equal(t, tc.want, converge(tc.platform, tc.components), "%v %v", tc.platform, tc.components)
	}
}

func TestTDXTCBInfoRelaunch(t *testing.T) {
	for _, tc := range []struct {
		launch, current, want TCBStatus
	}{
		{TCBStatusOutOfDate, TCBStatusUpToDate, TCBStatusTDRelaunchAdvised},
		{TCBStatusOutOfDate, TCBStatusSWHardeningNeeded, TCBStatusTDRelaunchAdvised},
		{TCBStatusOutOfDate, TCBStatusConfigurationNeeded, TCBStatusTDRelaunchAdvisedConfigurationNeeded},
		{TCBStatusOutOfDate, TCBStatusConfigurationAndSWHardeningNeeded,
			TCBStatusTDRelaunchAdvisedConfigurationNeeded},
		{TCBStatusOutOfDateConfigurationNeeded, TCBStatusUpToDate, TCBStatusTDRelaunchAdvisedConfigurationNeeded},
		{TCBStatusOutOfDate, TCBStatusOutOfDate, TCBStatusOutOfDate},
		{TCBStatusOutOfDate, TCBStatusRevoked, TCBStatusOutOfDate},
		{TCBStatusOutOfDate, TCBStatusOutOfDateConfigurationNeeded, TCBStatusOutOfDate},
		{TCBStatusUpToDate, TCBStatusUpToDate, TCBStatusUpToDate},
		{TCBStatusRevoked, TCBStatusUpToDate, TCBStatusRevoked},
		{TCBStatusConfigurationNeeded, TCBStatusUpToDate, TCBStatusConfigurationNeeded},
	} {
		assert.Equal(t, tc.want, relaunch(tc.launch, tc.current), "%v %v", tc.launch, tc.current)
	}
}

// Ported from Scala's TdxTcbInfoTest, "parse"; the metadata case is TestCollateralMetadataTestnetTCBInfo.
func TestParseTDXTCBInfoTestnet(t *testing.T) {
	info := testnetTCBInfo(t)
	assert.Equal(t, []byte{0, 0}, info.PCEID)
	assert.Equal(t, TDXModule{MRSigner: make([]byte, 48), Attributes: make([]byte, 8),
		AttributesMask: bytes.Repeat([]byte{0xff}, 8)}, info.TDXModule)
	require.Len(t, info.TDXModuleIdentities, 2)
	m1 := info.TDXModuleIdentities["TDX_01"]
	assert.Equal(t, info.TDXModule, m1.Module)
	require.Len(t, m1.TCBLevels, 4)
	assert.Equal(t, ModuleLevel{ISVSVN: 11, Level: TCBLevel{Status: TCBStatusUpToDate, AdvisoryIDs: []string{}}},
		m1.TCBLevels[0])
	assert.Equal(t, 6, m1.TCBLevels[1].ISVSVN)
	m3 := info.TDXModuleIdentities["TDX_03"]
	assert.Equal(t, []ModuleLevel{
		{ISVSVN: 5, Level: TCBLevel{Status: TCBStatusUpToDate, AdvisoryIDs: []string{}}},
		{ISVSVN: 3, Level: TCBLevel{Status: TCBStatusOutOfDate,
			AdvisoryIDs: []string{"INTEL-SA-01245", "INTEL-SA-01312"}}},
	}, m3.TCBLevels)
	require.NotEmpty(t, info.TCBLevels)
	first := info.TCBLevels[0]
	assert.Equal(t, [16]int{4, 4, 2, 2, 4, 1, 0, 5, 0, 0, 0, 0, 0, 0, 0, 0}, first.SGXSVN)
	assert.Equal(t, TCBStatusUpToDate, first.Level.Status)

	// The exported function takes the signed body as bytes.
	response := readTestdata(t, "dcap", testnetTCBInfoFixture)
	var m map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(response, &m))
	fromBytes, err := ParseTDXTCBInfo(m["tcbInfo"])
	require.NoError(t, err)
	assert.Equal(t, info, fromBytes)
	// The whole PCS response is not the signed body.
	_, err = ParseTDXTCBInfo(response)
	assert.EqualError(t, err, "invalid DCAP pceId")
}

func TestParseTDXTCBInfoRejectsSGX(t *testing.T) {
	_, err := parseTDXTCBInfo(signedObject(t, "tcbInfo", "dcap", "tcb_info_v3_sgx.json"))
	assert.Error(t, err)
}

// tcbInfoJSON returns the testnet TCB Info body with replace applied to its compact JSON text.
func tcbInfoJSON(t testing.TB, replace ...string) []byte {
	t.Helper()
	response := readTestdata(t, "dcap", testnetTCBInfoFixture)
	var m map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(response, &m))
	var compact bytes.Buffer
	require.NoError(t, json.Compact(&compact, m["tcbInfo"]))
	s := compact.String()
	for i := 0; i+1 < len(replace); i += 2 {
		require.Contains(t, s, replace[i])
		s = strings.Replace(s, replace[i], replace[i+1], 1)
	}
	return []byte(s)
}

// platformLevelStatus is the end of the first platform TCB level of the testnet TCB Info with the given status.
func platformLevelStatus(status string) string {
	return `{"svn":0}]},"tcbDate":"2025-08-13T00:00:00Z","tcbStatus":"` + status + `"}`
}

func TestParseTDXTCBInfoRejections(t *testing.T) {
	for _, tc := range []struct {
		name    string
		replace []string
		err     string
	}{
		{"pceId missing", []string{`"pceId":"0000"`, `"pceID":"0000"`}, "invalid DCAP pceId"},
		{"pceId odd length", []string{`"pceId":"0000"`, `"pceId":"000"`}, "invalid DCAP pceId"},
		{"module missing", []string{`"tdxModule":`, `"tdxModul":`}, "invalid DCAP mrsigner"},
		{"module attributes", []string{`"attributes":"0000000000000000","attributesMask"`,
			`"attributes":0,"attributesMask"`}, "invalid DCAP attributes"},
		{"identities null", []string{`"tdxModuleIdentities":[`, `"tdxModuleIdentities":null,"x":[`},
			"invalid DCAP tdxModuleIdentities"},
		{"identity id", []string{`"id":"TDX_03"`, `"id":3`}, "invalid DCAP id"},
		{"identity levels", []string{`"attributesMask":"FFFFFFFFFFFFFFFF","tcbLevels":[`,
			`"attributesMask":"FFFFFFFFFFFFFFFF","tcbLevels":"x","y":[`}, "invalid DCAP tcbLevels"},
		{"identity isvsvn", []string{`"isvsvn":5`, `"isvsvn":-5`}, "invalid DCAP isvsvn"},
		{"identity status not a module status", []string{`"isvsvn":5},"tcbDate":"2025-08-13T00:00:00Z",` +
			`"tcbStatus":"UpToDate"`, `"isvsvn":5},"tcbDate":"2025-08-13T00:00:00Z","tcbStatus":"SWHardeningNeeded"`},
			"unexpected TCB status SWHardeningNeeded"},
		{"platform levels missing", []string{`]}],"tcbLevels":`, `]}],"tcbLevelz":`}, "invalid DCAP tcbLevels"},
		{"sgx component above 255", []string{`"sgxtcbcomponents":[{"svn":4`, `"sgxtcbcomponents":[{"svn":256`},
			"invalid DCAP sgxtcbcomponents"},
		{"sgx component fraction", []string{`"sgxtcbcomponents":[{"svn":4`, `"sgxtcbcomponents":[{"svn":4.0`},
			"invalid DCAP sgxtcbcomponents"},
		{"sgx 17 components", []string{`"sgxtcbcomponents":[`, `"sgxtcbcomponents":[{"svn":0},`},
			"invalid DCAP sgxtcbcomponents"},
		{"sgx 15 components", []string{`"sgxtcbcomponents":[{"svn":4,"category":"BIOS","type":"Early Microcode Update"},`,
			`"sgxtcbcomponents":[`}, "invalid DCAP sgxtcbcomponents"},
		{"pcesvn", []string{`"pcesvn":`, `"pcesvn":-1,"x":`}, "invalid DCAP pcesvn"},
		{"tdx component missing svn", []string{`"tdxtcbcomponents":[{"svn":`, `"tdxtcbcomponents":[{"sv":`},
			"invalid DCAP tdxtcbcomponents"},
		// The first platform level; module identity levels come earlier in the body and end in "isvsvn":N}.
		{"platform status TDRelaunchAdvised", []string{platformLevelStatus("UpToDate"),
			platformLevelStatus("TDRelaunchAdvised")}, "unexpected TCB status TDRelaunchAdvised"},
		{"platform status TDRelaunchAdvisedConfigurationNeeded", []string{platformLevelStatus("UpToDate"),
			platformLevelStatus("TDRelaunchAdvisedConfigurationNeeded")},
			"unexpected TCB status TDRelaunchAdvisedConfigurationNeeded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseTDXTCBInfo(tcbInfoJSON(t, tc.replace...))
			assert.EqualError(t, err, tc.err)
		})
	}

	t.Run("module identities are optional", func(t *testing.T) {
		info, err := ParseTDXTCBInfo(tcbInfoJSON(t, `"tdxModuleIdentities":`, `"tdxModuleIdentitiez":`))
		require.NoError(t, err)
		assert.Empty(t, info.TDXModuleIdentities)
	})
	t.Run("an SVN of 255 is allowed", func(t *testing.T) {
		info, err := ParseTDXTCBInfo(tcbInfoJSON(t, `"tdxtcbcomponents":[{"svn":5`, `"tdxtcbcomponents":[{"svn":255`))
		require.NoError(t, err)
		assert.Equal(t, 255, info.TCBLevels[0].TDXSVN[0])
	})
}

func TestParseTDXTCBInfoIdentityKeys(t *testing.T) {
	t.Run("ids are upper-cased as Java does and the last duplicate wins", func(t *testing.T) {
		info, err := ParseTDXTCBInfo(tcbInfoJSON(t, `"id":"TDX_03"`, `"id":"tdx_01"`))
		require.NoError(t, err)
		require.Len(t, info.TDXModuleIdentities, 1)
		assert.Equal(t, 11, info.TDXModuleIdentities["TDX_01"].TCBLevels[0].ISVSVN) // The second entry, "TDX_01".

		info, err = ParseTDXTCBInfo(tcbInfoJSON(t, `"id":"TDX_01"`, `"id":"tdx_03"`))
		require.NoError(t, err)
		require.Len(t, info.TDXModuleIdentities, 1)
		assert.Equal(t, 11, info.TDXModuleIdentities["TDX_03"].TCBLevels[0].ISVSVN)
	})
	t.Run("full case mapping: the ff ligature is FF in Java", func(t *testing.T) {
		info, err := ParseTDXTCBInfo(tcbInfoJSON(t, `"id":"TDX_03"`, `"id":"tdx_\ufb00"`))
		require.NoError(t, err)
		_, ok := info.TDXModuleIdentities["TDX_FF"]
		assert.True(t, ok)
		info, err = ParseTDXTCBInfo(tcbInfoJSON(t, `"id":"TDX_03"`, `"id":"tdx_\u00df"`))
		require.NoError(t, err)
		_, ok = info.TDXModuleIdentities["TDX_SS"]
		assert.True(t, ok)
	})
	t.Run("the version is looked up in upper-case hex", func(t *testing.T) {
		f := newTCBInfoFixture(t)
		info, err := ParseTDXTCBInfo(tcbInfoJSON(t, `"id":"TDX_03"`, `"id":"tdx_\ufb00"`))
		require.NoError(t, err)
		r := f.withTEETCBSVN(0x06, 0xff, 0x04)
		level, err := info.Evaluate(&f.pck, f.quoteOf(&r), f.currentQE)
		require.NoError(t, err)
		assert.Equal(t, TCBStatusUpToDate, level.Status) // TDX_FF is the former TDX_03, whose first level is SVN 5.
		r = f.withTEETCBSVN(0x04, 0xff, 0x04)
		level, err = info.Evaluate(&f.pck, f.quoteOf(&r), f.currentQE)
		require.NoError(t, err)
		assert.Equal(t, TCBLevel{Status: TCBStatusOutOfDate, AdvisoryIDs: []string{"INTEL-SA-01245", "INTEL-SA-01312"}},
			level)
	})
}

func FuzzParseTDXTCBInfo(f *testing.F) {
	f.Add(tcbInfoJSON(f))
	f.Add(tcbInfoJSON(f, `"tdxModuleIdentities":`, `"x":`))
	f.Add([]byte(`{}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		info, err := ParseTDXTCBInfo(data)
		if err != nil {
			return
		}
		for _, l := range info.TCBLevels {
			for i := range tcbComponentCount {
				if l.SGXSVN[i] > tcbComponentMax || l.TDXSVN[i] > tcbComponentMax {
					t.Fatalf("component above 255: %v", l)
				}
			}
		}
	})
}

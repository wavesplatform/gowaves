package ride

import (
	"slices"
	"strings"
	"testing"

	"github.com/mr-tron/base58"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto/dcap"
)

// Tests of the Ride V10 functions tdxQuoteCollateralKeys (907) and verifyTdxQuote (908) and of the type
// TdxQuoteReport. The verification itself is tested in pkg/crypto/dcap; these tests cover the size limits, the
// arguments and the result. The registration, the scripts and the estimation are tested with the other DCAP
// functions in functions_dcap_internal_test.go.

const tdxTrustMaterialSizeError = "Invalid TDX trust material size"

// Offsets of the TD 1.0 report fields in a version 4 quote: the 48-byte header, then the report body.
const (
	tdxReportOffset     = 48
	tdxMRTDOffset       = tdxReportOffset + 136
	tdxMRConfigIDOffset = tdxReportOffset + 184
	tdxRTMR0Offset      = tdxReportOffset + 328
	tdxRTMR1Offset      = tdxReportOffset + 376
	tdxRTMR2Offset      = tdxReportOffset + 424
	tdxReportDataOffset = tdxReportOffset + 520
	tdxMeasurementSize  = 48
	tdxReportDataSize   = 64
	// tdxSignatureOffset is the quote signature: after the header, the TD 1.0 report of 584 bytes and the length.
	tdxSignatureOffset = tdxReportOffset + 584 + 4
)

// tdxRideKit is a quote with the collateral it verifies against at the time at.
type tdxRideKit struct {
	quote, root, rootCRL, pckCRL, tcb, qe rideByteVector
	at                                    rideInt
}

func loadTDXRideKit(tb testing.TB, dir, quote, tcb, qe string, at int64) tdxRideKit {
	tb.Helper()
	return tdxRideKit{
		quote:   readHearthTestdata(tb, dir+"/"+quote),
		root:    readHearthTestdata(tb, dir+"/root.der"),
		rootCRL: readHearthTestdata(tb, dir+"/root-crl.der"),
		pckCRL:  readHearthTestdata(tb, dir+"/pck-crl.der"),
		tcb:     readHearthTestdata(tb, dir+"/"+tcb),
		qe:      readHearthTestdata(tb, dir+"/"+qe),
		at:      rideInt(at),
	}
}

// startBoostRideKit is the synthetic quote of the Scala StartBoost run at 2026-11-24.
func startBoostRideKit(tb testing.TB) tdxRideKit {
	return loadTDXRideKit(tb, "startboost", "synthetic.quote", "tcb.json", "qe.json", 1795478400000)
}

// maxCollateralRideKit is the max-collateral fixture at 2026-11-25: a quote of 4148 bytes, TCB Info and QE Identity
// bodies of 8192 bytes, and CRLs of 32767 bytes. A quote ends with its signature data, so the quote cannot be padded
// to the size limit of 16384 bytes.
func maxCollateralRideKit(tb testing.TB) tdxRideKit {
	tb.Helper()
	k := loadTDXRideKit(tb, "max-collateral", "synthetic.quote", "tcb.body.json", "qe.body.json", 1795564800000)
	require.Len(tb, k.quote, 4148)
	require.Len(tb, k.tcb, dcap.MaxPCSCollateralSize)
	require.Len(tb, k.qe, dcap.MaxPCSCollateralSize)
	return k
}

func (k tdxRideKit) keysArgs() []rideType { return []rideType{k.quote, k.root, k.rootCRL, k.at} }

func (k tdxRideKit) verifyArgs() []rideType {
	return []rideType{k.quote, k.root, k.rootCRL, k.pckCRL, k.tcb, k.qe, k.at}
}

// expectedReport reads the fields of the TdxQuoteReport from the quote bytes.
func (k tdxRideKit) expectedReport() rideTdxQuoteReport {
	field := func(off, size int) rideByteVector { return slices.Clone(k.quote[off : off+size]) }
	return newRideTdxQuoteReport(
		field(tdxReportDataOffset, tdxReportDataSize),
		field(tdxMRTDOffset, tdxMeasurementSize),
		field(tdxRTMR0Offset, tdxMeasurementSize),
		field(tdxRTMR1Offset, tdxMeasurementSize),
		field(tdxRTMR2Offset, tdxMeasurementSize),
		field(tdxMRConfigIDOffset, tdxMeasurementSize),
	)
}

func zeros(n int) rideByteVector { return make(rideByteVector, n) }

// padQuote returns the quote followed by zeros up to dcap.MaxQuoteSize + extra bytes.
func padQuote(quote rideByteVector, extra int) rideByteVector {
	r := zeros(dcap.MaxQuoteSize + extra)
	copy(r, quote)
	return r
}

func flipByte(b rideByteVector, off int) rideByteVector {
	r := slices.Clone(b)
	r[off] ^= 1
	return r
}

// withArg returns a copy of args with the argument i replaced.
func withArg(args []rideType, i int, v rideType) []rideType {
	r := slices.Clone(args)
	r[i] = v
	return r
}

func TestTdxQuoteCollateralKeysNative(t *testing.T) {
	const name = "tdxQuoteCollateralKeys"
	k := startBoostRideKit(t)
	expected := tuple3{
		el1: rideByteVector{0xb0, 0xc0, 0x6f, 0, 0, 0},
		el2: rideString(dcap.RolePCKPlatform),
		el3: dcapTestRawKey(t, readHearthTestdata(t, "startboost/issuer.der")),
	}
	largest := maxCollateralRideKit(t)
	largestKeys, err := dcap.CollateralKeys(largest.quote, largest.root, largest.rootCRL, int64(largest.at))
	require.NoError(t, err)
	args := k.keysArgs()
	cases := []dcapNativeCase{
		{name: "StartBoost quote", args: args, res: expected},
		{name: "max-collateral quote", args: largest.keysArgs(), res: tuple3{
			el1: rideByteVector(largestKeys.FMSPC),
			el2: rideString(largestKeys.Role),
			el3: rideByteVector(largestKeys.PCKCAKey),
		}},
		{name: "quote padded with zeros to 16384 bytes", args: withArg(largest.keysArgs(), 0, padQuote(largest.quote, 0)),
			err: name + ": trailing quote bytes"},
		{name: "quote padded with zeros to 16385 bytes", args: withArg(largest.keysArgs(), 0, padQuote(largest.quote, 1)),
			err: name + ": invalid TDX quote size"},
		{name: "empty quote", args: withArg(args, 0, rideByteVector{}), err: name + ": invalid TDX quote size"},
		{name: "nonzero byte after the quote", args: withArg(args, 0, append(slices.Clone(k.quote), 1)),
			err: name + ": trailing quote bytes"},
		{name: "zero byte after the quote", args: withArg(args, 0, append(slices.Clone(k.quote), 0)),
			err: name + ": trailing quote bytes"},
		{name: "root of 4097 bytes", args: withArg(args, 1, zeros(maxTdxRootSize+1)),
			err: name + ": " + tdxTrustMaterialSizeError},
		{name: "root CRL of 32769 bytes", args: withArg(args, 2, zeros(maxTdxCRLSize+1)),
			err: name + ": " + tdxTrustMaterialSizeError},
		{name: "other root", args: withArg(args, 1, readHearthTestdata(t, "intel-root.der")),
			err: name + ": unexpected PCK root certificate"},
		{name: "root without its last byte", args: withArg(args, 1, k.root[:len(k.root)-1]),
			err: name + ": unexpected PCK root certificate"},
		{name: "other root CRL", args: withArg(args, 2, readHearthTestdata(t, "dstack-v3/root-crl.der")),
			err: name + ": CRL issuer does not match the certificate"},
		{name: "too early", args: withArg(args, 3, dcapTestMillis(2020, 1, 1)),
			err: name + ": CRL is outside its validity window"},
		{name: "String timestamp", args: withArg(args, 3, rideString("1")),
			err: name + ": unexpected type 'String' of fourth argument"},
	}
	cases = append(cases, dcapArgumentCases(name, args)...)
	runDCAPNativeCases(t, tdxQuoteCollateralKeys, cases)

	// The quote is checked after the sizes of the trust material, and trust material at the limits passes the
	// size check.
	for i, size := range map[int]int{1: maxTdxRootSize, 2: maxTdxCRLSize} {
		_, err = tdxQuoteCollateralKeys(nil, withArg(args, i, zeros(size))...)
		require.Error(t, err)
		assert.NotContains(t, err.Error(), tdxTrustMaterialSizeError, "argument %d", i+1)
		_, err = tdxQuoteCollateralKeys(nil, withArg(withArg(args, 0, rideByteVector{}), i, zeros(size+1))...)
		assert.EqualError(t, err, name+": "+tdxTrustMaterialSizeError, "argument %d", i+1)
	}
}

func TestVerifyTdxQuoteNative(t *testing.T) {
	const name = "verifyTdxQuote"
	k := startBoostRideKit(t)
	largest := maxCollateralRideKit(t)
	args := k.verifyArgs()
	cases := []dcapNativeCase{
		{name: "StartBoost quote", args: args, res: k.expectedReport()},
		{name: "max-collateral quote, bodies of 8192 bytes", args: largest.verifyArgs(),
			res: largest.expectedReport()},
		{name: "quote padded with zeros to 16384 bytes", args: withArg(largest.verifyArgs(), 0, padQuote(largest.quote, 0)),
			err: name + ": trailing quote bytes"},
		{name: "quote padded with zeros to 16385 bytes", args: withArg(largest.verifyArgs(), 0, padQuote(largest.quote, 1)),
			err: name + ": invalid TDX quote size"},
		{name: "zero byte after the quote", args: withArg(args, 0, append(slices.Clone(k.quote), 0)),
			err: name + ": trailing quote bytes"},
		{name: "empty quote", args: withArg(args, 0, rideByteVector{}), err: name + ": invalid TDX quote size"},
		{name: "TCB Info of 8193 bytes", args: withArg(largest.verifyArgs(), 4, append(slices.Clone(largest.tcb), ' ')),
			err: name + ": invalid PCS collateral size"},
		{name: "QE Identity of 8193 bytes", args: withArg(largest.verifyArgs(), 5, append(slices.Clone(largest.qe), ' ')),
			err: name + ": invalid PCS collateral size"},
		{name: "root of 4097 bytes", args: withArg(args, 1, zeros(maxTdxRootSize+1)),
			err: name + ": " + tdxTrustMaterialSizeError},
		{name: "root CRL of 32769 bytes", args: withArg(args, 2, zeros(maxTdxCRLSize+1)),
			err: name + ": " + tdxTrustMaterialSizeError},
		{name: "PCK CRL of 32769 bytes", args: withArg(args, 3, zeros(maxTdxCRLSize+1)),
			err: name + ": " + tdxTrustMaterialSizeError},
		{name: "flipped quote signature", args: withArg(args, 0, flipByte(k.quote, tdxSignatureOffset)),
			err: name + ": invalid TDX report signature: signature does not match"},
		{name: "flipped MRTD", args: withArg(args, 0, flipByte(k.quote, tdxMRTDOffset)),
			err: name + ": invalid TDX report signature: signature does not match"},
		{name: "other root", args: withArg(args, 1, readHearthTestdata(t, "intel-root.der")),
			err: name + ": unexpected PCK root certificate"},
		{name: "root without its last byte", args: withArg(args, 1, k.root[:len(k.root)-1]),
			err: name + ": unexpected PCK root certificate"},
		{name: "TCB Info as QE Identity", args: withArg(args, 5, k.tcb),
			err: name + ": unsupported DCAP collateral profile"},
		{name: "too late", args: withArg(args, 6, dcapTestMillis(2040, 1, 1)),
			err: name + ": invalid PCK certificate chain: CRL is outside its validity window"},
		{name: "String timestamp", args: withArg(args, 6, rideString("1")),
			err: name + ": unexpected type 'String' of seventh argument"},
	}
	cases = append(cases, dcapArgumentCases(name, args)...)
	runDCAPNativeCases(t, verifyTdxQuote, cases)

	// The trust material is checked first, and at the limits it passes the size check.
	for i, size := range map[int]int{1: maxTdxRootSize, 2: maxTdxCRLSize, 3: maxTdxCRLSize} {
		_, err := verifyTdxQuote(nil, withArg(args, i, zeros(size))...)
		require.Error(t, err)
		assert.NotContains(t, err.Error(), tdxTrustMaterialSizeError, "argument %d", i+1)
		bad := withArg(withArg(withArg(args, 0, rideByteVector{}), 4, zeros(dcap.MaxPCSCollateralSize+1)), i,
			zeros(size+1))
		_, err = verifyTdxQuote(nil, bad...)
		assert.EqualError(t, err, name+": "+tdxTrustMaterialSizeError, "argument %d", i+1)
	}
}

func TestVerifyTdxQuoteResultIsACopy(t *testing.T) {
	k := startBoostRideKit(t)
	r, err := verifyTdxQuote(nil, k.verifyArgs()...)
	require.NoError(t, err)
	expected := k.expectedReport()
	for i := range k.quote {
		k.quote[i] = 0
	}
	assert.Equal(t, expected, r)
}

func TestTdxQuoteReportObject(t *testing.T) {
	k := startBoostRideKit(t)
	r, err := verifyTdxQuote(nil, k.verifyArgs()...)
	require.NoError(t, err)
	report, ok := r.(rideTdxQuoteReport)
	require.True(t, ok)
	assert.Equal(t, "TdxQuoteReport", report.instanceOf())

	expected := k.expectedReport()
	for _, f := range []struct {
		name  string
		value rideByteVector
	}{
		{"reportData", expected.reportData},
		{"mrTd", expected.mrTd},
		{"rtmr0", expected.rtmr0},
		{"rtmr1", expected.rtmr1},
		{"rtmr2", expected.rtmr2},
		{"mrConfigId", expected.mrConfigId},
	} {
		v, gErr := report.get(f.name)
		require.NoError(t, gErr, f.name)
		assert.Equal(t, f.value, v, f.name)
	}
	assert.Len(t, expected.reportData, tdxReportDataSize)
	assert.Len(t, expected.mrConfigId, tdxMeasurementSize)
	_, err = report.get("rtmr3")
	assert.EqualError(t, err, "type 'TdxQuoteReport' has no property 'rtmr3'")
	instance, err := report.get("$instance")
	require.NoError(t, err)
	assert.Equal(t, rideString("TdxQuoteReport"), instance)

	assert.True(t, report.eq(expected))
	assert.True(t, report.eq(report.copy()))
	other := expected
	other.rtmr1 = flipByte(other.rtmr1, 0)
	assert.False(t, report.eq(other))
	assert.False(t, report.eq(expected.mrTd))

	// Scala prints a CaseObj in the iteration order of its fields map, a HashMap for six fields.
	b58 := func(b []byte) string { return "base58'" + base58.Encode(b) + "'" }
	assert.Equal(t, strings.Join([]string{
		"TdxQuoteReport(",
		"\trtmr2 = " + b58(expected.rtmr2),
		"\tmrConfigId = " + b58(expected.mrConfigId),
		"\treportData = " + b58(expected.reportData),
		"\trtmr0 = " + b58(expected.rtmr0),
		"\trtmr1 = " + b58(expected.rtmr1),
		"\tmrTd = " + b58(expected.mrTd),
		")",
	}, "\n"), report.String())
}

// The sizes of the trust material are those of Scala CryptoContext; the bounded inputs of the dcap package are
// those of TdxQuoteVerifier.
func TestTdxSizeLimits(t *testing.T) {
	assert.Equal(t, 4096, maxTdxRootSize)
	assert.Equal(t, 32768, maxTdxCRLSize)
	assert.Equal(t, 16384, dcap.MaxQuoteSize)
	assert.Equal(t, 8192, dcap.MaxPCSCollateralSize)
}

package dcap

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"math"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Offsets of the v4 TDX fixture quotes.
const (
	v4SignatureLengthOffset = quoteHeaderSize + td10ReportBodySize                // 632
	v4SignatureDataOffset   = v4SignatureLengthOffset + 4                         // 636
	v4OuterCertTypeOffset   = v4SignatureDataOffset + 2*quoteSignatureSize        // 764
	v4OuterCertSizeOffset   = v4OuterCertTypeOffset + 2                           // 766
	v4InnerOffset           = v4OuterCertSizeOffset + 4                           // 770
	v4AuthLenOffset         = v4InnerOffset + enclaveReportBodySize + 64          // 1218
	v4PCKCertSizeOffset     = v4AuthLenOffset + 2 + 32 + 2                        // 1254, with 32 auth bytes.
	v4PEMOffset             = v4PCKCertSizeOffset + 4                             // 1258
	v3SignatureLengthOffset = quoteHeaderSize + enclaveReportBodySize             // 432
	v3SignatureDataOffset   = v3SignatureLengthOffset + 4                         // 436
	v3QEReportOffset        = v3SignatureDataOffset + 2*quoteSignatureSize        // 564
	v5PrefixSize            = 6                                                   // Body type and size.
	td15ExtraSize           = td15ReportBodySize - td10ReportBodySize             // 64
	v5SignatureLengthOffset = quoteHeaderSize + v5PrefixSize + td15ReportBodySize // 702
)

func hexFixture(t testing.TB, elem ...string) []byte {
	t.Helper()
	data := readTestdata(t, elem...)
	b, err := hex.DecodeString(strings.TrimSpace(string(data)))
	require.NoError(t, err)
	return b
}

func mustHex(t testing.TB, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	require.NoError(t, err)
	return b
}

// v4Frame is Scala's DcapFixtures.v4Frame: the declared frame of a version 4 quote captured in a larger buffer, the
// first 636 + (length at 632) bytes.
func v4Frame(t testing.TB, raw []byte) []byte {
	t.Helper()
	require.Greater(t, len(raw), v4SignatureDataOffset)
	n := v4SignatureDataOffset + int(u32At(raw, v4SignatureLengthOffset))
	require.LessOrEqual(t, n, len(raw))
	return raw[:n:n]
}

// capturedV4Padding is what a captured version 4 quote has after its PEM: one NUL and 70 spare buffer bytes.
const capturedV4Padding = 71

// canonicalV4 is Scala's CollateralRegistrationTest.canonicalV4. A version 4 quote with 32 authentication bytes,
// captured from hardware, ends with a NUL after the PEM and 70 bytes of buffer padding. canonicalV4 drops those 71
// zero bytes and decreases the signature length (632), the type 6 length (766) and the type 5 length (1254) by one.
func canonicalV4(t testing.TB, raw []byte) []byte {
	t.Helper()
	require.Greater(t, len(raw), v4PEMOffset+capturedV4Padding)
	n := len(raw) - capturedV4Padding
	require.True(t, allZero(raw[n:]), "a captured quote ends with 71 zero bytes")
	quote := slices.Clone(raw[:n])
	for _, off := range []int{v4SignatureLengthOffset, v4OuterCertSizeOffset, v4PCKCertSizeOffset} {
		require.EqualValues(t, n-off-4+1, u32At(quote, off), "length at %d", off)
		putU32(quote, off, u32At(quote, off)-1)
	}
	return quote
}

// dcapQuote returns a quote of testdata/dcap. The version 4 quotes there are captured in larger buffers; as Scala's
// DcapFixtures does, it returns only their frames.
func dcapQuote(t testing.TB, name string) []byte {
	t.Helper()
	raw := hexFixture(t, "dcap", name)
	if binary.LittleEndian.Uint16(raw) == 4 {
		return v4Frame(t, raw)
	}
	return raw
}

func quoteV3(t testing.TB) []byte { return dcapQuote(t, "quotev3.hex") }

// quoteV4 is the frame of quotev4.hex: 4935 bytes, its PEM without a NUL at the end.
func quoteV4(t testing.TB) []byte { return dcapQuote(t, "quotev4.hex") }

// testnetQuote is Scala's DcapFixtures.testnetQuote, the frame of testnet-startboost-51018.hex.
func testnetQuote(t testing.TB) *Quote {
	t.Helper()
	q, err := ParseQuote(dcapQuote(t, "testnet-startboost-51018.hex"))
	require.NoError(t, err)
	return q
}

func u32At(b []byte, off int) uint32 { return binary.LittleEndian.Uint32(b[off:]) }

func putU32(b []byte, off int, v uint32) { binary.LittleEndian.PutUint32(b[off:], v) }

func putU16(b []byte, off int, v uint16) { binary.LittleEndian.PutUint16(b[off:], v) }

// Values of the extra TD 1.5 fields in the version 5 quote built by quoteV5TD15.
const (
	testTEETCBSVN2  = "05010200000000000000000000000000"
	testMRServiceTD = "383c87d3bbb047b2d171eaca95312ede99f258088dc788f6ae2ccf8b6dd848fe" +
		"8d47629e08b3f6cbd4a00dd47a5a033d"
)

// quoteV5 turns the v4 TD 1.0 quote into a version 5 quote: the body type and size go between the header and the
// body, and extra is appended to the body. The signatures are not valid any more, the structure is.
func quoteV5(t testing.TB, bodyType uint16, bodySize uint32, extra []byte) []byte {
	t.Helper()
	v4 := quoteV4(t)
	out := make([]byte, 0, len(v4)+v5PrefixSize+len(extra))
	out = append(out, v4[:quoteHeaderSize]...)
	putU16(out, 0, quoteVersionWithExplicitBody)
	out = binary.LittleEndian.AppendUint16(out, bodyType)
	out = binary.LittleEndian.AppendUint32(out, bodySize)
	out = append(out, v4[quoteHeaderSize:v4SignatureLengthOffset]...)
	out = append(out, extra...)
	return append(out, v4[v4SignatureLengthOffset:]...)
}

// quoteV5TD15 is a TD 1.5 quote built from the v4 quote with known values in the TD 1.5 fields; the real
// quotev5.dat is read by TestQuoteFixtureFrames.
func quoteV5TD15(t testing.TB) []byte {
	return quoteV5(t, quoteBodyTypeTD15, td15ReportBodySize, mustHex(t, testTEETCBSVN2+testMRServiceTD))
}

// quoteV5SGX combines the header and body of the v3 SGX quote with the signature data of the v4 quote.
func quoteV5SGX(t testing.TB) []byte {
	t.Helper()
	v3, v4 := quoteV3(t), quoteV4(t)
	out := slices.Clone(v3[:quoteHeaderSize])
	putU16(out, 0, quoteVersionWithExplicitBody)
	out = binary.LittleEndian.AppendUint16(out, quoteBodyTypeSGX)
	out = binary.LittleEndian.AppendUint32(out, enclaveReportBodySize)
	out = append(out, v3[quoteHeaderSize:v3SignatureLengthOffset]...)
	return append(out, v4[v4SignatureLengthOffset:]...)
}

func TestParseQuoteV3SGX(t *testing.T) {
	data := quoteV3(t)
	q, err := ParseQuote(data)
	require.NoError(t, err)

	assert.EqualValues(t, 3, q.Header.Version)
	assert.EqualValues(t, 2, q.Header.AttestationKeyType)
	assert.Equal(t, SGXTEEType, q.Header.TEEType)
	assert.EqualValues(t, 9, q.Header.QESVN)
	assert.EqualValues(t, 14, q.Header.PCESVN)
	assert.Equal(t, []byte(intelQEVendorID), q.Header.QEVendorID)
	assert.Len(t, q.Header.UserData, quoteUserDataSize)

	body, ok := q.Body.(*EnclaveReportBody)
	require.True(t, ok)
	assert.Equal(t, mustHex(t, "a4f45c39dac622cb1dd32ddb35a52ec92db41d0fa88a1c911c49e59c534f61cd"), body.MREnclave)
	assert.Equal(t, mustHex(t, "8f2dbc0f9c5d3378d596974b2deed1f93223cc49242899f83809bcc92546132c"), body.MRSigner)
	assert.Zero(t, body.ISVProdID)
	assert.Zero(t, body.ISVSVN)

	assert.Equal(t, mustHex(t, "0241b027"), q.Signature.QuoteSignature[:4])
	assert.Equal(t, mustHex(t, "b1fb4d19"), q.Signature.AttestationKey[:4])
	assert.EqualValues(t, 5, q.Signature.CertData.KeyType)
	assert.True(t, q.Signature.CertData.IsPCKCertChain())
	assert.True(t, bytes.HasPrefix(q.Signature.CertData.Data, []byte("-----BEGIN CERTIFICATE-----")))

	// Header (48) and SGX body (384): the exact bytes the quote signature covers.
	assert.Len(t, q.SignedMessage, 432)
	assert.Equal(t, data[:432], q.SignedMessage)
	assert.Len(t, q.Signature.QEReportMessage, 384)
	assert.Equal(t, data[v3QEReportOffset:v3QEReportOffset+384], q.Signature.QEReportMessage)
}

func TestParseQuoteV4TD10(t *testing.T) {
	// Scala "parses the v4 TDX TD 1.0 quote extracted from a larger buffer".
	data := quoteV4(t)
	require.Len(t, data, 4935)

	q, err := ParseQuote(data)
	require.NoError(t, err)

	assert.EqualValues(t, 4, q.Header.Version)
	assert.Equal(t, TDXTEEType, q.Header.TEEType)

	body, ok := q.Body.(*TD10ReportBody)
	require.True(t, ok)
	assert.Equal(t, mustHex(t, "04010700000000000000000000000000"), body.TEETCBSVN)
	assert.Equal(t, mustHex(t, "ffc97a88587660fb04e1f7c851300c96ae0b5a463ac46d035d16c2d9f36d0ed1"+
		"d23775bcbd27deb219e3a3cc28023895"), body.MRSeam)
	assert.Equal(t, mustHex(t, "935be7742dd89c6a4df6dba8353d89041ae0f052beef993b1e7f4524d3bc5765"+
		"0df20e5582158352e1240b3f1fed55d8"), body.MRTD)
	assert.Equal(t, make([]byte, quoteMeasurementSize), body.RTMR0)

	// The outer frame of type 6 is a wrapper; the exposed cert data is the nested PCK chain (type 5).
	assert.EqualValues(t, 5, q.Signature.CertData.KeyType)
	assert.True(t, q.Signature.CertData.IsPCKCertChain())

	// Header (48) and TD 1.0 body (584).
	assert.Len(t, q.SignedMessage, 632)
	assert.Equal(t, data[:632], q.SignedMessage)
	assert.Len(t, q.Signature.QEReportMessage, 384)
	assert.Equal(t, data[v4InnerOffset:v4InnerOffset+384], q.Signature.QEReportMessage)
	authLen := int(binary.LittleEndian.Uint16(data[v4AuthLenOffset:]))
	assert.Equal(t, data[v4AuthLenOffset+2:v4AuthLenOffset+2+authLen], q.Signature.AuthData)
}

func TestParseQuoteV5TD15(t *testing.T) {
	data := quoteV5TD15(t)
	q, err := ParseQuote(data)
	require.NoError(t, err)

	assert.EqualValues(t, 5, q.Header.Version)
	assert.Equal(t, TDXTEEType, q.Header.TEEType)
	body, ok := q.Body.(*TD15ReportBody)
	require.True(t, ok)
	assert.Equal(t, mustHex(t, "935be7742dd89c6a4df6dba8353d89041ae0f052beef993b1e7f4524d3bc5765"+
		"0df20e5582158352e1240b3f1fed55d8"), body.TD10.MRTD)
	assert.Equal(t, mustHex(t, testTEETCBSVN2), body.TEETCBSVN2)
	assert.Equal(t, mustHex(t, testMRServiceTD), body.MRServiceTD)
	assert.EqualValues(t, 5, q.Signature.CertData.KeyType)

	// Header (48), body type and size prefix (6) and TD 1.5 body (648).
	assert.Len(t, q.SignedMessage, 702)
	assert.Equal(t, data[:702], q.SignedMessage)
	assert.Len(t, q.Signature.QEReportMessage, 384)
}

func TestParseQuoteV5TD10AndSGX(t *testing.T) {
	q, err := ParseQuote(quoteV5(t, quoteBodyTypeTD10, td10ReportBodySize, nil))
	require.NoError(t, err)
	require.IsType(t, &TD10ReportBody{}, q.Body)
	assert.Len(t, q.SignedMessage, quoteHeaderSize+v5PrefixSize+td10ReportBodySize)

	q, err = ParseQuote(quoteV5SGX(t))
	require.NoError(t, err)
	sgx, ok := q.Body.(*EnclaveReportBody)
	require.True(t, ok)
	assert.Equal(t, mustHex(t, "a4f45c39dac622cb1dd32ddb35a52ec92db41d0fa88a1c911c49e59c534f61cd"), sgx.MREnclave)
	assert.Len(t, q.SignedMessage, quoteHeaderSize+v5PrefixSize+enclaveReportBodySize)
}

// Scala "requires exactly one quote even when the rest of the buffer is zero".
func TestParseQuoteRequiresExactlyOneQuote(t *testing.T) {
	padded := hexFixture(t, "dcap", "quotev4.hex")
	require.Len(t, padded, 8000)
	v4 := quoteV4(t)
	for name, input := range map[string][]byte{
		"whole buffer":    padded,
		"frame and 0x00":  append(slices.Clone(v4), 0),
		"frame and 0x01":  append(slices.Clone(v4), 1),
		"frame twice":     slices.Concat(v4, v4),
		"v3 and 0x00":     append(quoteV3(t), 0),
		"v5 TD 1.5 and 0": append(quoteV5TD15(t), 0),
	} {
		_, err := ParseQuote(input)
		assert.ErrorIs(t, err, errTrailingQuoteBytes, name)
		assert.EqualError(t, err, "trailing quote bytes", name)
	}
}

// The captured quotes are rejected as they are and parse as canonicalV4 makes them; the synthetic quotes are
// canonical already.
func TestParseQuoteFixtures(t *testing.T) {
	for _, tc := range []struct {
		path     []string
		captured bool
	}{
		{[]string{"dcap", "testnet-startboost-51018.hex"}, true},
		{[]string{"hearth", "startboost", "hearth-testnet.quote"}, true},
		{[]string{"hearth", "dstack-v3", "a.quote.bin"}, true},
		{[]string{"hearth", "dstack-v3", "b.quote.bin"}, true},
		{[]string{"hearth", "startboost", "synthetic.quote"}, false},
		{[]string{"hearth", "max-collateral", "synthetic.quote"}, false},
		{[]string{"hearth", "devnet", "quote.bin"}, false},
	} {
		t.Run(path.Join(tc.path...), func(t *testing.T) {
			var data []byte
			if strings.HasSuffix(tc.path[len(tc.path)-1], ".hex") {
				data = hexFixture(t, tc.path...)
			} else {
				data = readTestdata(t, tc.path...)
			}
			if tc.captured {
				_, err := ParseQuote(data)
				require.ErrorIs(t, err, errTrailingQuoteBytes)
				frame := v4Frame(t, data)
				assert.Len(t, frame, len(data)-capturedV4Padding+1)
				assert.Zero(t, frame[len(frame)-1], "the PEM ends with a NUL")
				_, err = ParseQuote(frame)
				require.NoError(t, err)
				data = canonicalV4(t, data)
			} else {
				assert.Equal(t, data, v4Frame(t, data))
			}
			q, err := ParseQuote(data)
			require.NoError(t, err)
			assert.EqualValues(t, 4, q.Header.Version)
			assert.Equal(t, TDXTEEType, q.Header.TEEType)
			assert.IsType(t, &TD10ReportBody{}, q.Body)
			assert.Equal(t, data[:632], q.SignedMessage)
			assert.True(t, q.Signature.CertData.IsPCKCertChain())
			pem := q.Signature.CertData.Data
			assert.True(t, bytes.HasPrefix(pem, []byte("-----BEGIN CERTIFICATE-----")))
			assert.True(t, bytes.HasSuffix(pem, []byte("-----END CERTIFICATE-----\n")))
		})
	}
}

func TestQuoteFixtureFrames(t *testing.T) {
	quotev5 := readTestdata(t, "dcap", "quotev5.dat")
	assert.Len(t, quotev5, 5006)
	q, err := ParseQuote(quotev5)
	require.NoError(t, err)
	assert.EqualValues(t, 5, q.Header.Version)
	assert.IsType(t, &TD15ReportBody{}, q.Body)
	assert.Len(t, q.Signature.CertData.Data, 3678)

	assert.Len(t, quoteV3(t), v3SignatureDataOffset+int(u32At(quoteV3(t), v3SignatureLengthOffset)))
	assert.Len(t, dcapQuote(t, "testnet-startboost-51018.hex"), 4936)
	assert.Len(t, canonicalV4(t, hexFixture(t, "dcap", "testnet-startboost-51018.hex")), 4935)
	assert.Len(t, canonicalV4(t, readTestdata(t, "hearth", "dstack-v3", "a.quote.bin")), 4939)
}

// Scala "rejects truncated, oversized and overflowing signature and certification lengths".
func TestParseQuoteRejectsFrameLengths(t *testing.T) {
	v4 := quoteV4(t)
	for _, off := range []int{v4SignatureLengthOffset, v4OuterCertSizeOffset, v4PCKCertSizeOffset} {
		size := u32At(v4, off)
		for _, invalid := range []uint32{0, size - 1, size + 1, math.MaxInt32, math.MaxInt32 + 1, math.MaxUint32} {
			mutated := slices.Clone(v4)
			putU32(mutated, off, invalid)
			_, err := ParseQuote(mutated)
			assert.Error(t, err, "offset %d, size %d", off, invalid)
		}
	}
}

// Scala "rejects zero padding inside either enclosing frame".
func TestParseQuoteRejectsPaddingInFrames(t *testing.T) {
	v4 := quoteV4(t)
	for _, tc := range []struct {
		offsets []int
		err     string
	}{
		{[]int{v4SignatureLengthOffset}, "signature data has 1 trailing bytes"},
		{[]int{v4SignatureLengthOffset, v4OuterCertSizeOffset}, "quoting enclave cert data has 1 trailing bytes"},
	} {
		padded := append(slices.Clone(v4), 0)
		for _, off := range tc.offsets {
			putU32(padded, off, u32At(v4, off)+1)
		}
		_, err := ParseQuote(padded)
		assert.EqualError(t, err, tc.err)
	}
}

func TestParseQuoteRejects(t *testing.T) {
	v3 := quoteV3(t)
	v4 := quoteV4(t)
	v4SigLen := u32At(v4, v4SignatureLengthOffset)
	v4SigEnd := v4SignatureDataOffset + int(v4SigLen)
	v4OuterSize := u32At(v4, v4OuterCertSizeOffset)
	v3SigLen := u32At(v3, v3SignatureLengthOffset)
	v3SigEnd := v3SignatureDataOffset + int(v3SigLen)
	require.Len(t, v3, v3SigEnd, "the v3 fixture has no trailing bytes")
	require.Len(t, v4, v4SigEnd, "quoteV4 is the frame of the fixture")

	mutate := func(src []byte, f func(b []byte)) []byte {
		b := slices.Clone(src)
		f(b)
		return b
	}
	// insertAt puts one zero byte at off.
	insertAt := func(src []byte, off int) []byte {
		return slices.Insert(slices.Clone(src), off, 0)
	}

	tests := []struct {
		name string
		data []byte
		err  string
	}{
		{"empty", nil, "buffer underflow: need 2 bytes, only 0 remaining"},
		{"shorter than the header", v4[:10], "buffer underflow: need 2 bytes, only 0 remaining"},
		{"header only", v4[:quoteHeaderSize], "buffer underflow: need 16 bytes, only 0 remaining"},
		{"truncated body", v4[:quoteHeaderSize+100], "buffer underflow: need 48 bytes, only 36 remaining"},
		{"no signature length", v4[:v4SignatureLengthOffset], "buffer underflow: need 4 bytes, only 0 remaining"},
		{"truncated signature", v4[:v4SignatureLengthOffset+4+100], "buffer underflow: need 4299 bytes, only 100 remaining"},
		{"truncated v3 signature", v3[:len(v3)-1], "buffer underflow: need 4298 bytes, only 4297 remaining"},
		{"version 2", mutate(v4, func(b []byte) { putU16(b, 0, 2) }), "unsupported quote version: 2"},
		{"version 6", mutate(v4, func(b []byte) { putU16(b, 0, 6) }), "unsupported quote version: 6"},
		{"attestation key type 3", mutate(v4, func(b []byte) { putU16(b, 2, 3) }), "unsupported attestation key type: 3"},
		{"QE vendor id other than Intel's", mutate(v4, func(b []byte) { b[12] ^= 1 }),
			"unsupported QE vendor id: 929a7233f79c4ca9940a0db3957f0607"},
		{"unsupported TEE type", mutate(v4, func(b []byte) { putU32(b, 4, 1) }), "unsupported TEE type: 0x00000001"},
		{"SGX TEE type with a TDX body", mutate(v4, func(b []byte) { putU32(b, 4, SGXTEEType) }),
			"buffer underflow: need 64 bytes, only 0 remaining"},
		{"declared signature length shorter",
			mutate(v4, func(b []byte) { putU32(b, v4SignatureLengthOffset, v4SigLen-1) }),
			"buffer underflow: need 4165 bytes, only 4164 remaining"},
		{"declared signature length longer",
			mutate(v4, func(b []byte) { putU32(b, v4SignatureLengthOffset, v4SigLen+1) }),
			"buffer underflow: need 4300 bytes, only 4299 remaining"},
		{"v3 declared signature length shorter",
			mutate(v3, func(b []byte) { putU32(b, v3SignatureLengthOffset, v3SigLen-1) }),
			"buffer underflow: need 3682 bytes, only 3681 remaining"},
		{"v3 declared signature length longer",
			mutate(v3, func(b []byte) { putU32(b, v3SignatureLengthOffset, v3SigLen+1) }),
			"buffer underflow: need 4299 bytes, only 4298 remaining"},
		{"signature length above Int.MaxValue",
			mutate(v4, func(b []byte) { putU32(b, v4SignatureLengthOffset, math.MaxInt32+1) }),
			"signature length overflow: 2147483648"},
		{"signature length 0xffffffff",
			mutate(v4, func(b []byte) { putU32(b, v4SignatureLengthOffset, math.MaxUint32) }),
			"signature length overflow: 4294967295"},
		{"byte after the signature data", append(slices.Clone(v4), 0x80), "trailing quote bytes"},
		{"v3 bytes after the signature data", append(slices.Clone(v3), 0, 1), "trailing quote bytes"},
		{"outer cert data type 5", mutate(v4, func(b []byte) { putU16(b, v4OuterCertTypeOffset, 5) }),
			"expected cert key type 6 (ECDSA sig aux data), got 5"},
		{"outer cert data size above Int.MaxValue",
			mutate(v4, func(b []byte) { putU32(b, v4OuterCertSizeOffset, math.MaxInt32+1) }),
			"cert data size overflow: 2147483648"},
		{"outer cert data shorter than its content",
			mutate(v4, func(b []byte) { putU32(b, v4OuterCertSizeOffset, v4OuterSize-1) }),
			"buffer underflow: need 3677 bytes, only 3676 remaining"},
		{"trailing byte in v4 signature data", mutate(insertAt(v4, v4SigEnd), func(b []byte) {
			putU32(b, v4SignatureLengthOffset, v4SigLen+1)
		}),
			"signature data has 1 trailing bytes"},
		{"trailing byte in v4 inner cert data", mutate(insertAt(v4, v4SigEnd), func(b []byte) {
			putU32(b, v4SignatureLengthOffset, v4SigLen+1)
			putU32(b, v4OuterCertSizeOffset, v4OuterSize+1)
		}),
			"quoting enclave cert data has 1 trailing bytes"},
		{"trailing byte in v3 signature data", mutate(insertAt(v3, v3SigEnd), func(b []byte) {
			putU32(b, v3SignatureLengthOffset, v3SigLen+1)
		}),
			"signature data has 1 trailing bytes"},
		{"auth data longer than the frame", mutate(v4, func(b []byte) { putU16(b, v4AuthLenOffset, math.MaxUint16) }),
			"buffer underflow: need 65535 bytes, only 3715 remaining"},
		{"v5 truncated before the body size", quoteV5TD15(t)[:quoteHeaderSize+4],
			"buffer underflow: need 4 bytes, only 2 remaining"},
		{"v5 body type 0", quoteV5(t, 0, td10ReportBodySize, nil), "unsupported quote body type: 0"},
		{"v5 body type 4", quoteV5(t, 4, td10ReportBodySize, nil), "unsupported quote body type: 4"},
		{"v5 body type 1 with TDX TEE type", quoteV5(t, quoteBodyTypeSGX, enclaveReportBodySize, nil),
			"quote body type 1 must be SGX TEE type"},
		{"v5 body type 2 with the TD 1.5 size", quoteV5(t, quoteBodyTypeTD10, td15ReportBodySize, nil),
			"body size mismatch for TDX TEE type: 648"},
		{"v5 body type 3 with the TD 1.0 size",
			quoteV5(t, quoteBodyTypeTD15, td10ReportBodySize, make([]byte, td15ExtraSize)),
			"body size mismatch for TDX TEE type: 584"},
		{"v5 body type 3 without the TD 1.5 fields", quoteV5(t, quoteBodyTypeTD15, td15ReportBodySize, nil),
			"buffer underflow: need 1530939774 bytes, only 4235 remaining"},
		{"v5 body type 2 with SGX TEE type",
			mutate(quoteV5(t, quoteBodyTypeTD10, td10ReportBodySize, nil), func(b []byte) { putU32(b, 4, SGXTEEType) }),
			"quote body type 2 must be TDX TEE type"},
		{"v5 body type 3 with SGX TEE type",
			mutate(quoteV5TD15(t), func(b []byte) { putU32(b, 4, SGXTEEType) }),
			"quote body type 3 must be TDX TEE type"},
		{"v5 body type 1 size mismatch",
			mutate(quoteV5SGX(t), func(b []byte) { putU32(b, quoteHeaderSize+2, enclaveReportBodySize+1) }),
			"body size mismatch for SGX TEE type: 385"},
		{"v3 header with the v4 signature layout",
			mutate(v4, func(b []byte) { putU16(b, 0, quoteVersionWithV3Signature) }),
			"buffer underflow: need 51360 bytes, only 3721 remaining"},
		{"v4 header with the v3 signature layout",
			mutate(v3, func(b []byte) { putU16(b, 0, 4) }),
			"cert data size overflow: 4294905616"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseQuote(tc.data)
			assert.EqualError(t, err, tc.err)
		})
	}
	// The v5 TD 1.5 quote is well-formed when the signature length is at its offset.
	assert.Equal(t, quoteV4(t)[v4SignatureLengthOffset:v4SignatureLengthOffset+4],
		quoteV5TD15(t)[v5SignatureLengthOffset:v5SignatureLengthOffset+4])
}

func FuzzParseQuote(f *testing.F) {
	f.Add(quoteV3(f))
	f.Add(quoteV4(f))
	f.Add(quoteV5TD15(f))
	f.Add(quoteV5SGX(f))
	f.Add(dcapQuote(f, "testnet-startboost-51018.hex"))
	f.Add(hexFixture(f, "dcap", "testnet-startboost-51018.hex"))
	f.Add(readTestdata(f, "dcap", "quotev5.dat"))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, data []byte) {
		q, err := ParseQuote(data)
		if err != nil {
			return
		}
		if !bytes.HasPrefix(data, q.SignedMessage) {
			t.Fatal("signed message is not a prefix of the input")
		}
		sigLen := int(binary.LittleEndian.Uint32(data[len(q.SignedMessage):]))
		if len(data) != len(q.SignedMessage)+u32Size+sigLen {
			t.Fatalf("input of %d bytes does not end with the signature data", len(data))
		}
		switch len(q.SignedMessage) {
		case quoteHeaderSize + enclaveReportBodySize, quoteHeaderSize + td10ReportBodySize,
			quoteHeaderSize + v5PrefixSize + enclaveReportBodySize,
			quoteHeaderSize + v5PrefixSize + td10ReportBodySize,
			quoteHeaderSize + v5PrefixSize + td15ReportBodySize:
		default:
			t.Fatalf("unexpected signed message length %d", len(q.SignedMessage))
		}
		if len(q.Signature.QEReportMessage) != enclaveReportBodySize {
			t.Fatalf("unexpected QE report length %d", len(q.Signature.QEReportMessage))
		}
	})
}

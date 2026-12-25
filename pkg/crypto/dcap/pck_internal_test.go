package dcap

import (
	"bytes"
	"crypto/x509"
	"encoding/asn1"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// pckChain returns the certificates of the PCK chain in the quote fixture, as Scala's DcapFixtures.terminatedChain
// reads them: the certification data of the captured quotes ends with a NUL, which is dropped.
func pckChain(t testing.TB, name string) []*x509.Certificate {
	t.Helper()
	q, err := ParseQuote(dcapQuote(t, name))
	require.NoError(t, err)
	data := q.Signature.CertData.Data
	require.NotEmpty(t, data)
	require.Zero(t, data[len(data)-1])
	certs, err := ParsePCKChain(data[:len(data)-1])
	require.NoError(t, err)
	return certs
}

// Ported from Scala's PckCertificateTest.
func TestReadPCKTCB(t *testing.T) {
	t.Run("reads the FMSPC of a PCK leaf", func(t *testing.T) {
		certs := pckChain(t, "quotev3.hex")
		tcb, err := ReadPCKTCB(certs[0])
		require.NoError(t, err)
		assert.Equal(t, mustHex(t, "00606a000000"), tcb.FMSPC)
	})
	t.Run("reads the platform's TCB components of a PCK leaf", func(t *testing.T) {
		certs := pckChain(t, "testnet-startboost-51018.hex")
		tcb, err := ReadPCKTCB(certs[0])
		require.NoError(t, err)
		assert.Equal(t, PCKTCB{
			FMSPC:  mustHex(t, "b0c06f000000"),
			PCEID:  mustHex(t, "0000"),
			CPUSVN: [16]int{4, 4, 2, 2, 4, 1, 0, 5, 0, 0, 0, 0, 0, 0, 0, 0},
			PCESVN: 11,
		}, tcb)
	})
	t.Run("rejects a certificate with no SGX extension", func(t *testing.T) {
		certs := pckChain(t, "testnet-startboost-51018.hex")
		_, err := ReadPCKTCB(certs[len(certs)-1])
		assert.EqualError(t, err, "PCK certificate has no SGX extension")
	})
}

// derTLV encodes one DER element with the given tag and the concatenation of parts as content.
func derTLV(tag byte, parts ...[]byte) []byte {
	content := slices.Concat(parts...)
	n := len(content)
	switch {
	case n < 0x80:
		return slices.Concat([]byte{tag, byte(n)}, content)
	case n < 0x100:
		return slices.Concat([]byte{tag, 0x81, byte(n)}, content)
	default:
		return slices.Concat([]byte{tag, 0x82, byte(n >> 8), byte(n)}, content)
	}
}

func derOID(t testing.TB, oid asn1.ObjectIdentifier) []byte {
	b, err := asn1.Marshal(oid)
	require.NoError(t, err)
	return b
}

func derInt(t testing.TB, n int) []byte {
	b, err := asn1.Marshal(n)
	require.NoError(t, err)
	return b
}

func sgxEntry(t testing.TB, oid asn1.ObjectIdentifier, value []byte) []byte {
	return derTLV(0x30, derOID(t, oid), value)
}

func sgxOID(arcs ...int) asn1.ObjectIdentifier {
	return oidSGXField(arcs...)
}

// sgxTCBEntries returns the entries of a TCB field with the CPU SVN components 1 to 16, the PCE SVN 11 and the
// CPU SVN octets, as Intel encodes them.
func sgxTCBEntries(t testing.TB) [][]byte {
	cpuSVN := []int{4, 4, 2, 2, 4, 1, 0, 5, 0, 0, 0, 0, 0, 0, 0, 0}
	var entries [][]byte
	for i, c := range cpuSVN {
		entries = append(entries, sgxEntry(t, sgxOID(2, i+1), derInt(t, c)))
	}
	entries = append(entries,
		sgxEntry(t, sgxOID(2, 17), derInt(t, 11)),
		sgxEntry(t, sgxOID(2, 18), derTLV(0x04, []byte{4, 4, 2, 2, 4, 1, 0, 5, 0, 0, 0, 0, 0, 0, 0, 0})),
	)
	return entries
}

// sgxExtension builds an SGX extension value in Intel's layout: PPID, TCB, PCE ID, FMSPC and SGX type.
func sgxExtension(t testing.TB, tcb []byte, extra ...[]byte) []byte {
	return derTLV(0x30, sgxExtensionContent(t, tcb, extra...))
}

func sgxExtensionContent(t testing.TB, tcb []byte, extra ...[]byte) []byte {
	entries := [][]byte{
		sgxEntry(t, sgxOID(1), derTLV(0x04, make([]byte, 16))),
		sgxEntry(t, sgxOID(2), tcb),
		sgxEntry(t, sgxOID(3), derTLV(0x04, []byte{0, 0})),
		sgxEntry(t, sgxOID(4), derTLV(0x04, mustHex(t, "b0c06f000000"))),
		sgxEntry(t, sgxOID(5), derTLV(0x0a, []byte{0})),
	}
	return slices.Concat(append(entries, extra...)...)
}

func TestReadPCKTCBValue(t *testing.T) {
	expected := PCKTCB{
		FMSPC:  mustHex(t, "b0c06f000000"),
		PCEID:  mustHex(t, "0000"),
		CPUSVN: [16]int{4, 4, 2, 2, 4, 1, 0, 5, 0, 0, 0, 0, 0, 0, 0, 0},
		PCESVN: 11,
	}
	tcb := func(entries ...[]byte) []byte { return derTLV(0x30, slices.Concat(entries...)) }
	withComponent := func(n int, value []byte) []byte {
		entries := sgxTCBEntries(t)
		entries[n-1] = sgxEntry(t, sgxOID(2, n), value)
		return tcb(entries...)
	}
	valid := tcb(sgxTCBEntries(t)...)
	for _, tc := range []struct {
		name  string
		value []byte
		want  *PCKTCB
	}{
		{name: "Intel layout", value: sgxExtension(t, valid), want: &expected},
		{name: "the last FMSPC wins", want: &PCKTCB{
			FMSPC: mustHex(t, "00606a000000"), PCEID: expected.PCEID, CPUSVN: expected.CPUSVN, PCESVN: 11,
		}, value: sgxExtension(t, valid, sgxEntry(t, sgxOID(4), derTLV(0x04, mustHex(t, "00606a000000"))))},
		{name: "the last component wins", want: &PCKTCB{
			FMSPC: expected.FMSPC, PCEID: expected.PCEID, CPUSVN: expected.CPUSVN, PCESVN: 12,
		}, value: sgxExtension(t, tcb(append(sgxTCBEntries(t), sgxEntry(t, sgxOID(2, 17), derInt(t, 12)))...))},
		{name: "elements after an entry's value are ignored", want: &expected, value: sgxExtension(t, valid,
			derTLV(0x30, derOID(t, sgxOID(9)), derTLV(0x05), derTLV(0x01, []byte{0xff})))},
		{name: "a constructed FMSPC", want: &expected, value: derTLV(0x30,
			sgxEntry(t, sgxOID(2), valid),
			sgxEntry(t, sgxOID(3), derTLV(0x04, []byte{0, 0})),
			sgxEntry(t, sgxOID(4), derTLV(0x24, derTLV(0x04, mustHex(t, "b0c06f")), derTLV(0x04, mustHex(t, "000000")))),
		)},
		{name: "an indefinite length", want: &expected, value: slices.Concat(
			[]byte{0x30, 0x80}, sgxExtensionContent(t, valid), []byte{0, 0})},
		{name: "a PCE SVN of 65535", want: &PCKTCB{
			FMSPC: expected.FMSPC, PCEID: expected.PCEID, CPUSVN: expected.CPUSVN, PCESVN: 65535,
		}, value: sgxExtension(t, withComponent(17, derInt(t, 65535)))},
		{name: "no FMSPC", value: derTLV(0x30, sgxEntry(t, sgxOID(2), valid),
			sgxEntry(t, sgxOID(3), derTLV(0x04, []byte{0, 0})))},
		{name: "no TCB", value: derTLV(0x30, sgxEntry(t, sgxOID(3), derTLV(0x04, []byte{0, 0})),
			sgxEntry(t, sgxOID(4), derTLV(0x04, mustHex(t, "b0c06f000000"))))},
		{name: "a short FMSPC", value: sgxExtension(t, valid, sgxEntry(t, sgxOID(4), derTLV(0x04, mustHex(t, "b0c06f00"))))},
		{name: "a long PCE ID", value: sgxExtension(t, valid, sgxEntry(t, sgxOID(3), derTLV(0x04, []byte{0, 0, 0})))},
		{name: "an FMSPC that is not an OCTET STRING", value: sgxExtension(t, valid, sgxEntry(t, sgxOID(4), derInt(t, 1)))},
		{name: "a missing component", value: sgxExtension(t, tcb(sgxTCBEntries(t)[1:]...))},
		{name: "a component of 256", value: sgxExtension(t, withComponent(3, derInt(t, 256)))},
		{name: "a negative component", value: sgxExtension(t, withComponent(3, derInt(t, -1)))},
		{name: "a PCE SVN of 65536", value: sgxExtension(t, withComponent(17, derInt(t, 65536)))},
		{name: "a five-byte component", value: sgxExtension(t, withComponent(1, derTLV(0x02, []byte{0, 0x80, 0, 0, 0})))},
		{name: "an ENUMERATED component", value: sgxExtension(t, withComponent(1, derTLV(0x0a, []byte{1})))},
		{name: "a non-minimal INTEGER in an unused entry", value: sgxExtension(t, valid,
			sgxEntry(t, sgxOID(9), derTLV(0x02, []byte{0, 1})))},
		{name: "an entry of one element", value: sgxExtension(t, valid, derTLV(0x30, derOID(t, sgxOID(9))))},
		{name: "an entry with a tag instead of an OID", value: sgxExtension(t, valid,
			derTLV(0x30, derTLV(0x80, []byte{1}), derTLV(0x05)))},
		{name: "an entry that is a SET", value: sgxExtension(t, valid, derTLV(0x31, derOID(t, sgxOID(9)), derTLV(0x05)))},
		{name: "a SET at the top", value: derTLV(0x31, sgxExtensionContent(t, valid))},
		{name: "trailing data", value: append(sgxExtension(t, valid), 0)},
		{name: "empty", value: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := readPCKTCB(tc.value)
			if tc.want == nil {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, *tc.want, r)
		})
	}
}

func TestParseBCElement(t *testing.T) {
	for _, tc := range []struct {
		name string
		hex  string
		ok   bool
	}{
		{"empty sequence", "3000", true},
		{"non-minimal length", "30820003020101", true},
		{"length 0xff", "30ff", false},
		{"length over 31 bits", "30850100000000", false},
		{"length with leading zero octets", "3084000000020500", true},
		{"truncated", "3004020101", false},
		{"indefinite sequence", "308002010100000000", false},
		{"indefinite sequence with EOC", "3080020101 0000", true},
		{"nested indefinite", "30803080 0000 0000", true},
		{"indefinite without EOC", "3080020101", false},
		{"indefinite with one byte left", "308000", false},
		{"indefinite primitive", "0480", false},
		{"end-of-contents in definite content", "30020000", false},
		{"end-of-contents at the top", "0000", false},
		{"tag zero with content inside indefinite", "308000010100 0000", false},
		{"universal high tag number 31", "1f1f00", false},
		{"high tag number context", "9f1f00", true},
		{"high tag number below 31", "9f1e00", false},
		{"high tag number with 0x80", "9f808100", false},
		{"multi-byte high tag number", "9f817f00", true},
		{"tag number over 31 bits", "9f8880808000 00", false},
		{"unknown universal primitive", "0900", false},
		{"primitive sequence", "1000", false},
		{"constructed integer", "2203020101", false},
		{"unsupported TIME", "0e00", false},
		{"boolean ff", "0101ff", true},
		{"boolean of 2 bytes", "01020000", false},
		{"integer 0", "020100", true},
		{"empty integer", "0200", false},
		{"non-minimal integer", "02020001", false},
		{"non-minimal negative integer", "0202ff80", false},
		{"integer 0x0080", "02020080", true},
		{"enumerated 0", "0a0100", true},
		{"empty enumerated", "0a00", false},
		{"negative enumerated", "0a0180", true},
		{"non-minimal enumerated", "0a020001", false},
		{"null", "0500", true},
		{"non-empty null", "050100", false},
		{"oid", "06032a8648", true},
		{"empty oid", "0600", false},
		{"oid with 0x80", "0602802a", false},
		{"oid with an unfinished subidentifier", "06022a86", false},
		{"relative oid", "0d0101", true},
		{"bit string", "030200ff", true},
		{"empty bit string", "0300", false},
		{"bit string with 8 unused bits", "030208ff", false},
		{"bit string with only unused bits", "030107", false},
		{"bit string with nonzero unused bits", "030201ff", true},
		{"constructed bit string", "2308030200ff030201fe", true},
		{"constructed bit string padded first", "2308030201fe030200ff", false},
		{"constructed bit string of octets", "23040402 00ff", false},
		// A nested constructed BIT STRING has the unused bits of its last nested string; an empty one has none.
		{"nested constructed bit string padded at its end, then a string", "230e 2308030200ff030201fe 030200ff", false},
		{"string, then a nested constructed bit string padded at its end", "230e 030200ff 2308030200ff030201fe", true},
		{"empty nested constructed bit string, then a string", "2306 2300 030201fe", true},
		{"constructed octet string", "2406040101040102", true},
		{"constructed octet string of an integer", "2403020101", false},
		{"indefinite octet string", "2480040101 24800401020000 0000", true},
		{"bmp string", "1e020041", true},
		{"odd bmp string", "1e0141", false},
		{"utf8 string with invalid bytes", "0c01ff", true},
		{"printable string with any bytes", "1301ff", true},
		{"tagged primitive with any content", "8003000000", true},
		{"tagged constructed content is parsed", "a0020000", false},
		{"application constructed", "6003020101", true},
		{"external [1] constructed octet string", "2805a103040100", true},
		{"external [1] constructed integer", "2805a103020100", false},
		{"external [1] octet string", "2803810100", true},
		{"external [0] explicit", "2805a003020101", true},
		{"external [0] implicit", "2803800100", false},
		{"external [2] bit string", "2804820200ff", true},
		{"external [2] bad bit string", "2803820108", false},
		{"external [2] constructed bit string", "2806 a204 030200ff", true},
		{"external [2] constructed bit string padded first", "280a a208 030201fe 030200ff", false},
		{"external [2] constructed bit string padded last", "280a a208 030200ff 030201fe", true},
		{"external [2] constructed of octets", "2805 a203 040100", false},
		{"external [3]", "2803830100", false},
		{"external with all references", "280e06012a020101040100a103040100", true},
		{"external application tag", "2803410100", false},
		{"external two descriptors", "2809040100040100810100", false},
		{"external without tagged", "2803040100", false},
		{"external with references and two untagged", "280c 06012a 020101 040100 040100", false},
		{"empty external", "2800", false},
		{"set", "3103020101", true},
		{"unknown constructed universal", "2900", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseBCElement(mustHexSpaced(t, tc.hex))
			if tc.ok {
				assert.NoError(t, err)
			} else {
				assert.Error(t, err)
			}
		})
	}
}

func TestParseBCElementTimes(t *testing.T) {
	for _, tc := range []struct {
		utc  bool
		time string
		ok   bool
	}{
		{true, "261211000000Z", true},
		{true, "2612110000Z", true},
		{true, "261211000000+0300", true},
		{true, "2612110000-1400", true},
		{true, "261211000000", false},
		{true, "2612110000", false},
		{true, "12", false},
		{true, "260230000000Z", false},
		{true, "240229000000Z", true},
		{true, "000229000000Z", true},
		{true, "500229000000Z", false},
		{true, "261311000000Z", false},
		{true, "261200000000Z", false},
		{true, "261211240000Z", false},
		{true, "261211006000Z", false},
		{true, "261211000060Z", false},
		{true, "2612110000+1500", false},
		{true, "2612110000+0060", false},
		{true, "2612110000+03", false},
		{true, "261211000000z", false},
		{true, "26121100000aZ", false},
		{false, "2026121100", true},
		{false, "2026121100Z", true},
		{false, "202612110000", true},
		{false, "20261211000000.5Z", true},
		{false, "20261211000000,123", true},
		{false, "2026121100.5", true},
		{false, "20261211000000.Z", false},
		{false, "2026121100+03", true},
		{false, "2026121100+0330", true},
		{false, "2026121100+15", false},
		{false, "2026121100+1500", false},
		{false, "2026121100Z1", false},
		{false, "20261211001", false},
		{false, "2026", false},
		{false, "19000229000000Z", false},
		{false, "20000229000000Z", true},
		{false, "20261231235959Z", true},
		{false, "20261211006000Z", false},
		{false, "2026121100Q", false},
	} {
		t.Run(tc.time, func(t *testing.T) {
			tag := byte(0x18)
			if tc.utc {
				tag = 0x17
			}
			_, err := parseBCElement(derTLV(tag, []byte(tc.time)))
			if tc.ok {
				assert.NoError(t, err)
			} else {
				assert.Error(t, err)
			}
		})
	}
}

// BouncyCastle 1.87 limits nesting to 64 levels, counted differently inside indefinite lengths.
func TestParseBCElementDepth(t *testing.T) {
	nestDL := func(n int, inner []byte) []byte {
		for range n {
			inner = derTLV(0x30, inner)
		}
		return inner
	}
	nestIL := func(n int, inner []byte) []byte {
		return slices.Concat(bytes.Repeat([]byte{0x30, 0x80}, n), inner, make([]byte, 2*n))
	}
	null := []byte{0x05, 0x00}
	for _, tc := range []struct {
		name string
		data []byte
		ok   bool
	}{
		{"64 definite levels with content", nestDL(64, null), true},
		{"65 definite levels with content", nestDL(65, null), false},
		{"65 definite levels, the last empty", nestDL(64, []byte{0x30, 0x00}), true},
		{"66 definite levels, the last empty", nestDL(65, []byte{0x30, 0x00}), false},
		{"64 indefinite levels", nestIL(64, nil), true},
		{"65 indefinite levels", nestIL(65, nil), false},
		{"empty definite levels count inside an indefinite length", nestIL(1, nestDL(62, []byte{0x30, 0x00})), true},
		{"one empty definite level too many", nestIL(1, nestDL(63, []byte{0x30, 0x00})), false},
		{"a tagged primitive counts inside an indefinite length", nestIL(1, nestDL(62, []byte{0x80, 0x00})), true},
		{"a tagged primitive at the limit", nestIL(1, nestDL(63, []byte{0x80, 0x00})), false},
		{"a universal primitive at the limit", nestIL(1, nestDL(63, null)), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseBCElement(tc.data)
			if tc.ok {
				assert.NoError(t, err)
			} else {
				assert.Error(t, err)
			}
		})
	}
}

func mustHexSpaced(t testing.TB, s string) []byte {
	t.Helper()
	b := make([]byte, 0, len(s))
	for i := range len(s) {
		if s[i] != ' ' {
			b = append(b, s[i])
		}
	}
	return mustHex(t, string(b))
}

func FuzzReadPCKTCB(f *testing.F) {
	valid := derTLV(0x30, sgxTCBEntries(f)...)
	f.Add(sgxExtension(f, valid))
	f.Add(slices.Concat([]byte{0x30, 0x80}, sgxExtensionContent(f, valid), []byte{0, 0}))
	f.Add(mustHexSpaced(f, "2480040101 24800401020000 0000"))
	f.Add(mustHexSpaced(f, "280e06012a020101040100a103040100"))
	f.Fuzz(func(t *testing.T, data []byte) {
		r, err := readPCKTCB(data)
		if err != nil {
			return
		}
		if len(r.FMSPC) != fmspcSize || len(r.PCEID) != pceIDSize {
			t.Fatalf("unexpected field sizes: %x %x", r.FMSPC, r.PCEID)
		}
	})
}

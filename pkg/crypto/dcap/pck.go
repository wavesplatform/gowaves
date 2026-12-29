package dcap

import (
	"crypto/x509"
	"encoding/asn1"
	"errors"
	"fmt"
	"math"
)

// PCKTCB holds the platform's TCB fields from the SGX extension of a PCK certificate, as Scala's PckTcb.
type PCKTCB struct {
	FMSPC  []byte           // 6 bytes.
	PCEID  []byte           // 2 bytes.
	CPUSVN [cpuSVNCount]int // Components 1 to 16 of the CPU SVN, each 0 to 255.
	PCESVN int              // 0 to 65535.
}

const cpuSVNCount = 16

const (
	fmspcSize = 6
	pceIDSize = 2
)

// OIDs of the SGX extension and its fields under 1.2.840.113741.1.13.1.
func oidSGXExtension() asn1.ObjectIdentifier {
	return asn1.ObjectIdentifier{1, 2, 840, 113741, 1, 13, 1}
}
func oidSGXField(arcs ...int) asn1.ObjectIdentifier { return append(oidSGXExtension(), arcs...) }

const (
	sgxTCBArc   = 2
	sgxPCEIDArc = 3
	sgxFMSPCArc = 4
)

// oidContents returns the contents octets of a DER encoded OID, which BouncyCastle accepts only in this minimal
// form; so two OIDs have the same dotted string exactly when their contents are equal.
func oidContents(oid asn1.ObjectIdentifier) string {
	der, err := asn1.Marshal(oid)
	if err != nil {
		panic(fmt.Sprintf("failed to encode OID %s: %v", oid, err))
	}
	return string(der[2:]) // The OIDs here are shorter than 128 bytes, so the header is two bytes long.
}

// ReadPCKTCB reads the platform's TCB from the SGX extension of a PCK certificate, as Scala's PckCertificate.tcb
// does with BouncyCastle: the extension value is a SEQUENCE of {OID, value} SEQUENCEs, and the TCB field is a
// SEQUENCE of the same kind with the CPU SVN components and the PCE SVN. When an OID repeats, the last entry wins.
// The whole value is parsed and checked as BouncyCastle's ASN1InputStream does (see parseBCElement), so an
// element that BouncyCastle rejects makes the certificate invalid even if it is not used.
func ReadPCKTCB(cert *x509.Certificate) (PCKTCB, error) {
	var value []byte
	found := false
	for _, e := range cert.Extensions {
		if e.Id.Equal(oidSGXExtension()) {
			value, found = e.Value, true
		}
	}
	if !found {
		return PCKTCB{}, errors.New("PCK certificate has no SGX extension")
	}
	tcb, err := readPCKTCB(value)
	if err != nil {
		return PCKTCB{}, fmt.Errorf("failed to read the TCB from PCK certificate: %w", err)
	}
	return tcb, nil
}

func readPCKTCB(value []byte) (PCKTCB, error) {
	root, err := parseBCElement(value)
	if err != nil {
		return PCKTCB{}, err
	}
	entries, err := sgxEntries(root)
	if err != nil {
		return PCKTCB{}, err
	}
	fmspc, err := sgxOctets(entries, oidSGXField(sgxFMSPCArc), "FMSPC")
	if err != nil {
		return PCKTCB{}, err
	}
	pceID, err := sgxOctets(entries, oidSGXField(sgxPCEIDArc), "PCE ID")
	if err != nil {
		return PCKTCB{}, err
	}
	tcbValue, ok := entries[oidContents(oidSGXField(sgxTCBArc))]
	if !ok {
		return PCKTCB{}, errors.New("SGX extension has no TCB field")
	}
	components, err := sgxEntries(tcbValue)
	if err != nil {
		return PCKTCB{}, err
	}
	r := PCKTCB{FMSPC: fmspc, PCEID: pceID}
	for i := range cpuSVNCount {
		if r.CPUSVN[i], err = sgxInteger(components, oidSGXField(sgxTCBArc, i+1)); err != nil {
			return PCKTCB{}, err
		}
	}
	// The component after the 16 CPU SVN ones is the PCE SVN.
	if r.PCESVN, err = sgxInteger(components, oidSGXField(sgxTCBArc, cpuSVNCount+1)); err != nil {
		return PCKTCB{}, err
	}
	if len(r.FMSPC) != fmspcSize || len(r.PCEID) != pceIDSize || r.PCESVN < 0 || r.PCESVN > math.MaxUint16 {
		return PCKTCB{}, errors.New("invalid PCK TCB fields")
	}
	for _, c := range r.CPUSVN {
		if c < 0 || c > math.MaxUint8 {
			return PCKTCB{}, errors.New("invalid PCK TCB fields")
		}
	}
	return r, nil
}

// sgxEntries reads a SEQUENCE of {OID, value} SEQUENCEs into a map keyed by the contents of the OID, as Scala's
// sgxEntries does: elements after the value are ignored and the last entry of an OID wins.
func sgxEntries(e *bcElement) (map[string]*bcElement, error) {
	if !e.isUniversal(bcTagSequence) {
		return nil, errors.New("expected a SEQUENCE of SGX extension entries")
	}
	entries := make(map[string]*bcElement, len(e.children))
	for _, entry := range e.children {
		if !entry.isUniversal(bcTagSequence) || len(entry.children) < 2 || !entry.children[0].isUniversal(bcTagOID) {
			return nil, errors.New("invalid SGX extension entry")
		}
		entries[string(entry.children[0].content)] = entry.children[1]
	}
	return entries, nil
}

func sgxOctets(entries map[string]*bcElement, oid asn1.ObjectIdentifier, name string) ([]byte, error) {
	v, ok := entries[oidContents(oid)]
	if !ok {
		return nil, fmt.Errorf("SGX extension has no %s field", name)
	}
	if !v.isUniversal(bcTagOctetString) {
		return nil, fmt.Errorf("SGX extension field %s is not an OCTET STRING", name)
	}
	return v.octets(), nil
}

// sgxInteger reads an INTEGER field as ASN1Integer.intValueExact does: at most four contents octets, signed.
func sgxInteger(entries map[string]*bcElement, oid asn1.ObjectIdentifier) (int, error) {
	const (
		maxIntOctets = 4
		signBit      = 0x80
		bitsPerOctet = 8
	)
	v, ok := entries[oidContents(oid)]
	if !ok {
		return 0, fmt.Errorf("SGX extension has no %s field", oid)
	}
	if !v.isUniversal(bcTagInteger) {
		return 0, fmt.Errorf("SGX extension field %s is not an INTEGER", oid)
	}
	if len(v.content) > maxIntOctets {
		return 0, errors.New("ASN.1 Integer out of int range")
	}
	n := int(v.content[0])
	if n&signBit != 0 {
		n -= 1 << bitsPerOctet
	}
	for _, b := range v.content[1:] {
		n = n<<bitsPerOctet | int(b)
	}
	return n, nil
}

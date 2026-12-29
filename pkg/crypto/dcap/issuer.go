package dcap

import (
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"errors"
	"fmt"

	"github.com/wavesplatform/gowaves/pkg/crypto"
)

// Issuer roles returned by IssuerRole, the values of Scala's DcapIssuer.role.
const (
	RolePCKPlatform  = "pckPlatform"
	RolePCKProcessor = "pckProcessor"
	RoleTCBSigning   = "tcbSigning"
)

const (
	tcbSigningCommonName   = "Intel SGX TCB Signing"
	pckPlatformCommonName  = "Intel SGX PCK Platform CA"
	pckProcessorCommonName = "Intel SGX PCK Processor CA"
)

var errUnsupportedIssuerProfile = errors.New("unsupported DCAP issuer certificate profile")

// intelSubject returns the DER encoding of the name that Scala builds with
// new X500Principal("C=US,ST=CA,L=Santa Clara,O=Intel Corporation,CN=<commonName>"). An RFC 2253 string lists
// the RDNs in reverse order, so the common name comes first in DER. Java encodes printable values as
// PrintableString, as asn1.Marshal does; the type does not matter for X500Principal.equals anyway. It is only
// called with constants, which asn1.Marshal always encodes, so it panics on an error.
func intelSubject(commonName string) []byte {
	rdn := func(oid asn1.ObjectIdentifier, value string) pkix.RelativeDistinguishedNameSET {
		return pkix.RelativeDistinguishedNameSET{{Type: oid, Value: value}}
	}
	der, err := asn1.Marshal(pkix.RDNSequence{
		rdn(asn1.ObjectIdentifier{2, 5, 4, 3}, commonName),
		rdn(asn1.ObjectIdentifier{2, 5, 4, 10}, "Intel Corporation"),
		rdn(asn1.ObjectIdentifier{2, 5, 4, 7}, "Santa Clara"),
		rdn(asn1.ObjectIdentifier{2, 5, 4, 8}, "CA"),
		rdn(asn1.ObjectIdentifier{2, 5, 4, 6}, "US"),
	})
	if err != nil {
		panic(fmt.Sprintf("failed to encode the Intel subject %q: %v", commonName, err))
	}
	return der
}

// IssuerRole classifies a DCAP issuer certificate as Scala's DcapIssuer.role does. The input must be exactly
// one DER certificate with a P-256 key. The certificate is a TCB signer ("tcbSigning") if its subject equals
// CN=Intel SGX TCB Signing,O=Intel Corporation,L=Santa Clara,ST=CA,C=US as X500Principal.equals compares
// names, it is not a CA, and its key usage has digitalSignature but neither keyCertSign nor cRLSign. It is a PCK
// CA ("pckPlatform" or "pckProcessor") if it is a CA with path length 0, its key usage has keyCertSign and
// cRLSign, and its subject is that of the Intel SGX PCK Platform CA or Processor CA. Anything else is an error.
// Neither the signature nor the validity period is checked.
func IssuerRole(certDER []byte) (string, error) {
	cert, err := crypto.ParseDERCertificate(certDER)
	if err != nil {
		return "", fmt.Errorf("DCAP certificate profile validation failed: %w", err)
	}
	if !crypto.IsP256Key(cert) {
		return "", errors.New("expected a P-256 issuer key")
	}
	permits := func(usage x509.KeyUsage) bool { return cert.KeyUsage&usage != 0 }
	basicConstraints := crypto.JavaBasicConstraints(cert)
	hasSubject := func(commonName string) bool {
		return crypto.EqualX500Names(cert.RawSubject, intelSubject(commonName))
	}
	if hasSubject(tcbSigningCommonName) && basicConstraints == -1 && permits(x509.KeyUsageDigitalSignature) &&
		!permits(x509.KeyUsageCertSign) && !permits(x509.KeyUsageCRLSign) {
		return RoleTCBSigning, nil
	}
	if basicConstraints != 0 || !permits(x509.KeyUsageCertSign) || !permits(x509.KeyUsageCRLSign) {
		return "", errUnsupportedIssuerProfile
	}
	for _, r := range []struct{ commonName, role string }{
		{pckPlatformCommonName, RolePCKPlatform},
		{pckProcessorCommonName, RolePCKProcessor},
	} {
		if hasSubject(r.commonName) {
			return r.role, nil
		}
	}
	return "", errUnsupportedIssuerProfile
}

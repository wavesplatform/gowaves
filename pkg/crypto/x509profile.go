package crypto

import "crypto/x509"

// This file exports the basic constraints check that the DCAP issuer role of package dcap needs, with the rules
// of the JDK that Scala's DcapIssuer relies on.

// JavaBasicConstraints returns what Java's X509Certificate.getBasicConstraints returns for the certificate:
// -1 if there is no basic constraints extension Java can parse or it does not mark a CA, otherwise the path
// length constraint, math.MaxInt32 if absent. Java keeps a negative path length as encoded, so a CA with a
// path length of -1 gives -1 too. A critical extension that Java cannot parse is rejected by
// ParseDERCertificate; a non-critical one is ignored, as Java ignores it.
func JavaBasicConstraints(cert *x509.Certificate) int {
	ext, err := parseJavaPathExtensions(cert)
	if err != nil {
		return -1
	}
	return ext.basicConstraints
}

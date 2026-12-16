package dcap

import (
	"bytes"
	"crypto/x509"
	"encoding/base64"
	"errors"

	"github.com/wavesplatform/gowaves/pkg/crypto"
)

// ErrInvalidPCKChain is the only error of ParsePCKChain, as Scala's PckCertificateChain.parse has one message.
var ErrInvalidPCKChain = errors.New("invalid PCK certificate chain")

// The fixed text around the Base64 body of each certificate.
const (
	pckBegin = "-----BEGIN CERTIFICATE-----\n"
	pckEnd   = "\n-----END CERTIFICATE-----\n"
)

const (
	pckChainLength     = 3    // The PCK leaf, the PCK CA and the root.
	pckMaxCertificate  = 4096 // The largest DER certificate of a block.
	pckBase64LineChars = 64
)

// ParsePCKChain reads the certification data of type 5 of a quote as Scala's PckCertificateChain.parse does
// (Waves PR #4165 at b5beb9aa71). The data must be exactly three PEM blocks in one encoding: the fixed BEGIN and
// END lines with LF line ends, Base64 in lines of 64 characters with padding and zero unused bits, nothing before,
// between or after the blocks, not even a NUL. Each block holds one certificate in canonical DER (see
// checkCanonicalCertificate) that crypto.ParseDERCertificate accepts. The first certificate is not a CA, the
// second and third are; the issuer name of each equals the subject name of the next, and of the third its own
// subject name, as DER bytes; the second and third differ. Signatures are not checked.
//
// The certification data is not signed, so this is a consensus rule. It returns the leaf, the CA and the root,
// or ErrInvalidPCKChain.
func ParsePCKChain(data []byte) ([]*x509.Certificate, error) {
	certs := make([]*x509.Certificate, 0, pckChainLength)
	offset := 0
	for range pckChainLength {
		cert, next, ok := readPCKBlock(data, offset)
		if !ok {
			return nil, ErrInvalidPCKChain
		}
		certs = append(certs, cert)
		offset = next
	}
	if offset != len(data) {
		return nil, ErrInvalidPCKChain
	}
	leaf, ca, root := certs[0], certs[1], certs[2]
	if crypto.JavaBasicConstraints(leaf) != -1 || crypto.JavaBasicConstraints(ca) < 0 ||
		crypto.JavaBasicConstraints(root) < 0 {
		return nil, ErrInvalidPCKChain
	}
	if !bytes.Equal(leaf.RawIssuer, ca.RawSubject) || !bytes.Equal(ca.RawIssuer, root.RawSubject) ||
		!bytes.Equal(root.RawIssuer, root.RawSubject) || bytes.Equal(ca.Raw, root.Raw) {
		return nil, ErrInvalidPCKChain
	}
	return certs, nil
}

// readPCKBlock reads one block at the offset and returns its certificate and the offset after the block. It
// reports false on any violation, as ParsePCKChain has a single error.
func readPCKBlock(data []byte, offset int) (*x509.Certificate, int, bool) {
	if !bytes.HasPrefix(data[offset:], []byte(pckBegin)) {
		return nil, 0, false
	}
	start := offset + len(pckBegin)
	n := bytes.Index(data[start:], []byte(pckEnd))
	if n <= 0 { // Not found or an empty body.
		return nil, 0, false
	}
	body := data[start : start+n]
	der, ok := decodePCKBase64(body)
	if !ok {
		return nil, 0, false
	}
	cert, err := crypto.ParseDERCertificate(der)
	if err != nil || checkCanonicalCertificate(der) != nil {
		return nil, 0, false
	}
	return cert, start + n + len(pckEnd), true
}

// decodePCKBase64 decodes the body of a block, which must be exactly the encoding of the result by Java's MIME
// encoder with lines of 64 characters joined by LF: the standard alphabet with padding, zero unused bits and no
// LF at the end. The result has at most 4096 bytes.
func decodePCKBase64(body []byte) ([]byte, bool) {
	compact := bytes.ReplaceAll(body, []byte{'\n'}, nil)
	der := make([]byte, base64.StdEncoding.DecodedLen(len(compact)))
	n, err := base64.StdEncoding.Decode(der, compact)
	if err != nil {
		return nil, false
	}
	der = der[:n]
	if len(der) > pckMaxCertificate || !bytes.Equal(encodePCKBase64(der), body) {
		return nil, false
	}
	return der, true
}

// encodePCKBase64 is Base64.getMimeEncoder(64, "\n").encode of Java.
func encodePCKBase64(der []byte) []byte {
	encoded := base64.StdEncoding.AppendEncode(nil, der)
	out := make([]byte, 0, len(encoded)+len(encoded)/pckBase64LineChars)
	for len(encoded) > pckBase64LineChars {
		out = append(out, encoded[:pckBase64LineChars]...)
		out = append(out, '\n')
		encoded = encoded[pckBase64LineChars:]
	}
	return append(out, encoded...)
}

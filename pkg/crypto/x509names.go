package crypto

import (
	"crypto/x509"
	"encoding/asn1"

	"golang.org/x/crypto/cryptobyte"
	cryptobyteasn1 "golang.org/x/crypto/cryptobyte/asn1"
)

// goParsesName reports whether Go's x509 parser accepts the DER encoded name, given as its whole SEQUENCE
// element. Go's parser reads every attribute value of a name and rejects, for example, a PrintableString with a
// character outside its set, an IA5String with a byte above 0x7f, a NumericString with a letter, a UTF8String that
// is not valid UTF-8, an odd-length BMPString, an INTEGER that does not fit in 64 bits, or a malformed time.
// Java's AVA keeps the value as a DerValue and accepts all of these (only a BMPString with a surrogate is
// rejected, see parseX500AVA). Rather than copy Go's rules, the name is put in a minimal CRL that Go parses with
// the same name parser as a certificate.
func goParsesName(name []byte) bool {
	probe, err := nameProbeRevocationList(name)
	if err != nil {
		return false
	}
	_, err = x509.ParseRevocationList(probe)
	return err == nil
}

// parseCopyName returns the name to put in a parse copy of a certificate or a CRL: the name itself if Go's
// parser accepts it, otherwise a placeholder name that it accepts, and whether the name was replaced. Gowaves
// reads names only from their original encodings (RawIssuer, RawSubject) with parseX500Name, which accepts what
// Java accepts, so the placeholder is never compared. It is not empty, as the replaced name is not: a name that
// Go rejects has an attribute.
func parseCopyName(name []byte) ([]byte, bool) {
	if goParsesName(name) {
		return name, false
	}
	return placeholderName(), true
}

// placeholderName is the DER encoding of the name CN=placeholder.
func placeholderName() []byte {
	return []byte{
		0x30, 0x16, 0x31, 0x14, 0x30, 0x12, 0x06, 0x03, 0x55, 0x04, 0x03,
		0x0c, 0x0b, 'p', 'l', 'a', 'c', 'e', 'h', 'o', 'l', 'd', 'e', 'r',
	}
}

// nameProbeRevocationList returns a minimal v2 CRL with the given issuer name, which Go's parser accepts if and
// only if it accepts the name.
func nameProbeRevocationList(name []byte) ([]byte, error) {
	ecdsaWithSHA256 := asn1.ObjectIdentifier{1, 2, 840, 10045, 4, 3, 2}
	algorithm := func(b *cryptobyte.Builder) {
		b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
			b.AddASN1ObjectIdentifier(ecdsaWithSHA256)
		})
	}
	var b cryptobyte.Builder
	b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
		b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
			b.AddASN1Int64(1) // Version v2.
			algorithm(b)
			b.AddBytes(name)
			b.AddASN1(cryptobyteasn1.UTCTime, func(b *cryptobyte.Builder) {
				b.AddBytes([]byte("250101000000Z")) // thisUpdate.
			})
		})
		algorithm(b)
		b.AddASN1BitString(nil)
	})
	return b.Bytes()
}

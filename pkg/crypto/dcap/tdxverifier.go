package dcap

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/wavesplatform/gowaves/pkg/crypto"
)

const (
	// MaxQuoteSize is the largest quote that CollateralKeys and VerifyQuote accept.
	MaxQuoteSize = 16384
	// MaxPCSCollateralSize is the largest TCB Info or QE Identity body that VerifyQuote accepts.
	MaxPCSCollateralSize = 8192
	// allowedTDAttributes are the TD attribute bits that VerifyQuote accepts: SEPT_VE_DISABLE (28), PKS (30),
	// KL (31) and PERFMON (63). Debug (bit 0) and every other bit make a TD untrusted.
	allowedTDAttributes = uint64(1)<<28 | uint64(1)<<30 | uint64(1)<<31 | uint64(1)<<63
)

// tdxEvidence is a parsed TDX quote with its PCK certificate chain, Scala's TdxQuoteVerifier.Evidence.
type tdxEvidence struct {
	quote  *Quote
	report *TD10ReportBody
	// certificates are the DER encodings of the PCK leaf, the PCK CA and the root, in the order of the quote.
	certificates [][]byte
	pck          PCKTCB
}

// errUnexpectedPCKRoot is Scala's "Unexpected PCK root certificate": the root of the quote is not the root argument.
var errUnexpectedPCKRoot = errors.New("unexpected PCK root certificate")

// parseTDXEvidence is Scala TdxQuoteVerifier.parse (Waves PR #4165 at b5beb9aa71): the size check, the quote
// structure, a TD body, the PCK chain of the certification data (ParsePCKChain), the DER of its root against the
// root argument byte for byte, and the platform TCB of the leaf. No signature is checked.
func parseTDXEvidence(data, root []byte) (*tdxEvidence, error) {
	if len(data) == 0 || len(data) > MaxQuoteSize {
		return nil, errors.New("invalid TDX quote size")
	}
	quote, err := ParseQuote(data)
	if err != nil {
		return nil, err
	}
	var report *TD10ReportBody
	switch b := quote.Body.(type) {
	case *TD10ReportBody:
		report = b
	case *TD15ReportBody:
		report = &b.TD10
	default:
		return nil, errors.New("expected a TDX quote")
	}
	if !quote.Signature.CertData.IsPCKCertChain() {
		return nil, errors.New("TDX quote requires a PCK certificate chain")
	}
	certs, err := ParsePCKChain(quote.Signature.CertData.Data)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(certs[pckChainLength-1].Raw, root) {
		return nil, errUnexpectedPCKRoot
	}
	pck, err := ReadPCKTCB(certs[0])
	if err != nil {
		return nil, err
	}
	ders := make([][]byte, len(certs))
	for i, c := range certs {
		ders[i] = c.Raw
	}
	return &tdxEvidence{quote: quote, report: report, certificates: ders, pck: pck}, nil
}

// QuoteCollateralKeys is the result of CollateralKeys: which Intel collateral a quote needs.
type QuoteCollateralKeys struct {
	FMSPC    []byte // Six bytes, from the PCK leaf's SGX extension.
	Role     string // RolePCKPlatform or RolePCKProcessor: the role of the PCK CA.
	PCKCAKey []byte // The PCK CA's P-256 key as the 64 bytes X || Y.
}

// CollateralKeys reads a TDX quote as Scala TdxQuoteVerifier.collateralKeys does and returns the FMSPC of its
// platform, the role of its PCK CA and the CA's key, whose CRL the quote needs. The third certificate of the quote
// must be the given root. It validates only the chain of the PCK CA (the second certificate of the quote) and the
// root with the root CRL at timestampMillis. The leaf is parsed and its SGX extension read, but neither its
// signature nor its dates are checked; VerifyQuote does that.
func CollateralKeys(quote, root, rootCRL []byte, timestampMillis int64) (QuoteCollateralKeys, error) {
	evidence, err := parseTDXEvidence(quote, root)
	if err != nil {
		return QuoteCollateralKeys{}, err
	}
	issuer := evidence.certificates[1]
	role, err := IssuerRole(issuer)
	if err != nil {
		return QuoteCollateralKeys{}, err
	}
	// ParsePCKChain already requires a CA, so IssuerRole cannot return RoleTCBSigning here; kept as a guard.
	if role != RolePCKPlatform && role != RolePCKProcessor {
		return QuoteCollateralKeys{}, errors.New("expected a PCK CA role")
	}
	key, err := crypto.ValidateCertificateChainOffline([][]byte{issuer, root}, [][]byte{rootCRL}, timestampMillis)
	if err != nil {
		return QuoteCollateralKeys{}, err
	}
	return QuoteCollateralKeys{FMSPC: evidence.pck.FMSPC, Role: role, PCKCAKey: key}, nil
}

// VerifyQuote verifies a TDX quote against Intel's collateral at timestampMillis, as Scala
// TdxQuoteVerifier.verify does, and returns its TD report (the TD 1.0 part of a TD 1.5 report):
//
//  1. the sizes of the TCB Info and QE Identity bodies, then the quote as CollateralKeys reads it, so the quote's
//     root is the given root;
//  2. the offline chain of the three certificates of the quote, with the PCK CRL and the root CRL;
//  3. the QE report signature with the PCK leaf's key, the binding of the attestation key and authentication data
//     in the QE report data, and the quote signature with the attestation key;
//  4. the metadata of both bodies (a TDX TCB Info and a TD QE Identity), the FMSPC of the TCB Info against the
//     leaf's, and the timestamp inside both validity windows, bounds included;
//  5. the QE Identity, then the TCB Info with the QE's level, which must give UpToDate;
//  6. the TD attributes, which may have no bit set but those of allowedTDAttributes.
//
// The signatures of the two bodies are not checked; the caller does that.
func VerifyQuote(quote, root, rootCRL, pckCRL, tcbBody, qeBody []byte, timestampMillis int64) (*TD10ReportBody, error) {
	if len(tcbBody) > MaxPCSCollateralSize || len(qeBody) > MaxPCSCollateralSize {
		return nil, errors.New("invalid PCS collateral size")
	}
	evidence, err := parseTDXEvidence(quote, root)
	if err != nil {
		return nil, err
	}
	if sErr := verifyQuoteSignatures(evidence, rootCRL, pckCRL, timestampMillis); sErr != nil {
		return nil, sErr
	}
	tcb, qe, err := parsePCSCollateral(evidence, tcbBody, qeBody, timestampMillis)
	if err != nil {
		return nil, err
	}
	qeLevel, err := qe.Evaluate(&evidence.quote.Signature.QEReportBody)
	if err != nil {
		return nil, err
	}
	level, err := tcb.Evaluate(&evidence.pck, evidence.quote, qeLevel)
	if err != nil {
		return nil, err
	}
	if level.Status != TCBStatusUpToDate {
		return nil, fmt.Errorf("TDX TCB status is %s", level.Status)
	}
	report := evidence.report
	if attributes := binary.LittleEndian.Uint64(report.TDAttributes); attributes&^allowedTDAttributes != 0 {
		return nil, errors.New("TD attributes are not allowed")
	}
	return report, nil
}

// verifyQuoteSignatures validates the PCK chain and checks the three signatures of the quote: the QE report by the
// PCK leaf, the attestation key bound in the QE report data, and the quote by the attestation key.
func verifyQuoteSignatures(evidence *tdxEvidence, rootCRL, pckCRL []byte, timestampMillis int64) error {
	leafKey, err := crypto.ValidateCertificateChainOffline(evidence.certificates, [][]byte{pckCRL, rootCRL},
		timestampMillis)
	if err != nil {
		return fmt.Errorf("invalid PCK certificate chain: %w", err)
	}
	sig := &evidence.quote.Signature
	if err = verifyP256(sig.QEReportMessage, sig.QEReportSignature, leafKey); err != nil {
		return fmt.Errorf("invalid QE report signature: %w", err)
	}
	binding := sha256.New()
	binding.Write(sig.AttestationKey)
	binding.Write(sig.AuthData)
	expected := binding.Sum(make([]byte, 0, quoteReportDataSize))
	expected = append(expected, make([]byte, quoteReportDataSize-sha256.Size)...)
	if !bytes.Equal(expected, sig.QEReportBody.UserReportData) {
		return errors.New("invalid attestation key binding")
	}
	if err = verifyP256(evidence.quote.SignedMessage, sig.QuoteSignature, sig.AttestationKey); err != nil {
		return fmt.Errorf("invalid TDX report signature: %w", err)
	}
	return nil
}

var errP256SignatureMismatch = errors.New("signature does not match")

// verifyP256 is Scala P256Curve.verify followed by a check of its result: SHA256withECDSA over the message with
// a raw 64-byte key and a raw 64-byte signature. A malformed key or signature is an error as a wrong signature is;
// only the message differs from Java's.
func verifyP256(message, signature, key []byte) error {
	digest := sha256.Sum256(message)
	ok, err := crypto.SecP256Verify(digest[:], key, signature)
	if err != nil {
		return err
	}
	if !ok {
		return errP256SignatureMismatch
	}
	return nil
}

// parsePCSCollateral parses the TCB Info and QE Identity bodies, checks their metadata against the quote and the
// time, and reads both in Scala's order, so the first error is the same.
func parsePCSCollateral(
	evidence *tdxEvidence, tcbBody, qeBody []byte, timestampMillis int64,
) (*TDXTCBInfo, *QEIdentity, error) {
	tcbJSON, err := parseJSON(tcbBody)
	if err != nil {
		return nil, nil, err
	}
	qeJSON, err := parseJSON(qeBody)
	if err != nil {
		return nil, nil, err
	}
	tcbMetadata, err := collateralMetadata(CollateralTDXTCBInfo, tcbJSON)
	if err != nil {
		return nil, nil, err
	}
	qeMetadata, err := collateralMetadata(CollateralTDQEIdentity, qeJSON)
	if err != nil {
		return nil, nil, err
	}
	if !bytes.Equal(tcbMetadata.FMSPC, evidence.pck.FMSPC) {
		return nil, nil, errors.New("TCB Info FMSPC does not match PCK certificate")
	}
	if !tcbMetadata.covers(timestampMillis) || !qeMetadata.covers(timestampMillis) {
		return nil, nil, errors.New("PCS collateral is outside its validity window")
	}
	tcb, err := parseTDXTCBInfo(tcbJSON)
	if err != nil {
		return nil, nil, err
	}
	qe, err := parseQEIdentity(qeJSON)
	if err != nil {
		return nil, nil, err
	}
	return tcb, qe, nil
}

// covers reports whether the time is inside the validity window of the collateral, bounds included.
func (m *CollateralMetadata) covers(timestampMillis int64) bool {
	return m.IssueDate <= timestampMillis && timestampMillis <= m.NextUpdate
}

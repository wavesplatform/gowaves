package dcap

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
)

// TEE types of a quote header.
const (
	SGXTEEType uint32 = 0x00000000
	TDXTEEType uint32 = 0x00000081
)

const (
	quoteHeaderSize               = 48
	ecdsaP256AttestationKeyType   = 2
	pckCertChainKeyType           = 5
	ecdsaSigAuxDataKeyType        = 6
	enclaveReportBodySize         = 384
	td10ReportBodySize            = 584
	td15ReportBodySize            = 648
	quoteBodyTypeSGX              = 1
	quoteBodyTypeTD10             = 2
	quoteBodyTypeTD15             = 3
	minQuoteVersion               = 3
	maxQuoteVersion               = 5
	quoteSignatureSize            = 64
	quoteAttestationKeySize       = 64
	quoteVendorIDSize             = 16
	quoteUserDataSize             = 20
	quoteReportDataSize           = 64
	quoteMeasurementSize          = 48
	quoteEnclaveMeasurementSize   = 32
	quoteTCBSVNSize               = 16
	quoteAttributesSize           = 16
	quoteTDFieldSize              = 8
	quoteVersionWithV3Signature   = 3
	quoteVersionWithExplicitBody  = 5
	enclaveReportCPUSVNSize       = 16
	enclaveReportReserved1Size    = 12
	enclaveReportISVExtProdIDSize = 16
	enclaveReportReserved2Size    = 32
	enclaveReportReserved3Size    = 32
	enclaveReportConfigIDSize     = 64
	enclaveReportReserved4Size    = 42
	enclaveReportISVFamilyIDSize  = 16
	u16Size                       = 2
	u32Size                       = 4
	// intelQEVendorID is the QE vendor id of Intel's quoting enclave, the only one a quote may carry.
	intelQEVendorID = "\x93\x9a\x72\x33\xf7\x9c\x4c\xa9\x94\x0a\x0d\xb3\x95\x7f\x06\x07"
)

// errTrailingQuoteBytes is Scala's "Trailing quote bytes": the input continues after the signature data.
var errTrailingQuoteBytes = errors.New("trailing quote bytes")

// QuoteHeader is the 48-byte header of a quote.
type QuoteHeader struct {
	QEVendorID         []byte
	UserData           []byte
	TEEType            uint32
	Version            uint16
	AttestationKeyType uint16
	QESVN              uint16
	PCESVN             uint16
}

// EnclaveReportBody is an SGX enclave report: the body of an SGX quote and the QE report of every quote.
// The fields that Intel reserves are skipped, as Scala does.
type EnclaveReportBody struct {
	SGXAttributes  []byte // 16 bytes.
	MREnclave      []byte // 32 bytes.
	MRSigner       []byte // 32 bytes.
	UserReportData []byte // 64 bytes.
	MiscSelect     uint32
	ISVProdID      uint16
	ISVSVN         uint16
}

// TD10ReportBody is a TD 1.0 report.
type TD10ReportBody struct {
	TEETCBSVN      []byte // 16 bytes.
	MRSeam         []byte // 48 bytes.
	MRSignerSeam   []byte // 48 bytes.
	SeamAttributes []byte // 8 bytes.
	TDAttributes   []byte // 8 bytes.
	XFAM           []byte // 8 bytes.
	MRTD           []byte // 48 bytes.
	MRConfigID     []byte // 48 bytes.
	MROwner        []byte // 48 bytes.
	MROwnerConfig  []byte // 48 bytes.
	RTMR0          []byte // 48 bytes.
	RTMR1          []byte // 48 bytes.
	RTMR2          []byte // 48 bytes.
	RTMR3          []byte // 48 bytes.
	UserReportData []byte // 64 bytes.
}

// TD15ReportBody is a TD 1.5 report: a TD 1.0 report followed by two more fields.
type TD15ReportBody struct {
	TEETCBSVN2  []byte // 16 bytes.
	MRServiceTD []byte // 48 bytes.
	TD10        TD10ReportBody
}

// QuoteBody is the report body of a quote: *EnclaveReportBody, *TD10ReportBody or *TD15ReportBody.
type QuoteBody interface {
	quoteBody()
}

func (*EnclaveReportBody) quoteBody() {}
func (*TD10ReportBody) quoteBody()    {}
func (*TD15ReportBody) quoteBody()    {}

// QuoteCertData is a certification data frame. Type 5 holds the PCK certificate chain; other types are kept
// uninterpreted.
type QuoteCertData struct {
	Data    []byte
	KeyType uint16
}

// IsPCKCertChain reports whether the frame holds a PCK certificate chain.
func (d QuoteCertData) IsPCKCertChain() bool {
	return d.KeyType == pckCertChainKeyType
}

// QuoteSignatureData is the signature data of a quote. For versions 4 and 5 it is the content of the outer
// certification data frame of type 6, which is checked and dropped.
type QuoteSignatureData struct {
	QuoteSignature    []byte // 64 bytes, over Quote.SignedMessage.
	AttestationKey    []byte // 64 bytes, raw P-256 point.
	QEReportBody      EnclaveReportBody
	QEReportMessage   []byte // The 384 bytes that QEReportSignature covers.
	QEReportSignature []byte // 64 bytes.
	AuthData          []byte
	CertData          QuoteCertData
}

// Quote is a parsed Intel DCAP quote.
//
// All byte slices share memory with the input of ParseQuote. SignedMessage and
// Signature.QEReportMessage are slices of the input, never re-encoded fields.
type Quote struct {
	Body          QuoteBody
	SignedMessage []byte // Header, version 5 body prefix and body: the bytes the quote signature covers.
	Signature     QuoteSignatureData
	Header        QuoteHeader
}

// ParseQuote parses a quote of version 3 to 5 with an ECDSA P-256 attestation key, as Scala DcapQuote.parse does.
// It checks only the structure. The input is exactly one quote: it ends where the declared signature data ends.
func ParseQuote(data []byte) (*Quote, error) {
	r := quoteReader{data: data}
	header, err := r.header()
	if err != nil {
		return nil, err
	}
	body, err := r.body(&header)
	if err != nil {
		return nil, err
	}
	signed := data[:r.pos:r.pos]
	signature, err := r.signature(header.Version)
	if err != nil {
		return nil, err
	}
	if r.remaining() != 0 {
		return nil, errTrailingQuoteBytes
	}
	return &Quote{Header: header, Body: body, Signature: signature, SignedMessage: signed}, nil
}

// quoteReader reads little-endian fields. The slices it returns share memory with data and have no spare capacity.
type quoteReader struct {
	data []byte
	pos  int
}

func (r *quoteReader) remaining() int {
	return len(r.data) - r.pos
}

func (r *quoteReader) take(n int) ([]byte, error) {
	if rem := r.remaining(); n < 0 || rem < n {
		return nil, fmt.Errorf("buffer underflow: need %d bytes, only %d remaining", n, rem)
	}
	end := r.pos + n
	b := r.data[r.pos:end:end]
	r.pos = end
	return b, nil
}

func (r *quoteReader) u16() (uint16, error) {
	b, err := r.take(u16Size)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint16(b), nil
}

func (r *quoteReader) u32() (uint32, error) {
	b, err := r.take(u32Size)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint32(b), nil
}

func (r *quoteReader) header() (QuoteHeader, error) {
	var h QuoteHeader
	var err error
	if h.Version, err = r.u16(); err != nil {
		return QuoteHeader{}, err
	}
	if h.Version < minQuoteVersion || h.Version > maxQuoteVersion {
		return QuoteHeader{}, fmt.Errorf("unsupported quote version: %d", h.Version)
	}
	if h.AttestationKeyType, err = r.u16(); err != nil {
		return QuoteHeader{}, err
	}
	if h.AttestationKeyType != ecdsaP256AttestationKeyType {
		return QuoteHeader{}, fmt.Errorf("unsupported attestation key type: %d", h.AttestationKeyType)
	}
	if h.TEEType, err = r.u32(); err != nil {
		return QuoteHeader{}, err
	}
	if h.QESVN, err = r.u16(); err != nil {
		return QuoteHeader{}, err
	}
	if h.PCESVN, err = r.u16(); err != nil {
		return QuoteHeader{}, err
	}
	if h.QEVendorID, err = r.take(quoteVendorIDSize); err != nil {
		return QuoteHeader{}, err
	}
	if string(h.QEVendorID) != intelQEVendorID {
		return QuoteHeader{}, fmt.Errorf("unsupported QE vendor id: %x", h.QEVendorID)
	}
	if h.UserData, err = r.take(quoteUserDataSize); err != nil {
		return QuoteHeader{}, err
	}
	return h, nil
}

// fieldReader reads a run of fields and keeps the first error.
type fieldReader struct {
	r   *quoteReader
	err error
}

func (f *fieldReader) take(n int) []byte {
	if f.err != nil {
		return nil
	}
	b, err := f.r.take(n)
	f.err = err
	return b
}

func (f *fieldReader) skip(n int) {
	_ = f.take(n)
}

func (f *fieldReader) u16() uint16 {
	if b := f.take(u16Size); b != nil {
		return binary.LittleEndian.Uint16(b)
	}
	return 0
}

func (f *fieldReader) u32() uint32 {
	if b := f.take(u32Size); b != nil {
		return binary.LittleEndian.Uint32(b)
	}
	return 0
}

func (r *quoteReader) enclaveReportBody() (EnclaveReportBody, error) {
	f := fieldReader{r: r}
	var b EnclaveReportBody
	f.skip(enclaveReportCPUSVNSize)
	b.MiscSelect = f.u32()
	f.skip(enclaveReportReserved1Size)
	f.skip(enclaveReportISVExtProdIDSize)
	b.SGXAttributes = f.take(quoteAttributesSize)
	b.MREnclave = f.take(quoteEnclaveMeasurementSize)
	f.skip(enclaveReportReserved2Size)
	b.MRSigner = f.take(quoteEnclaveMeasurementSize)
	f.skip(enclaveReportReserved3Size)
	f.skip(enclaveReportConfigIDSize)
	b.ISVProdID = f.u16()
	b.ISVSVN = f.u16()
	_ = f.u16() // CONFIGSVN, reserved.
	f.skip(enclaveReportReserved4Size)
	f.skip(enclaveReportISVFamilyIDSize)
	b.UserReportData = f.take(quoteReportDataSize)
	if f.err != nil {
		return EnclaveReportBody{}, f.err
	}
	return b, nil
}

func (r *quoteReader) td10ReportBody() (TD10ReportBody, error) {
	f := fieldReader{r: r}
	b := TD10ReportBody{
		TEETCBSVN:      f.take(quoteTCBSVNSize),
		MRSeam:         f.take(quoteMeasurementSize),
		MRSignerSeam:   f.take(quoteMeasurementSize),
		SeamAttributes: f.take(quoteTDFieldSize),
		TDAttributes:   f.take(quoteTDFieldSize),
		XFAM:           f.take(quoteTDFieldSize),
		MRTD:           f.take(quoteMeasurementSize),
		MRConfigID:     f.take(quoteMeasurementSize),
		MROwner:        f.take(quoteMeasurementSize),
		MROwnerConfig:  f.take(quoteMeasurementSize),
		RTMR0:          f.take(quoteMeasurementSize),
		RTMR1:          f.take(quoteMeasurementSize),
		RTMR2:          f.take(quoteMeasurementSize),
		RTMR3:          f.take(quoteMeasurementSize),
		UserReportData: f.take(quoteReportDataSize),
	}
	if f.err != nil {
		return TD10ReportBody{}, f.err
	}
	return b, nil
}

func (r *quoteReader) td15ReportBody() (TD15ReportBody, error) {
	td10, err := r.td10ReportBody()
	if err != nil {
		return TD15ReportBody{}, err
	}
	f := fieldReader{r: r}
	b := TD15ReportBody{
		TD10:        td10,
		TEETCBSVN2:  f.take(quoteTCBSVNSize),
		MRServiceTD: f.take(quoteMeasurementSize),
	}
	if f.err != nil {
		return TD15ReportBody{}, f.err
	}
	return b, nil
}

// body reads the report body. Versions 3 and 4 take its type from the TEE type; version 5 states the type and size
// on the wire, and both must agree with the TEE type.
func (r *quoteReader) body(h *QuoteHeader) (QuoteBody, error) {
	if h.Version < quoteVersionWithExplicitBody {
		switch h.TEEType {
		case SGXTEEType:
			return r.sgxBody()
		case TDXTEEType:
			return r.td10Body()
		default:
			return nil, fmt.Errorf("unsupported TEE type: 0x%08x", h.TEEType)
		}
	}
	bodyType, err := r.u16()
	if err != nil {
		return nil, err
	}
	bodySize, err := r.u32()
	if err != nil {
		return nil, err
	}
	switch bodyType {
	case quoteBodyTypeSGX:
		if h.TEEType != SGXTEEType {
			return nil, errors.New("quote body type 1 must be SGX TEE type")
		}
		if bodySize != enclaveReportBodySize {
			return nil, fmt.Errorf("body size mismatch for SGX TEE type: %d", bodySize)
		}
		return r.sgxBody()
	case quoteBodyTypeTD10:
		if h.TEEType != TDXTEEType {
			return nil, errors.New("quote body type 2 must be TDX TEE type")
		}
		if bodySize != td10ReportBodySize {
			return nil, fmt.Errorf("body size mismatch for TDX TEE type: %d", bodySize)
		}
		return r.td10Body()
	case quoteBodyTypeTD15:
		if h.TEEType != TDXTEEType {
			return nil, errors.New("quote body type 3 must be TDX TEE type")
		}
		if bodySize != td15ReportBodySize {
			return nil, fmt.Errorf("body size mismatch for TDX TEE type: %d", bodySize)
		}
		b, bErr := r.td15ReportBody()
		if bErr != nil {
			return nil, bErr
		}
		return &b, nil
	default:
		return nil, fmt.Errorf("unsupported quote body type: %d", bodyType)
	}
}

func (r *quoteReader) sgxBody() (QuoteBody, error) {
	b, err := r.enclaveReportBody()
	if err != nil {
		return nil, err
	}
	return &b, nil
}

func (r *quoteReader) td10Body() (QuoteBody, error) {
	b, err := r.td10ReportBody()
	if err != nil {
		return nil, err
	}
	return &b, nil
}

// lengthPrefixed reads a u32 length and that many bytes; lengths above Java's Int.MaxValue fail as in Scala.
func (r *quoteReader) lengthPrefixed(what string) ([]byte, error) {
	n, err := r.u32()
	if err != nil {
		return nil, err
	}
	if n > math.MaxInt32 {
		return nil, fmt.Errorf("%s overflow: %d", what, n)
	}
	return r.take(int(n)) // n <= MaxInt32 fits in int.
}

func (r *quoteReader) certData() (QuoteCertData, error) {
	keyType, err := r.u16()
	if err != nil {
		return QuoteCertData{}, err
	}
	data, err := r.lengthPrefixed("cert data size")
	if err != nil {
		return QuoteCertData{}, err
	}
	return QuoteCertData{KeyType: keyType, Data: data}, nil
}

// qeSection reads the QE report, its signature, the authentication data and the certification data, which version
// 3 places directly in the signature data and versions 4 and 5 inside a frame of type 6.
func (r *quoteReader) qeSection(s *QuoteSignatureData) error {
	start := r.pos
	qe, err := r.enclaveReportBody()
	if err != nil {
		return err
	}
	s.QEReportBody = qe
	s.QEReportMessage = r.data[start:r.pos:r.pos]
	if s.QEReportSignature, err = r.take(quoteSignatureSize); err != nil {
		return err
	}
	authLen, err := r.u16()
	if err != nil {
		return err
	}
	if s.AuthData, err = r.take(int(authLen)); err != nil {
		return err
	}
	s.CertData, err = r.certData()
	return err
}

func (r *quoteReader) signature(version uint16) (QuoteSignatureData, error) {
	data, err := r.lengthPrefixed("signature length")
	if err != nil {
		return QuoteSignatureData{}, err
	}
	sr := quoteReader{data: data}
	var s QuoteSignatureData
	if s.QuoteSignature, err = sr.take(quoteSignatureSize); err != nil {
		return QuoteSignatureData{}, err
	}
	if s.AttestationKey, err = sr.take(quoteAttestationKeySize); err != nil {
		return QuoteSignatureData{}, err
	}
	if version == quoteVersionWithV3Signature {
		err = sr.qeSection(&s)
	} else {
		err = sr.wrappedQESection(&s)
	}
	if err != nil {
		return QuoteSignatureData{}, err
	}
	if rem := sr.remaining(); rem != 0 {
		return QuoteSignatureData{}, fmt.Errorf("signature data has %d trailing bytes", rem)
	}
	return s, nil
}

// wrappedQESection reads the outer certification data frame of versions 4 and 5, which must be of type 6 and hold
// exactly the QE section.
func (r *quoteReader) wrappedQESection(s *QuoteSignatureData) error {
	outer, err := r.certData()
	if err != nil {
		return err
	}
	if outer.KeyType != ecdsaSigAuxDataKeyType {
		return fmt.Errorf("expected cert key type %d (ECDSA sig aux data), got %d", ecdsaSigAuxDataKeyType, outer.KeyType)
	}
	inner := quoteReader{data: outer.Data}
	if qErr := inner.qeSection(s); qErr != nil {
		return qErr
	}
	if rem := inner.remaining(); rem != 0 {
		return fmt.Errorf("quoting enclave cert data has %d trailing bytes", rem)
	}
	return nil
}

package dcap

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"fmt"
)

// QEIdentity is Intel's Enclave Identity V2 of the TD Quoting Enclave, as Scala's QeIdentity: which QE may vouch for
// a TD's attestation key, and how current its ISV SVN is. It is evaluated as Intel's QVL does (EnclaveReportVerifier).
type QEIdentity struct {
	Attributes     []byte
	AttributesMask []byte
	MRSigner       []byte
	TCBLevels      []QELevel
	ISVProdID      int
	MiscSelect     uint32
	MiscSelectMask uint32
}

// QELevel is a TCB level of the QE Identity, Scala's QeIdentity.Level.
type QELevel struct {
	Level  TCBLevel
	ISVSVN int
}

// qeValidStatuses is Scala QeIdentity.ValidStatuses.
const qeValidStatuses = tcbStatusSet(1<<TCBStatusUpToDate | 1<<TCBStatusOutOfDate | 1<<TCBStatusConfigurationNeeded |
	1<<TCBStatusRevoked | 1<<TCBStatusOutOfDateConfigurationNeeded)

const miscSelectSize = 4

// ParseQEIdentity reads the signed body of a TD QE Identity, the object Intel puts under "enclaveIdentity",
// as Scala DcapJson.parse followed by QeIdentity.parse does. The metadata (id, version, dates) is not checked here,
// see ParseCollateralMetadata.
func ParseQEIdentity(body []byte) (*QEIdentity, error) {
	v, err := parseJSON(body)
	if err != nil {
		return nil, err
	}
	return parseQEIdentity(v)
}

// parseQEIdentity is Scala QeIdentity.parse for an already parsed document. The fields are read in the order
// of the Scala for-comprehension, so the first error is the same.
func parseQEIdentity(v *jsonValue) (*QEIdentity, error) {
	miscSelect, err := jsonUint32LE(v.get("miscselect"), "miscselect")
	if err != nil {
		return nil, err
	}
	miscSelectMask, err := jsonUint32LE(v.get("miscselectMask"), "miscselectMask")
	if err != nil {
		return nil, err
	}
	attributes, err := jsonHex(v.get("attributes"), "attributes")
	if err != nil {
		return nil, err
	}
	attributesMask, err := jsonHex(v.get("attributesMask"), "attributesMask")
	if err != nil {
		return nil, err
	}
	mrSigner, err := jsonHex(v.get("mrsigner"), "mrsigner")
	if err != nil {
		return nil, err
	}
	isvProdID, err := jsonInteger(v.get("isvprodid"), "isvprodid")
	if err != nil {
		return nil, err
	}
	items, err := jsonArrayItems(v.get("tcbLevels"), "tcbLevels")
	if err != nil {
		return nil, err
	}
	levels := make([]QELevel, 0, len(items))
	for _, item := range items {
		isvSVN, iErr := jsonInteger(item.get("tcb").get("isvsvn"), "isvsvn")
		if iErr != nil {
			return nil, iErr
		}
		level, lErr := jsonTCBLevel(item, qeValidStatuses)
		if lErr != nil {
			return nil, lErr
		}
		levels = append(levels, QELevel{Level: level, ISVSVN: isvSVN})
	}
	return &QEIdentity{
		Attributes:     attributes,
		AttributesMask: attributesMask,
		MRSigner:       mrSigner,
		TCBLevels:      levels,
		ISVProdID:      isvProdID,
		MiscSelect:     miscSelect,
		MiscSelectMask: miscSelectMask,
	}, nil
}

// jsonUint32LE reads a hex string of 4 bytes as a little-endian number: the JSON spells MISCSELECT in the report's
// own byte order.
func jsonUint32LE(v *jsonValue, name string) (uint32, error) {
	b, err := jsonHex(v, name)
	if err != nil {
		return 0, err
	}
	if len(b) != miscSelectSize {
		return 0, fmt.Errorf("'%s' must be 4 bytes", name)
	}
	return binary.LittleEndian.Uint32(b), nil
}

// Evaluate checks the QE report of a quote against the identity, as Scala QeIdentity.evaluate does, and returns
// the first TCB level whose ISV SVN is not above the report's. The attributes are compared after a byte-wise AND
// with the mask, whose result is as long as the shorter of the two (see masked).
func (q *QEIdentity) Evaluate(report *EnclaveReportBody) (TCBLevel, error) {
	if report.MiscSelect&q.MiscSelectMask != q.MiscSelect {
		return TCBLevel{}, fmt.Errorf("QE MISCSELECT %d does not match", report.MiscSelect)
	}
	if !bytes.Equal(masked(report.SGXAttributes, q.AttributesMask), q.Attributes) {
		return TCBLevel{}, fmt.Errorf("QE attributes %s do not match", hex.EncodeToString(report.SGXAttributes))
	}
	if !bytes.Equal(report.MRSigner, q.MRSigner) {
		return TCBLevel{}, fmt.Errorf("QE signer %s is not %s",
			hex.EncodeToString(report.MRSigner), hex.EncodeToString(q.MRSigner))
	}
	if int(report.ISVProdID) != q.ISVProdID {
		return TCBLevel{}, fmt.Errorf("QE ISVPRODID %d is not %d", report.ISVProdID, q.ISVProdID)
	}
	for _, l := range q.TCBLevels {
		if l.ISVSVN <= int(report.ISVSVN) {
			return l.Level, nil
		}
	}
	return TCBLevel{}, fmt.Errorf("QE ISVSVN %d is below every TCB level", report.ISVSVN)
}

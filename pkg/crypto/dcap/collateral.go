package dcap

import (
	"encoding/hex"
	"errors"
	"fmt"
)

// Collateral kinds of ParseCollateralMetadata.
const (
	CollateralTDXTCBInfo     int64 = 0 // Intel TDX TCB Info.
	CollateralTDQEIdentity   int64 = 1 // Intel TD QE Identity.
	tdxTCBInfoVersion              = 3
	tdQEIdentityVersion            = 2
	fmspcHexLength                 = 12
	collateralTDXTCBInfoID         = "TDX"
	collateralTDQEIdentityID       = "TD_QE"
)

var errInvalidCollateral = errors.New("invalid DCAP collateral JSON or timestamp")

// CollateralMetadata is the result of ParseCollateralMetadata.
type CollateralMetadata struct {
	FMSPC            []byte // Six bytes for TCB Info, empty for QE Identity.
	EvaluationNumber int64  // tcbEvaluationDataNumber.
	IssueDate        int64  // issueDate in milliseconds since the epoch.
	NextUpdate       int64  // nextUpdate in milliseconds since the epoch.
}

// ParseCollateralMetadata reads the signed body of a TDX TCB Info (kind 0) or TD QE Identity (kind 1), the object
// Intel puts under "tcbInfo" or "enclaveIdentity", as Scala DcapCollateralMetadata.parse does.
func ParseCollateralMetadata(kind int64, body []byte) (CollateralMetadata, error) {
	v, err := parseJSON(body)
	if err != nil {
		return CollateralMetadata{}, fmt.Errorf("%w: %w", errInvalidCollateral, err)
	}
	return collateralMetadata(kind, v)
}

// decodeFMSPC decodes an FMSPC, exactly 12 hexadecimal digits of either case.
func decodeFMSPC(s string) ([]byte, bool) {
	if len(s) != fmspcHexLength {
		return nil, false
	}
	b, err := hex.DecodeString(s)
	return b, err == nil
}

// collateralMetadata is Scala DcapCollateralMetadata.parse(kind, json) for an already parsed document.
func collateralMetadata(kind int64, v *jsonValue) (CollateralMetadata, error) {
	if !v.isObject() {
		return CollateralMetadata{}, errors.New("expected one DCAP JSON object")
	}
	id, err := jsonText(v.get("id"), "id")
	if err != nil {
		return CollateralMetadata{}, err
	}
	version, ok := v.get("version").int64Value()
	if !ok {
		return CollateralMetadata{}, errors.New("invalid DCAP version")
	}
	var fmspc []byte
	switch {
	case kind == CollateralTDXTCBInfo && id == collateralTDXTCBInfoID && version == tdxTCBInfoVersion:
		s, tErr := jsonText(v.get("fmspc"), "fmspc")
		if tErr != nil {
			return CollateralMetadata{}, tErr
		}
		if fmspc, ok = decodeFMSPC(s); !ok {
			return CollateralMetadata{}, errors.New("invalid DCAP FMSPC")
		}
	case kind == CollateralTDQEIdentity && id == collateralTDQEIdentityID && version == tdQEIdentityVersion:
		fmspc = []byte{}
	default:
		return CollateralMetadata{}, errors.New("unsupported DCAP collateral profile")
	}
	number, ok := v.get("tcbEvaluationDataNumber").int64Value()
	if !ok {
		return CollateralMetadata{}, errors.New("invalid DCAP tcbEvaluationDataNumber")
	}
	if number < 0 {
		return CollateralMetadata{}, errors.New("invalid DCAP evaluation number")
	}
	issued, err := collateralTimestamp(v, "issueDate")
	if err != nil {
		return CollateralMetadata{}, err
	}
	expiry, err := collateralTimestamp(v, "nextUpdate")
	if err != nil {
		return CollateralMetadata{}, err
	}
	if issued > expiry {
		return CollateralMetadata{}, errors.New("invalid DCAP validity window")
	}
	return CollateralMetadata{FMSPC: fmspc, EvaluationNumber: number, IssueDate: issued, NextUpdate: expiry}, nil
}

func collateralTimestamp(v *jsonValue, name string) (int64, error) {
	s, err := jsonText(v.get(name), name)
	if err != nil {
		return 0, err
	}
	ms, err := parseInstantMillis(s)
	if err != nil {
		return 0, fmt.Errorf("%w: %s: %w", errInvalidCollateral, name, err)
	}
	return ms, nil
}

package dcap

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"

	"github.com/wavesplatform/gowaves/pkg/crypto"
)

// TCBStatus is a TCB status of Intel's collateral, Scala's TdxTcbInfo.TcbStatus.
type TCBStatus byte

// The TCB statuses in the order of the Scala enum.
const (
	TCBStatusUpToDate TCBStatus = iota
	TCBStatusSWHardeningNeeded
	TCBStatusConfigurationNeeded
	TCBStatusConfigurationAndSWHardeningNeeded
	TCBStatusOutOfDate
	TCBStatusOutOfDateConfigurationNeeded
	TCBStatusRevoked
	TCBStatusTDRelaunchAdvised
	TCBStatusTDRelaunchAdvisedConfigurationNeeded
)

// tcbStatusCount is untyped so that switches over TCBStatus need not list it.
const tcbStatusCount = int(TCBStatusTDRelaunchAdvisedConfigurationNeeded) + 1

// String returns the name of the status as Intel spells it in the collateral.
func (s TCBStatus) String() string {
	switch s {
	case TCBStatusUpToDate:
		return "UpToDate"
	case TCBStatusSWHardeningNeeded:
		return "SWHardeningNeeded"
	case TCBStatusConfigurationNeeded:
		return "ConfigurationNeeded"
	case TCBStatusConfigurationAndSWHardeningNeeded:
		return "ConfigurationAndSWHardeningNeeded"
	case TCBStatusOutOfDate:
		return "OutOfDate"
	case TCBStatusOutOfDateConfigurationNeeded:
		return "OutOfDateConfigurationNeeded"
	case TCBStatusRevoked:
		return "Revoked"
	case TCBStatusTDRelaunchAdvised:
		return "TDRelaunchAdvised"
	case TCBStatusTDRelaunchAdvisedConfigurationNeeded:
		return "TDRelaunchAdvisedConfigurationNeeded"
	default:
		return fmt.Sprintf("TCBStatus(%d)", byte(s))
	}
}

// parseTCBStatus is Scala TcbStatus.parse: the name must match exactly, case included.
func parseTCBStatus(name string) (TCBStatus, error) {
	for s := range TCBStatus(tcbStatusCount) {
		if s.String() == name {
			return s, nil
		}
	}
	return 0, fmt.Errorf("unknown TCB status %s", name)
}

// tcbStatusSet is a set of TCB statuses, one bit per status.
type tcbStatusSet uint16

func (s tcbStatusSet) contains(st TCBStatus) bool {
	return int(st) < tcbStatusCount && s&(1<<st) != 0
}

// TCBLevel is a TCB status with its advisories, Scala's TdxTcbInfo.TcbLevel.
type TCBLevel struct {
	AdvisoryIDs []string // Empty when the level has none.
	Status      TCBStatus
}

// TDXTCBInfo is Intel's TDX TCB Info V3 for one platform model (FMSPC), as Scala's TdxTcbInfo. It is evaluated as
// Intel's QVL does: its TDX module check, then checkTcbLevel.
type TDXTCBInfo struct {
	PCEID     []byte
	TDXModule TDXModule
	// TDXModuleIdentities is keyed by the id upper-cased as Java's toUpperCase(Locale.ROOT) does; of ids that
	// upper-case alike, the last one wins.
	TDXModuleIdentities map[string]TDXModuleIdentity
	TCBLevels           []PlatformLevel
}

// TDXModule is the signer and attributes of a TDX module, Scala's TdxTcbInfo.TdxModule.
type TDXModule struct {
	MRSigner       []byte
	Attributes     []byte
	AttributesMask []byte
}

// ModuleLevel is a TCB level of a TDX module identity, Scala's TdxTcbInfo.ModuleLevel.
type ModuleLevel struct {
	Level  TCBLevel
	ISVSVN int
}

// TDXModuleIdentity is a TDX module identity, Scala's TdxTcbInfo.TdxModuleIdentity.
type TDXModuleIdentity struct {
	Module    TDXModule
	TCBLevels []ModuleLevel
}

// PlatformLevel is a TCB level of the platform, Scala's TdxTcbInfo.PlatformLevel.
type PlatformLevel struct {
	Level  TCBLevel
	SGXSVN [tcbComponentCount]int
	TDXSVN [tcbComponentCount]int
	PCESVN int
}

const (
	tcbComponentCount = 16
	tcbComponentMax   = 255
	// moduleSVNIndex and moduleVersionIndex are the bytes of the TEE TCB SVN that hold the TDX module's own SVN and
	// version.
	moduleSVNIndex     = 0
	moduleVersionIndex = 1
)

// platformStatuses and moduleStatuses are Scala TdxTcbInfo.PlatformStatuses and ModuleStatuses.
const (
	platformStatuses = tcbStatusSet(1<<TCBStatusUpToDate | 1<<TCBStatusSWHardeningNeeded |
		1<<TCBStatusConfigurationNeeded | 1<<TCBStatusConfigurationAndSWHardeningNeeded | 1<<TCBStatusOutOfDate |
		1<<TCBStatusOutOfDateConfigurationNeeded | 1<<TCBStatusRevoked)
	moduleStatuses = tcbStatusSet(1<<TCBStatusUpToDate | 1<<TCBStatusOutOfDate | 1<<TCBStatusRevoked)
)

// ParseTDXTCBInfo reads the signed body of a TDX TCB Info, the object Intel puts under "tcbInfo", as Scala
// DcapJson.parse followed by TdxTcbInfo.parse does. The metadata (id, version, FMSPC, dates) is not checked here,
// see ParseCollateralMetadata.
func ParseTDXTCBInfo(body []byte) (*TDXTCBInfo, error) {
	v, err := parseJSON(body)
	if err != nil {
		return nil, err
	}
	return parseTDXTCBInfo(v)
}

// parseTDXTCBInfo is Scala TdxTcbInfo.parse for an already parsed document. The fields are read in the order of
// the Scala code, so the first error is the same.
func parseTDXTCBInfo(v *jsonValue) (*TDXTCBInfo, error) {
	pceID, err := jsonHex(v.get("pceId"), "pceId")
	if err != nil {
		return nil, err
	}
	module, err := jsonTDXModule(v.get("tdxModule"))
	if err != nil {
		return nil, err
	}
	// Needed only for a module version above 0, where its absence fails the evaluation.
	identityItems, err := jsonOptionalArray(v.get("tdxModuleIdentities"), "tdxModuleIdentities")
	if err != nil {
		return nil, err
	}
	identities := make(map[string]TDXModuleIdentity, len(identityItems))
	for _, item := range identityItems {
		id, identity, iErr := jsonTDXModuleIdentity(item)
		if iErr != nil {
			return nil, iErr
		}
		identities[id] = identity
	}
	levelItems, err := jsonArrayItems(v.get("tcbLevels"), "tcbLevels")
	if err != nil {
		return nil, err
	}
	levels := make([]PlatformLevel, 0, len(levelItems))
	for _, item := range levelItems {
		level, lErr := jsonPlatformLevel(item)
		if lErr != nil {
			return nil, lErr
		}
		levels = append(levels, level)
	}
	return &TDXTCBInfo{PCEID: pceID, TDXModule: module, TDXModuleIdentities: identities, TCBLevels: levels}, nil
}

// jsonTDXModuleIdentity is Scala TdxTcbInfo.moduleIdentity. The id is upper-cased as Java does, because QVL
// matches ids regardless of case. Only keys of the form TDX_XX are ever looked up; Java's full case mapping
// matters for them because "ﬀ" upper-cases to "FF".
func jsonTDXModuleIdentity(v *jsonValue) (string, TDXModuleIdentity, error) {
	id, err := jsonText(v.get("id"), "id")
	if err != nil {
		return "", TDXModuleIdentity{}, err
	}
	module, err := jsonTDXModule(v)
	if err != nil {
		return "", TDXModuleIdentity{}, err
	}
	items, err := jsonArrayItems(v.get("tcbLevels"), "tcbLevels")
	if err != nil {
		return "", TDXModuleIdentity{}, err
	}
	levels := make([]ModuleLevel, 0, len(items))
	for _, item := range items {
		isvSVN, iErr := jsonInteger(item.get("tcb").get("isvsvn"), "isvsvn")
		if iErr != nil {
			return "", TDXModuleIdentity{}, iErr
		}
		level, lErr := jsonTCBLevel(item, moduleStatuses)
		if lErr != nil {
			return "", TDXModuleIdentity{}, lErr
		}
		levels = append(levels, ModuleLevel{Level: level, ISVSVN: isvSVN})
	}
	return crypto.JavaUpperCase(id), TDXModuleIdentity{Module: module, TCBLevels: levels}, nil
}

// jsonTDXModule is Scala TdxTcbInfo.module.
func jsonTDXModule(v *jsonValue) (TDXModule, error) {
	mrSigner, err := jsonHex(v.get("mrsigner"), "mrsigner")
	if err != nil {
		return TDXModule{}, err
	}
	attributes, err := jsonHex(v.get("attributes"), "attributes")
	if err != nil {
		return TDXModule{}, err
	}
	attributesMask, err := jsonHex(v.get("attributesMask"), "attributesMask")
	if err != nil {
		return TDXModule{}, err
	}
	return TDXModule{MRSigner: mrSigner, Attributes: attributes, AttributesMask: attributesMask}, nil
}

// jsonPlatformLevel is Scala TdxTcbInfo.platformLevel.
func jsonPlatformLevel(v *jsonValue) (PlatformLevel, error) {
	tcb := v.get("tcb")
	sgxSVN, err := jsonComponents(tcb.get("sgxtcbcomponents"), "sgxtcbcomponents")
	if err != nil {
		return PlatformLevel{}, err
	}
	pceSVN, err := jsonInteger(tcb.get("pcesvn"), "pcesvn")
	if err != nil {
		return PlatformLevel{}, err
	}
	tdxSVN, err := jsonComponents(tcb.get("tdxtcbcomponents"), "tdxtcbcomponents")
	if err != nil {
		return PlatformLevel{}, err
	}
	level, err := jsonTCBLevel(v, platformStatuses)
	if err != nil {
		return PlatformLevel{}, err
	}
	return PlatformLevel{Level: level, SGXSVN: sgxSVN, TDXSVN: tdxSVN, PCESVN: pceSVN}, nil
}

// jsonComponents is Scala DcapJson.components with the count 16: an array of exactly 16 objects whose "svn" is an
// integer from 0 to 255. All other members of the objects are ignored.
func jsonComponents(v *jsonValue, name string) ([tcbComponentCount]int, error) {
	var r [tcbComponentCount]int
	items, err := jsonArrayItems(v, name)
	if err != nil {
		return r, err
	}
	for i, item := range items {
		svn, iErr := jsonInteger(item.get("svn"), name)
		if iErr != nil {
			return r, iErr
		}
		if i < tcbComponentCount {
			r[i] = svn
		}
		if svn > tcbComponentMax {
			return r, fmt.Errorf("invalid DCAP %s", name)
		}
	}
	if len(items) != tcbComponentCount {
		return r, fmt.Errorf("invalid DCAP %s", name)
	}
	return r, nil
}

// Evaluate rates the platform, TDX module and Quoting Enclave of a TD quote, as Scala TdxTcbInfo.evaluate does.
// qe is the Quoting Enclave's level from QEIdentity.Evaluate. The TEE TCB SVN of a TD 1.5 quote's launch is
// rated, and the status changed to a relaunch advice if the module has since been updated in place to a current one.
func (t *TDXTCBInfo) Evaluate(pck *PCKTCB, quote *Quote, qe TCBLevel) (TCBLevel, error) {
	var report *TD10ReportBody
	var teeTCBSVN2 []byte
	switch b := quote.Body.(type) {
	case *TD10ReportBody:
		report = b
	case *TD15ReportBody:
		report, teeTCBSVN2 = &b.TD10, b.TEETCBSVN2
	default:
		return TCBLevel{}, errors.New("TDX TCB Info can't rate an SGX quote")
	}
	if !bytes.Equal(pck.PCEID, t.PCEID) {
		return TCBLevel{}, fmt.Errorf("PCE ID %s is not the TCB Info's %s",
			hex.EncodeToString(pck.PCEID), hex.EncodeToString(t.PCEID))
	}
	if err := t.checkModule(report); err != nil {
		return TCBLevel{}, err
	}
	launch, err := t.evaluateSVN(pck, report.TEETCBSVN, qe)
	if err != nil {
		return TCBLevel{}, err
	}
	if teeTCBSVN2 == nil {
		return launch, nil
	}
	current, err := t.evaluateSVN(pck, teeTCBSVN2, qe)
	if err != nil {
		return TCBLevel{}, err
	}
	launch.Status = relaunch(launch.Status, current.Status)
	return launch, nil
}

// checkModule is Scala TdxTcbInfo.checkModule. As QVL, which compares no mask here, any SEAM attribute set fails.
func (t *TDXTCBInfo) checkModule(report *TD10ReportBody) error {
	module := t.TDXModule
	if version := report.TEETCBSVN[moduleVersionIndex]; version != 0 {
		identity, err := t.identity(version)
		if err != nil {
			return err
		}
		module = identity.Module
	}
	if !bytes.Equal(report.MRSignerSeam, module.MRSigner) {
		return fmt.Errorf("TDX module signer %s is not %s",
			hex.EncodeToString(report.MRSignerSeam), hex.EncodeToString(module.MRSigner))
	}
	if !allZero(report.SeamAttributes) || !bytes.Equal(report.SeamAttributes, module.Attributes) {
		return fmt.Errorf("TDX module attributes %s do not match %s",
			hex.EncodeToString(report.SeamAttributes), hex.EncodeToString(module.Attributes))
	}
	return nil
}

// evaluateSVN is Scala TdxTcbInfo.evaluateSvn. Bytes 0 and 1 of the TEE TCB SVN are the module's own SVN and
// version; when the version is not 0, the module's identity rates them instead of the platform levels.
func (t *TDXTCBInfo) evaluateSVN(pck *PCKTCB, teeTCBSVN []byte, qe TCBLevel) (TCBLevel, error) {
	version := teeTCBSVN[moduleVersionIndex]
	from := 0
	if version != 0 {
		from = moduleVersionIndex + 1
	}
	var platform *TCBLevel
	for i := range t.TCBLevels {
		l := &t.TCBLevels[i]
		if meets(pck.CPUSVN[:], l.SGXSVN[:]) && pck.PCESVN >= l.PCESVN && meetsBytes(teeTCBSVN[from:], l.TDXSVN[from:]) {
			platform = &l.Level
			break
		}
	}
	if platform == nil {
		return TCBLevel{}, errors.New("platform TCB is below every TCB level")
	}
	var module *TCBLevel
	if version != 0 {
		identity, err := t.identity(version)
		if err != nil {
			return TCBLevel{}, err
		}
		svn := int(teeTCBSVN[moduleSVNIndex])
		for i := range identity.TCBLevels {
			if l := &identity.TCBLevels[i]; svn >= l.ISVSVN {
				module = &l.Level
				break
			}
		}
		if module == nil {
			return TCBLevel{}, fmt.Errorf("TDX module SVN %d is below every TCB level", svn)
		}
	}
	components := []TCBStatus{qe.Status}
	advisories := slices.Concat(platform.AdvisoryIDs, qe.AdvisoryIDs)
	if module != nil {
		components = append(components, module.Status)
		advisories = append(advisories, module.AdvisoryIDs...)
	}
	return TCBLevel{AdvisoryIDs: advisories, Status: converge(platform.Status, components)}, nil
}

// identity returns the module identity for the version, keyed as TDX_XX with the version in two upper-case hex
// digits.
func (t *TDXTCBInfo) identity(version byte) (TDXModuleIdentity, error) {
	id := fmt.Sprintf("TDX_%02X", version)
	identity, ok := t.TDXModuleIdentities[id]
	if !ok {
		return TDXModuleIdentity{}, fmt.Errorf("no TDX module identity %s", id)
	}
	return identity, nil
}

// meets reports whether every SVN is at least the level's component at the same position.
func meets(svn, level []int) bool {
	for i := range min(len(svn), len(level)) {
		if svn[i] < level[i] {
			return false
		}
	}
	return true
}

// meetsBytes is meets for SVNs given as bytes, read unsigned.
func meetsBytes(svn []byte, level []int) bool {
	for i := range min(len(svn), len(level)) {
		if int(svn[i]) < level[i] {
			return false
		}
	}
	return true
}

func allZero(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
}

// converge is Scala TdxTcbInfo.converge, QVL's convergeTcbStatuses: an out-of-date module or Quoting Enclave makes
// a current platform out of date, a revoked one revokes it, and their other statuses leave it as it is.
func converge(platform TCBStatus, components []TCBStatus) TCBStatus {
	switch {
	case slices.Contains(components, TCBStatusRevoked):
		return TCBStatusRevoked
	case slices.Contains(components, TCBStatusOutOfDate):
		switch platform {
		case TCBStatusUpToDate, TCBStatusSWHardeningNeeded:
			return TCBStatusOutOfDate
		case TCBStatusConfigurationNeeded, TCBStatusConfigurationAndSWHardeningNeeded:
			return TCBStatusOutOfDateConfigurationNeeded
		case TCBStatusOutOfDate, TCBStatusOutOfDateConfigurationNeeded, TCBStatusRevoked,
			TCBStatusTDRelaunchAdvised, TCBStatusTDRelaunchAdvisedConfigurationNeeded:
			return platform
		default:
			return platform
		}
	default:
		return platform
	}
}

// relaunch is Scala TdxTcbInfo.relaunch, QVL's checkForRelaunch: a TD launched on an out-of-date module that has
// since been updated in place to a current one only needs relaunching.
func relaunch(launch, current TCBStatus) TCBStatus {
	const (
		currentStatuses = tcbStatusSet(1<<TCBStatusUpToDate | 1<<TCBStatusSWHardeningNeeded |
			1<<TCBStatusConfigurationNeeded | 1<<TCBStatusConfigurationAndSWHardeningNeeded)
		configurationStatuses = tcbStatusSet(1<<TCBStatusConfigurationNeeded |
			1<<TCBStatusOutOfDateConfigurationNeeded | 1<<TCBStatusConfigurationAndSWHardeningNeeded)
	)
	if (launch != TCBStatusOutOfDate && launch != TCBStatusOutOfDateConfigurationNeeded) ||
		!currentStatuses.contains(current) {
		return launch
	}
	if configurationStatuses.contains(launch) || configurationStatuses.contains(current) {
		return TCBStatusTDRelaunchAdvisedConfigurationNeeded
	}
	return TCBStatusTDRelaunchAdvised
}

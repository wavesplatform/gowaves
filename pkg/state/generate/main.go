// Command generate writes the CBOR encoders and decoders of the hot state records into pkg/state/cbor_gen.go.
//
// The generator code lives in the internal cborgen package, a fork of the map-encoder generator of
// github.com/whyrusleeping/cbor-gen (MIT, see internal/cborgen/LICENSE).
//
// # Running
//
// The command is wired to pkg/state through the //go:generate directive in pkg/state/cbor_records.go.
// After changing any of the generated record types, regenerate and commit the result:
//
//	go generate ./pkg/state
//
// or, from the pkg/state directory, go run ./generate. The flags are:
//
//	-dir     directory of the package with the record types (default ".")
//	-output  output file, relative to -dir unless absolute (default "cbor_gen.go")
//	-types   comma separated list of record types (default: the hot records listed in defaultTypes)
//
// TestCommittedFileIsUpToDate fails when the committed cbor_gen.go differs from the generator output.
//
// # Generated code
//
// For each type T the generated file contains:
//   - TCBORMaxSize, the largest encoded size of the record;
//   - func (r *T) appendCBOR(dst []byte) []byte, which appends the encoded record to dst;
//   - func (r *T) decodeCBOR(data []byte) bool, which decodes the record and reports whether it succeeded;
//
// plus the shared cbgReader helpers, emitted once per file.
//
// # Supported tags and field types
//
// Every exported field must be tagged with `cbor:"N,keyasint"` or `cbor:"N,keyasint,omitempty"`, or with `cbor:"-"` to
// be skipped. N is a canonical decimal integer in [0, 254]; keys must be unique and declared in strictly ascending
// order. Unexported fields are ignored, as fxamacker/cbor does, unless they carry a cbor tag (such as the `_` field
// with the toarray option), which is rejected. Fields without a cbor tag, string keys, other options and embedded
// fields are rejected, as are types implementing custom CBOR (un)marshalers. Supported field types are fixed-size
// signed and unsigned integers and named integer types (for example LeaseStatus, ast.LibraryVersion, proto.Height),
// booleans, non-empty fixed-size byte arrays and named byte array types (crypto.PublicKey, crypto.Digest,
// proto.WavesAddress), and pointers to byte arrays (which require omitempty). With omitempty, zero integers, false
// booleans and nil pointers are skipped; fixed-size arrays are never skipped, as in fxamacker/cbor.
//
// # Byte-compatibility contract
//
// The generated code must stay interchangeable with fxamacker/cbor (default options), so the on-disk format,
// StateVersion and migrations are unaffected:
//   - appendCBOR produces exactly the bytes cbor.Marshal produces: a definite-length map whose head counts only
//     the written fields, integer keys in declaration order, shortest-form heads, signed integers as major
//     type 0 or 1, booleans as simple values and byte arrays as byte strings;
//   - decodeCBOR accepts any definite-length map with integer keys in strictly ascending order (including
//     non-shortest heads), sets only the fields present in the input and returns false on anything else
//     (unknown keys, tags, indefinite lengths, wrong byte-string sizes, out-of-range values, trailing bytes).
//     Callers then fall back to cbor.Unmarshal, so decoding results and errors never change.
//
// The contract is checked by the edge-value, random-value and fuzz tests in pkg/state/cbor_gen_internal_test.go
// and in internal/cborgen/gentest, which compare the generated code with cbor.Marshal and cbor.Unmarshal.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/wavesplatform/gowaves/pkg/state/generate/internal/cborgen"
)

// defaultTypes are the hot state records with generated CBOR encoders and decoders.
const defaultTypes = "balanceProfile,assetBalanceRecord,assetConstInfo,leasing,scriptBasicInfoRecord"

func main() {
	if err := run(os.Args[1:]); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "generate: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("generate", flag.ContinueOnError)
	dir := fs.String("dir", ".", "Directory of the package with the record types.")
	output := fs.String("output", "cbor_gen.go", "Output file, relative to the package directory unless absolute.")
	typeList := fs.String("types", defaultTypes, "Comma separated list of record types.")
	if err := fs.Parse(args); err != nil {
		return err
	}
	out := *output
	if !filepath.IsAbs(out) {
		out = filepath.Join(*dir, out)
	}
	return generate(*dir, out, splitTypes(*typeList))
}

func splitTypes(s string) []string {
	var res []string
	for t := range strings.SplitSeq(s, ",") {
		if t = strings.TrimSpace(t); t != "" {
			res = append(res, t)
		}
	}
	return res
}

func generate(dir, output string, typeNames []string) error {
	pkg, err := cborgen.Load(dir, output, typeNames)
	if err != nil {
		return err
	}
	return cborgen.Gen{}.WriteMapEncodersToFile(output, pkg.Name, pkg.TypeInfos)
}

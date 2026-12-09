// Package cborgen generates CBOR encoders and decoders for structs whose fields are tagged with
// `cbor:"N,keyasint[,omitempty]"`, producing exactly the bytes fxamacker/cbor (default options) produces for them.
//
// The package is a fork of the map-encoder generator of github.com/whyrusleeping/cbor-gen
// (commit 443b860810ec7dd5d086b9686b2526437759240a), distributed under the MIT license, see the LICENSE file in
// this directory. Upstream cbor-gen writes only tuple (array) layouts or maps with string keys sorted by length,
// and its generated code depends on the cbg runtime (CborWriter/CborReader over io.Writer/io.Reader). This fork
// keeps the overall structure of the upstream generator (type info parsing, tag parsing, template based emission,
// file writing) but:
//   - removes the tuple and string-key paths;
//   - reads field types with go/types instead of reflection, so unexported types of the target package can be
//     generated for;
//   - parses fxamacker's `cbor` tags instead of upstream's `cborgen` tags and supports only integer keys
//     (keyasint), which must be unique and declared in strictly ascending order;
//   - supports only the field types the hot state records use: fixed-size integers (and named integer types),
//     booleans, fixed-size byte arrays (and named byte array types) and pointers to fixed-size byte arrays.
package cborgen

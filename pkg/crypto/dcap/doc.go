// Package dcap implements the parts of Intel DCAP collateral handling that Ride V10 functions need:
// a strict JSON reader compatible with the Scala node, collateral metadata, issuer roles, dstack MR config, parsing of
// quotes, the PCK certificate chain, TD QE Identity and TDX TCB Info, and the verification of TDX quotes with them
// (CollateralKeys and VerifyQuote).
//
// Every input can be chosen by a script or a transaction sender, so the rules follow the Scala implementation
// (Waves PR #4165) exactly; any difference would fork the network.
package dcap

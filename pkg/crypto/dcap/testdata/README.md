# Test fixtures

Copied unmodified from Waves PR #4165 (`wavesplatform/Waves`, branch `docs/hearth-chain-contract`, commit `4b72d08fbc`).

- `hearth/` is `node/tests/src/test/resources/hearth/` without `collateral.ride`; its `README.md` explains each file.
- `dcap/` holds `testnet-qe-identity.json`, `testnet-tcb-info-b0c06f000000.json`, `tcb_info_v3_sgx.json`,
  `quotev3.hex`, `quotev4.hex`, `testnet-startboost-51018.hex` and `SOURCE.md` from `lang/tests/src/test/resources/dcap/`.
  `quotev5.dat` was added later, unmodified from PR head `b5beb9aa71`; Gowaves added the last line of `SOURCE.md` about
  it. The quote tests also build version 5 quotes from `quotev4.hex` for the body types and TD 1.5 fields.

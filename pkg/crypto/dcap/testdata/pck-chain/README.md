# PCK certificate chain parser: test inputs

Inputs for the strict PCK chain parser of Waves PR #4165 (`PckCertificateChain.parse`).

- `inputs/`: `ok.pem` is a valid chain (test root, issuer, leaf; the keys were not saved). Every other file is one
  change of it. The folder is binary in `.gitattributes`: line ends and NUL bytes are part of the tests.
  - `canon-*.pem` test the canonical DER rule of `b5beb9aa71`: each replaces the leaf with a copy that
    is changed in one field. The `cert-issuer-bc-trueac-c`, `cert-issuer-negserial`, `cert-leaf-ku-unusedbits-*`
    and `cert-leaf-key-dh` inputs reproduce certificate differences found by random mutation (see below). The code
    review added `canon-alg-*` (algorithm parameters), `canon-version-v1-*` and `canon-version-v2-*` (extra fields
    by version), `der-size-4096` and `der-size-4097` (the size limit on a loadable leaf), `chain-leaf-from-root`
    (the CA is the root) and `chain-root-not-ca`. All of them are written by `src/gen_inputs.py inputs/ok.pem <dir>`,
    which also writes `canon-control.pem`, a copy of `ok.pem` that checks the generator.
- `results.tsv`: accept or reject per input.
  - `jdk11` to `jdk27`: a Java copy of the parser at commit `4c51bf34b1` (names compared with
    `X500Principal.equals`), run on Temurin 11.0.33.1, 17.0.21.1, 21.0.13.1, 25.0.5.1 and OpenJDK 27.0.1.1.
  - `go`: a Go prototype (`x509.ParseCertificate`, names compared as raw bytes) on Go 1.27.5.
  - `scala`: `src/Strict.java`, a Java copy of the parser at PR head `b5beb9aa71` (names compared as DER bytes,
    each certificate must equal its BouncyCastle DER re-encoding), run on Temurin 21.0.13 with BouncyCastle
    bcprov 1.87 and Conscrypt 2.10.0, as Scala nodes do. This is the expected result of the Gowaves tests.
  - The inputs added after the first measurement have only the `scala` column; the others are `-`.

Run `src/Strict.java`: compile with `javac --release 21 -cp bcprov-jdk18on-1.87.jar:conscrypt-openjdk-2.10.0.jar`
and run `java -cp .:bcprov-jdk18on-1.87.jar:conscrypt-openjdk-2.10.0.jar Strict inputs`.

Random mutation: `src/mutate.py inputs <dir> 20000 7` writes about 8500 chains, each with one to three structural
changes of the leaf or the CA of an input above (`ok.pem` and `canon-*`). On 2026-12-22 Gowaves and `src/Strict.java`
gave different results on 16 of them, all in the certificate loader and none in the canonical DER rule: a set
unused bit in a key usage, cA as a BOOLEAN other than 0xff and a negative serial number (Scala accepts) and a leaf
key with the X9.42 DH algorithm (Scala rejects).

import base64, sys, os
src = sys.argv[1]; out = sys.argv[2]
s = open(src).read()
END = '-----END CERTIFICATE-----\n'
blocks = [b + END for b in s.split(END)[:-1]]
ders = [base64.b64decode(b.replace('-----BEGIN CERTIFICATE-----\n', '').replace(END, '').replace('\n', '')) for b in blocks]

def L(n):
    if n < 128: return bytes([n])
    b = n.to_bytes((n.bit_length() + 7) // 8, 'big')
    return bytes([0x80 | len(b)]) + b
def tlv(tag, content): return bytes([tag]) + L(len(content)) + content
def seq(*xs): return tlv(0x30, b''.join(xs))
def set_(*xs): return tlv(0x31, b''.join(xs))
def oid(hexs): return tlv(0x06, bytes.fromhex(hexs))
def pstr(t): return tlv(0x13, t.encode())

def parse(b, i=0):
    tag = b[i]; l = b[i + 1]; h = 2
    if l & 0x80:
        n = l & 0x7f; l = int.from_bytes(b[i + 2:i + 2 + n], 'big'); h = 2 + n
    return tag, b[i + h:i + h + l], b[i:i + h + l]
def children(content):
    res = []; i = 0
    while i < len(content):
        _, _, full = parse(content, i); res.append(full); i += len(full)
    return res

leaf = ders[0]
tbs, sigalg, sig = children(parse(leaf)[1])
version, serial, alg, issuer, validity, subject, spki, exts = children(parse(tbs)[1])
extseq = children(parse(exts)[1])[0]
ku, aki = children(parse(extseq)[1])

CN = oid('550403'); O = oid('55040a'); C = oid('550406')
KU_OID = oid('551d0f')

def cert(fields, alg2=None): return seq(seq(*fields), alg2 or sigalg, sig)
def ext3(*e): return tlv(0xa3, seq(*e))
base = [version, serial, alg, issuer, validity, subject, spki]
def with_exts(*e): return base + [ext3(*e)]
std = with_exts(ku, aki)

utc_nb = children(parse(validity)[1])[0]
def val(nb, na): return seq(nb, na)
def gen(t): return tlv(0x18, t.encode())
def with_subject(sub): return cert([version, serial, alg, issuer, validity, sub, spki, ext3(ku, aki)])
def with_validity(v): return cert([version, serial, alg, issuer, v, subject, spki, ext3(ku, aki)])

cases = {}
cases['canon-control'] = cert(std)
cases['canon-version-absent-v1'] = cert([serial, alg, issuer, validity, subject, spki])
cases['canon-version-explicit-v1'] = cert([tlv(0xa0, tlv(0x02, b'\x00')), serial, alg, issuer, validity, subject, spki])
cases['canon-version-v2'] = cert([tlv(0xa0, tlv(0x02, b'\x01')), serial, alg, issuer, validity, subject, spki])
ku_val = children(parse(ku)[1])[-1]
cases['canon-ext-critical-false'] = cert(with_exts(seq(KU_OID, tlv(0x01, b'\x00'), ku_val), aki))
cases['canon-ext-critical-01'] = cert(with_exts(seq(KU_OID, tlv(0x01, b'\x01'), ku_val), aki))
cases['canon-ext-noncritical'] = cert(with_exts(seq(KU_OID, ku_val), aki))
cases['canon-ext-octets-constructed'] = cert(with_exts(seq(KU_OID, tlv(0x01, b'\xff'), tlv(0x24, ku_val)), aki))
cases['canon-ext-repeated'] = cert(with_exts(ku, aki, aki))
cases['canon-ext-empty'] = cert(base + [tlv(0xa3, seq())])
cases['canon-ext-trailing-in-3'] = cert(base + [tlv(0xa3, seq(ku, aki) + tlv(0x05, b''))])
cases['canon-ext-trailing-after-3'] = cert(std + [tlv(0xa4, b'')])
cases['canon-empty-issuer'] = cert([version, serial, alg, seq(), validity, subject, spki, ext3(ku, aki)])
# A multi-valued RDN in the leaf subject: O (a 15-byte SEQUENCE) sorts before CN (a 16-byte SEQUENCE).
atv_o = seq(O, pstr('Test Org')); atv_cn = seq(CN, pstr('Test Leaf'))
subj_c = set_(seq(C, pstr('US')))
cases['canon-rdn-sorted'] = with_subject(seq(subj_c, set_(atv_o, atv_cn)))
cases['canon-rdn-unsorted'] = with_subject(seq(subj_c, set_(atv_cn, atv_o)))
cases['canon-rdn-empty-set'] = with_subject(seq(subj_c, set_(), set_(atv_o), set_(atv_cn)))
cases['canon-len-nonminimal-serial'] = cert([version, bytes([0x02, 0x81, 0x08]) + serial[2:], alg, issuer, validity, subject, spki, ext3(ku, aki)])
cases['canon-subject-cn-constructed'] = with_subject(seq(subj_c, set_(atv_o), set_(seq(CN, tlv(0x33, pstr('Test Leaf'))))))
cases['canon-subject-indefinite-set'] = with_subject(seq(subj_c, set_(atv_o), b'\x31\x80' + atv_cn + b'\x00\x00'))
cases['canon-uid-clear'] = cert(base + [tlv(0x81, b'\x07\x80'), ext3(ku, aki)])
cases['canon-uid-unusedbits'] = cert(base + [tlv(0x81, b'\x07\x81'), ext3(ku, aki)])
cases['canon-uid-both'] = cert(base + [tlv(0x81, b'\x00\x01'), tlv(0x82, b'\x00\x02'), ext3(ku, aki)])
cases['canon-uid-reversed'] = cert(base + [tlv(0x82, b'\x00\x02'), tlv(0x81, b'\x00\x01'), ext3(ku, aki)])
cases['canon-uid-constructed'] = cert(base + [tlv(0xa1, tlv(0x03, b'\x00\x01')), ext3(ku, aki)])
cases['canon-time-gen'] = with_validity(val(utc_nb, gen('20501231235959Z')))
cases['canon-time-gen-frac'] = with_validity(val(utc_nb, gen('20501231235959.5Z')))
cases['canon-time-gen-frac0'] = with_validity(val(utc_nb, gen('20501231235959.50Z')))
cases['canon-time-gen-comma'] = with_validity(val(utc_nb, gen('20501231235959,5Z')))
cases['canon-time-gen-nosec'] = with_validity(val(utc_nb, gen('205012312359Z')))
cases['canon-time-gen-offset'] = with_validity(val(utc_nb, gen('20501231235959+0100')))
cases['canon-time-utc-offset'] = with_validity(val(utc_nb, tlv(0x17, b'271222083230+0100')))
cases['canon-time-utc-nosec'] = with_validity(val(utc_nb, tlv(0x17, b'2712220832Z')))
alg_null = seq(oid('2a8648ce3d040302'), tlv(0x05, b''))
cases['canon-alg-null-params'] = seq(seq(version, serial, alg_null, issuer, validity, subject, spki, ext3(ku, aki)), alg_null, sig)

def block(x):
    b = base64.b64encode(x).decode()
    return '-----BEGIN CERTIFICATE-----\n' + '\n'.join(b[i:i + 64] for i in range(0, len(b), 64)) + '\n' + END

for name, d in cases.items():
    with open(os.path.join(out, name + '.pem'), 'w', newline='') as fh:
        fh.write(block(d) + blocks[1] + blocks[2])
print(len(cases))

# Inputs for the certificate differences found by random mutation (written with the cert- prefix).
def write_chain(name, leaf_der, ca_der=None):
    ca_block = block(ca_der) if ca_der else blocks[1]
    with open(os.path.join(out, name + '.pem'), 'w', newline='') as fh:
        fh.write(block(leaf_der) + ca_block + blocks[2])

def ca_patch(old, new):
    d = ders[1]
    assert d.count(old) == 1
    return d.replace(old, new)

write_chain('cert-leaf-ku-unusedbits-c', cert(with_exts(seq(KU_OID, tlv(0x01, b'\xff'), tlv(0x04, bytes.fromhex('03020781'))), aki)))
write_chain('cert-leaf-ku-unusedbits-n', cert(with_exts(seq(KU_OID, tlv(0x04, bytes.fromhex('03020781'))), aki)))
dh_spki = spki.replace(bytes.fromhex('2a8648ce3d0201'), bytes.fromhex('2a8648ce3e0201'))
assert dh_spki != spki
write_chain('cert-leaf-key-dh', cert([version, serial, alg, issuer, validity, subject, dh_spki, ext3(ku, aki)]))
write_chain('cert-issuer-bc-trueac-c', leaf, ca_patch(bytes.fromhex('30060101ff020100'), bytes.fromhex('30060101ac020100')))
ca_tbs, ca_alg, ca_sig = children(parse(ders[1])[1])
ca_fields = children(parse(ca_tbs)[1])
ca_fields[1] = tlv(0x02, b'\x82')
write_chain('cert-issuer-negserial', leaf, seq(seq(*ca_fields), ca_alg, ca_sig))

# Inputs added in the review of plan 12: algorithm parameters that only the canonical DER rule rejects, version
# rules of the extra fields, the 4096-byte limit on a loadable leaf and the two chain rules that no other input
# isolates.
def with_params(params):
    a = seq(oid('2a8648ce3d040302'), params)
    return seq(seq(version, serial, a, issuer, validity, subject, spki, ext3(ku, aki)), a, sig)
ext_oid = oid('2a03')
alg_cases = {
    'canon-alg-octets': tlv(0x04, b'\x00'),
    'canon-alg-octets-constructed': tlv(0x24, tlv(0x04, b'\x00')),
    'canon-alg-bits-constructed': tlv(0x23, tlv(0x03, b'\x00\x01')),
    'canon-alg-external-0': tlv(0x28, ext_oid + tlv(0xa0, tlv(0x05, b''))),
    'canon-alg-external-1': tlv(0x28, ext_oid + tlv(0x81, b'\x00')),
    'canon-alg-external-1-constructed': tlv(0x28, ext_oid + tlv(0xa1, tlv(0x04, b'\x00'))),
    'canon-alg-external-2': tlv(0x28, ext_oid + tlv(0x82, b'\x07\x80')),
    'canon-alg-external-2-unusedbits': tlv(0x28, ext_oid + tlv(0x82, b'\x07\x81')),
}
for name, params in alg_cases.items():
    write_chain(name, with_params(params))
v1 = [serial, alg, issuer, validity, subject, spki]
v2 = [tlv(0xa0, tlv(0x02, b'\x01'))] + v1
write_chain('canon-version-v1-ext', cert(v1 + [ext3(ku, aki)]))
write_chain('canon-version-v1-uid', cert(v1 + [tlv(0x81, b'\x00\x01')]))
write_chain('canon-version-v2-ext', cert(v2 + [ext3(ku, aki)]))
write_chain('canon-version-v2-uid', cert(v2 + [tlv(0x81, b'\x00\x01')]))

def padded_leaf(size):
    # A non-critical extension of an unknown OID with an OCTET STRING of zeros, grown until the leaf has the size.
    for n in range(size):
        d = cert(with_exts(ku, aki, seq(oid('2a030405'), tlv(0x04, bytes(n)))))
        if len(d) >= size:
            assert len(d) == size, len(d)
            return d
for size in (4096, 4097):
    write_chain('der-size-%d' % size, padded_leaf(size))

root_tbs, root_alg, root_sig = children(parse(ders[2])[1])
root_fields = children(parse(root_tbs)[1])
root_exts = children(parse(root_fields[-1])[1])[0]
no_bc = [e for e in children(parse(root_exts)[1]) if children(parse(e)[1])[0] != oid('551d13')]
assert len(no_bc) == len(children(parse(root_exts)[1])) - 1
root_not_ca = seq(seq(*root_fields[:-1], ext3(*no_bc)), root_alg, root_sig)
root_subject = root_fields[5]
with open(os.path.join(out, 'chain-root-not-ca.pem'), 'w', newline='') as fh:
    fh.write(block(leaf) + blocks[1] + block(root_not_ca))
with open(os.path.join(out, 'chain-leaf-from-root.pem'), 'w', newline='') as fh:
    leaf_from_root = cert([version, serial, alg, root_subject, validity, subject, spki, ext3(ku, aki)])
    fh.write(block(leaf_from_root) + blocks[2] + blocks[2])

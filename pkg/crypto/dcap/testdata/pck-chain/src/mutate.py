import base64, sys, os, random
src_dir = sys.argv[1]; out = sys.argv[2]; count = int(sys.argv[3]); seed = int(sys.argv[4])
rnd = random.Random(seed)
END = '-----END CERTIFICATE-----\n'

def read_chain(path):
    s = open(path).read()
    blocks = [b + END for b in s.split(END)[:-1]]
    return blocks, [base64.b64decode(b.replace('-----BEGIN CERTIFICATE-----\n', '').replace(END, '').replace('\n', '')) for b in blocks]

# Tree: (tagbytes, children list) for constructed, (tagbytes, bytes) for primitive.
def parse_one(b, i):
    t0 = b[i]; j = i + 1
    if t0 & 0x1f == 0x1f:
        while b[j] & 0x80: j += 1
        j += 1
    tag = b[i:j]
    l = b[j]; j += 1
    if l & 0x80:
        n = l & 0x7f; l = int.from_bytes(b[j:j + n], 'big'); j += n
    content = b[j:j + l]
    if t0 & 0x20:
        kids = []; k = 0
        while k < len(content):
            node, k = parse_one(content, k)
            kids.append(node)
        return [tag, kids], j + l
    return [tag, content], j + l

def L(n):
    if n < 128: return bytes([n])
    x = n.to_bytes((n.bit_length() + 7) // 8, 'big')
    return bytes([0x80 | len(x)]) + x

def ser(node):
    tag, c = node[0], node[1]
    if isinstance(c, list):
        body = b''.join(ser(k) for k in c)
    else:
        body = c
    if len(node) > 2 and node[2] == 'indef':
        return tag + b'\x80' + body + b'\x00\x00'
    if len(node) > 2 and node[2] == 'nonmin':
        return tag + bytes([0x82]) + len(body).to_bytes(2, 'big') + body
    return tag + L(len(body)) + body

def nodes(node, acc):
    acc.append(node)
    if isinstance(node[1], list):
        for k in node[1]: nodes(k, acc)
    return acc

def copy(node):
    c = node[1]
    return [node[0], [copy(k) for k in c] if isinstance(c, list) else bytes(c)] + node[2:]

TIMES = [b'20501231235959Z', b'20501231235959.5Z', b'20501231235959.50Z', b'205012312359Z', b'20501231235959+0100',
         b'271222083230+0100', b'2712220832Z', b'20501231235959,25Z', b'2050123123Z']

def mutate(root):
    all_nodes = nodes(root, [])
    n = rnd.choice(all_nodes[1:])
    m = rnd.randrange(12)
    if m == 0 and not isinstance(n[1], list) and n[1]:
        b = bytearray(n[1]); b[rnd.randrange(len(b))] = rnd.randrange(256); n[1] = bytes(b)
    elif m == 1 and isinstance(n[1], list) and len(n[1]) > 1:
        i = rnd.randrange(len(n[1]) - 1); n[1][i], n[1][i + 1] = n[1][i + 1], n[1][i]
    elif m == 2 and isinstance(n[1], list) and n[1]:
        n[1].insert(rnd.randrange(len(n[1]) + 1), copy(rnd.choice(n[1])))
    elif m == 3 and isinstance(n[1], list) and n[1]:
        del n[1][rnd.randrange(len(n[1]))]
    elif m == 4:
        n.append('nonmin')
    elif m == 5 and isinstance(n[1], list):
        n.append('indef')
    elif m == 6:
        n[0] = bytes([n[0][0] ^ rnd.choice([0x20, 0x80, 0x40, 0x01, 0x02])]) + n[0][1:]
    elif m == 7 and n[0][0] == 0x01:
        n[1] = bytes([rnd.choice([0x00, 0x01, 0xff, 0x80])])
    elif m == 8 and n[0][0] in (0x17, 0x18):
        t = rnd.choice(TIMES); n[0] = bytes([0x18 if t.startswith(b'2050') else 0x17]); n[1] = t
    elif m == 9 and n[0][0] == 0x02:
        n[1] = rnd.choice([b'\x00' + n[1], b'\xff' + n[1], b'\x80', b'\x00', b'\x01', b'\x02', b'\x00\x80'])
    elif m == 10 and n[0][0] == 0x03 and n[1]:
        n[1] = bytes([rnd.randrange(8)]) + n[1][1:]
    elif m == 11 and isinstance(n[1], list):
        n[1].append([bytes([rnd.choice([0x05, 0x81, 0x82, 0xa3, 0xa0, 0x01])]), b'' if rnd.random() < 0.5 else b'\x00'])
    return root

def block(x):
    b = base64.b64encode(x).decode()
    return '-----BEGIN CERTIFICATE-----\n' + '\n'.join(b[i:i + 64] for i in range(0, len(b), 64)) + '\n' + END

srcs = sorted(f for f in os.listdir(src_dir) if f.startswith('canon-') or f == 'ok.pem')
written = set()
for k in range(count):
    blocks, ders = read_chain(os.path.join(src_dir, rnd.choice(srcs)))
    which = 0 if rnd.random() < 0.8 else 1
    root, _ = parse_one(ders[which], 0)
    for _ in range(rnd.choice([1, 1, 1, 2, 3])):
        root = mutate(root)
    d = ser(root)
    if d in written or len(d) > 4096: continue
    written.add(d)
    chain = list(blocks); chain[which] = block(d)
    with open(os.path.join(out, 'm%05d.pem' % k), 'w', newline='') as fh:
        fh.write(''.join(chain))
print(len(written))

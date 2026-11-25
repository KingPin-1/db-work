// Generates unit-test vectors from the 2.0.1 Node source, so the Go packages match it value for value.
// It imports the reference repo read-only and writes only into this repo's testdata directories.
// Usage: node scripts/node-vectors.mjs
import { writeFileSync, mkdirSync } from 'node:fs';
import { createHash } from 'node:crypto';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const REF = '/home/athar/Projects/db-work';
const out = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const { parseEnv, validateConfig } = await import(`${REF}/src/config.js`);
const { parseInput, decodeText, pageOptions } = await import(`${REF}/src/input.js`);
const { safeText, humanValue, canonicalRow } = await import(`${REF}/src/output.js`);
const { sampleFields, samplePreview } = await import(`${REF}/src/sampling.js`);
const { guardMongo, mongoRequest } = await import(`${REF}/src/mongo-guard.js`);
const { BSON } = await import(`${REF}/node_modules/mongodb/lib/index.js`);
const pgTypes = (await import(`${REF}/node_modules/pg-types/index.js`)).default;
const pgUtils = (await import(`${REF}/node_modules/pg/lib/utils.js`)).default;

function save(rel, data) {
  const file = path.join(out, rel);
  mkdirSync(path.dirname(file), { recursive: true });
  writeFileSync(file, JSON.stringify(data, null, 1) + '\n');
  console.log('wrote', rel, Array.isArray(data) ? data.length : Object.keys(data).length);
}
function attempt(fn) {
  try { return { ok: fn() }; } catch (e) { return { error: e.code ?? e.name, message: e.message }; }
}

// --- jsv: numbers, strings, key order, unsafe integers
const numbers = [0, -0, 1, -1, 0.1, 1.5, 1e20, 1e21, 123456789012345680000, 1.5e-7, 1e-6, 1e-7, 5e-324, 1.7976931348623157e308,
  2 ** 53, 2 ** 53 + 2, -(2 ** 31), 2 ** 31, 4294967295, 0.000001, 123.456, 1 / 3, 2 / 3, 100, 1e100, 12345.678, NaN, Infinity, -Infinity];
const numberVectors = numbers.map(n => ({ bits: Buffer.from(new Float64Array([n]).buffer).toString('hex'), string: String(n), json: JSON.stringify(n), fixed1: Number.isFinite(n) ? n.toFixed(1) : null, isInteger: Number.isInteger(n) }));
const strings = ['plain', 'quote " backslash \\ slash /', 'ctrl \u0000\u0001\u0008\u0009\u000a\u000b\u000c\u000d\u001b\u001f\u007f', 'unicode é 😀 \u2028 \u2029 \ufeff', '<script>&</script>', ''];
const stringVectors = strings.map(s => ({ value: s, json: JSON.stringify(s) }));
const keyOrderInputs = ['{"b":1,"a":2,"2":3,"10":4,"1":5,"-1":6,"01":7,"4294967294":8,"4294967295":9,"1.5":10}', '{"a":1,"b":2,"a":3}', '{"__proto__":1,"x":2}', '{"9007199254740993":1,"3":2}'];
const keyOrderVectors = keyOrderInputs.map(text => ({ text, keys: Object.keys(JSON.parse(text)), stringify: JSON.stringify(JSON.parse(text)) }));
const parseTexts = ['{"a":1}', '[1,2.5,-0,1e3]', '{"n":9007199254740991}', '{"n":9007199254740992}', '{"n":-9007199254740993}', '{"n":1e21}', '{"n":1.5e300}', '{"n":1e400}', '{"n":-1e400}',
  '{"s":"9007199254740993"}', '{"s":"a\\"9007199254740993"}', '{"n":1.0}', '{"n":123456789.5}', '{"n":0.1e1}', '{,}', '{"a":1,}', '', 'null', '"x"', '[01]', '{"a":tru}', '{"a":"\\ud800"}',
  ' \t\n\r{"a":[]}\n', '{"a":"\u0001"}', '{"x":"\\u00e9\\n"}', '1 2', '{"a":1}garbage', '{"a":-}', '{"big":12345678901234567890.5}'];
const parseVectors = parseTexts.map(text => {
  const r = attempt(() => parseInput(text, false));
  return { text, ...(r.ok !== undefined || 'ok' in r ? { ok: JSON.stringify(r.ok) } : r) };
});
save('internal/jsv/testdata/vectors.json', { numbers: numberVectors, strings: stringVectors, keyOrder: keyOrderVectors, parse: parseVectors });

// --- config: .env, config validation, ports, decoding, paging
const envTexts = ['A=1', 'export A=1', 'export  A = 1 ', 'A="quoted value"', "A='single'", 'A="unclosed', 'A="', "A='x\"", 'A="a"b"', '# c\n\nA=1\n  # indented comment\nB=2',
  'A=1 # not a comment', 'A=$HOME', 'A=1\rB=2', 'A=1\r\nB=2\r\n', 'A=1\nA=2', '\ufeffA=1', ' A=1', 'A =', 'A=', '1A=x', 'A-B=1', 'export=1', 'export  =2', 'export\tX', 'exportX=1',
  'A=\u00a0x\u00a0', '\u2028A=1', 'A=1\u2028', 'A=x\u2029y', 'A = "  spaced  "', 'A=""', "A=''", 'A=é😀', 'A=1\n\n\n', 'A\t=\t1', 'A=a=b', 'export export=1', 'export A', '=1'];
const envVectors = envTexts.map(text => { const r = attempt(() => parseEnv(text)); return { text, ...(r.ok ? { ok: Object.entries(r.ok) } : r) }; });
const configTexts = [
  '{"version":1,"connections":{},"targets":{}}',
  '{"version":1,"connections":{"m":{"engine":"mongo","uri_env":"M"}},"targets":{"t":{"connection":"m","database":"d","environment":"preprod","shared_with":[]}}}',
  '{"version":1,"connections":{"p":{"engine":"postgres","host":"h","port":5432,"user_env":"U","password_env":"P","ssl":true}},"targets":{}}',
  '{"version":1,"connections":{"p":{"engine":"postgres","host":"h","port":5432.5,"user_env":"U","password_env":"P"}},"targets":{}}',
  '{"version":1,"connections":{"p":{"engine":"postgres","host":"h","port":0,"user_env":"U","password_env":"P"}},"targets":{}}',
  '{"version":1,"connections":{"p":{"engine":"postgres","host":"","user_env":"U","password_env":"P"}},"targets":{}}',
  '{"version":1,"connections":{"p":{"engine":"postgres","host":"h/x","user_env":"U","password_env":"P"}},"targets":{}}',
  '{"version":1,"connections":{"p":{"engine":"postgres","host":"h","user_env":"U"}},"targets":{}}',
  '{"version":1,"connections":{"p":{"engine":"postgres","uri_env":"U","host":"h"}},"targets":{}}',
  '{"version":1,"connections":{"p":{"engine":"postgres","uri_env":"U","ssl":"yes"}},"targets":{}}',
  '{"version":1,"connections":{"p":{"engine":"postgres","uri_env":"1U"}},"targets":{}}',
  '{"version":1,"connections":{"":{"engine":"mongo","uri_env":"M"}},"targets":{}}',
  '{"version":1,"connections":{"m":{"engine":"mongo"}},"targets":{}}',
  '{"version":1,"connections":{"m":{"engine":"mongo","uri_env":"M"}},"targets":{"t":{"connection":"m","database":"","environment":"local","shared_with":[]}}}',
  '{"version":1,"connections":{"m":{"engine":"mongo","uri_env":"M"}},"targets":{"t":{"connection":"m","database":"a\\u0000b","environment":"local","shared_with":[]}}}',
  '{"version":1,"connections":{"m":{"engine":"mongo","uri_env":"M"}},"targets":{"t":{"connection":"m","database":"d","environment":"local","shared_with":[1]}}}',
  '{"version":1,"connections":{"m":{"engine":"mongo","uri_env":"M"}},"targets":{"t":{"connection":"m","database":"d","environment":"local","shared_with":[],"notes":5}}}',
  '{"version":1,"connections":{"m":{"engine":"mongo","uri_env":"M"}},"targets":{"":{"connection":"m","database":"d","environment":"local","shared_with":[]}}}',
  '{"version":1,"connections":{"m":{"engine":"mongo","uri_env":"M"}},"targets":{"t":{"connection":"toString","database":"d","environment":"local","shared_with":[]}}}',
  '{"version":"1","connections":{},"targets":{}}', '{"version":1,"connections":[],"targets":{}}', '[]', 'null', '{"version":1,"connections":{},"targets":{},"x":1}',
  '{"version":1,"connections":{"m":[]},"targets":{}}', '{"version":1,"connections":{"m":{"engine":"mongo","uri_env":"M"}},"targets":{"t":null}}',
];
const configVectors = configTexts.map(text => { const r = attempt(() => validateConfig(JSON.parse(text))); return { text, ...(r.ok ? { ok: true } : r) }; });
const homes = ['/home/athar/.db-work', '/tmp/x', 'C:\\Users\\a\\.db-work', '/tmp/é', '/'];
const portVectors = homes.map(home => { const hex = createHash('sha256').update(home).digest('hex'); return { home, instance: hex, port: 18000 + (parseInt(hex.slice(0, 4), 16) % 12000) }; });
const decodeInputs = ['68690a', 'efbbbf6869', 'fffe680069000a00', 'feff00680069', 'fffe3dd800de', 'fffe00d8', 'fffe6800ff', 'e282', 'e28261', 'c0af', 'eda080', 'f4908080', 'ff', 'f09f9880', 'efbbbfefbbbf41', '41e2'];
const decodeVectors = decodeInputs.map(hex => ({ hex, text: decodeText(Buffer.from(hex, 'hex')).replace(/^\uFEFF/, '') }));
const pageInputs = [{}, { pagesize: 200 }, { pagesize: 201 }, { pagesize: 0 }, { pagesize: 1.5 }, { page_no: 51, pagesize: 200 }, { page_no: 52, pagesize: 200 }, { page_no: 0 }, { pagesize: '5' }, { pagesize: null }, { pagesize: true }, { page_no: 501 }, { page_no: 502 }];
const pageVectors = pageInputs.map(input => { const r = attempt(() => pageOptions(input)); return { input, ...(r.ok ? { ok: r.ok } : r) }; });
save('internal/config/testdata/vectors.json', { env: envVectors, config: configVectors, ports: portVectors, decode: decodeVectors, paging: pageVectors });

// --- ejson: request decoding (EJSON text -> BSON bytes as js-bson sends it)
const { EJSON } = BSON;
const ejsonInputs = [
  '{"a":1}', '{"a":1.0}', '{"a":1.5}', '{"a":-0}', '{"a":-0.0}', '{"a":3000000000}', '{"a":-2147483648}', '{"a":2147483648}', '{"a":1e3}', '{"a":25e-1}', '{"a":9007199254740991}',
  '{"a":"s","b":true,"c":null,"d":[1,"x",[2]],"e":{"f":{}}}', '{"b":1,"2":2,"a":{"10":1,"z":2,"1":3}}', '{"a":1,"a":2}',
  '{"a":{"$numberInt":"42"}}', '{"a":{"$numberInt":"4.9"}}', '{"a":{"$numberInt":"abc"}}', '{"a":{"$numberInt":" 7 "}}', '{"a":{"$numberInt":"0x1F"}}', '{"a":{"$numberInt":"4294967297"}}', '{"a":{"$numberInt":""}}', '{"a":{"$numberInt":"1e3"}}', '{"a":{"$numberInt":"-0"}}', '{"a":{"$numberInt":"Infinity"}}',
  '{"a":{"$numberDouble":"1.5"}}', '{"a":{"$numberDouble":"2"}}', '{"a":{"$numberDouble":"1.5abc"}}', '{"a":{"$numberDouble":"abc"}}', '{"a":{"$numberDouble":"-Infinity"}}', '{"a":{"$numberDouble":"NaN"}}', '{"a":{"$numberDouble":" .5e1x"}}', '{"a":{"$numberDouble":"-0"}}', '{"a":{"$numberDouble":"0x10"}}', '{"a":{"$numberDouble":"1e400"}}',
  '{"a":{"$numberLong":"9223372036854775807"}}', '{"a":{"$numberLong":"-9223372036854775808"}}', '{"a":{"$numberLong":"9223372036854775808"}}', '{"a":{"$numberLong":"5"}}', '{"a":{"$numberLong":"+5"}}', '{"a":{"$numberLong":"0005"}}', '{"a":{"$numberLong":"5.0"}}', '{"a":{"$numberLong":"x"}}', '{"a":{"$numberLong":"123456789012345678901"}}', '{"a":{"$numberLong":5}}',
  '{"a":{"$numberDecimal":"1.50"}}', '{"a":{"$numberDecimal":"-0"}}', '{"a":{"$numberDecimal":"NaN"}}', '{"a":{"$numberDecimal":"Infinity"}}', '{"a":{"$numberDecimal":"1E+6144"}}', '{"a":{"$numberDecimal":"x"}}', '{"a":{"$numberDecimal":"1.2345678901234567890123456789012345"}}', '{"a":{"$numberDecimal":"0.000001"}}',
  '{"a":{"$oid":"0123456789abcdef01234567"}}', '{"a":{"$oid":"0123456789ABCDEF01234567"}}', '{"a":{"$oid":"xyz"}}', '{"a":{"$oid":5}}', '{"a":{"$oid":"0123456789abcdef01234567","x":1}}',
  '{"a":{"$date":"2026-01-02T03:04:05.678Z"}}', '{"a":{"$date":"2026-01-02"}}', '{"a":{"$date":"2026-01"}}', '{"a":{"$date":"2026"}}', '{"a":{"$date":"2026-01-02T03:04:05+05:30"}}', '{"a":{"$date":"2026-01-02T03:04Z"}}', '{"a":{"$date":"+002026-01-02T00:00:00Z"}}', '{"a":{"$date":"-000001-01-01T00:00:00Z"}}', '{"a":{"$date":"2026-01-02T03:04:05.1Z"}}', '{"a":{"$date":"2026-01-02T03:04:05.123456Z"}}', '{"a":{"$date":"2026-13-02"}}', '{"a":{"$date":"2026-02-30"}}', '{"a":{"$date":"garbage"}}', '{"a":{"$date":""}}', '{"a":{"$date":"2026-01-02T24:00:00Z"}}', '{"a":{"$date":"2026-01-02 03:04:05Z"}}', '{"a":{"$date":"2026-01-02t03:04:05z"}}',
  '{"a":{"$date":{"$numberLong":"1700000000000"}}}', '{"a":{"$date":{"$numberLong":"-1"}}}', '{"a":{"$date":5}}', '{"a":{"$date":null}}', '{"a":{"$date":"275760-09-13T00:00:00Z"}}', '{"a":{"$date":"+275760-09-13T00:00:00.001Z"}}',
  '{"a":{"$binary":{"base64":"AQID","subType":"00"}}}', '{"a":{"$binary":{"base64":"AQID","subType":"80"}}}', '{"a":{"$binary":{"base64":"AQID","subType":"0x4"}}}', '{"a":{"$binary":{"base64":"oO68mZwLTvi7bWu5vTgKEQ==","subType":"04"}}}', '{"a":{"$binary":{"base64":"AQID","subType":"04"}}}', '{"a":{"$binary":{"base64":"A Q-I_D","subType":"0"}}}', '{"a":{"$binary":{"base64":"AQID"}}}', '{"a":{"$binary":"AQID","$type":"00"}}', '{"a":{"$binary":{"base64":"AQ","subType":"02"}}}',
  '{"a":{"$uuid":"a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11"}}', '{"a":{"$uuid":"a0eebc999c0b4ef8bb6d6bb9bd380a11"}}', '{"a":{"$uuid":"nope"}}',
  '{"a":{"$regularExpression":{"pattern":"a/b","options":"mi"}}}', '{"a":{"$regularExpression":{"pattern":"x","options":"g"}}}', '{"a":{"$regex":"x","$options":"si"}}', '{"a":{"$regex":"x"}}', '{"a":{"$options":"i","$regex":"x"}}', '{"a":{"$regex":"x","$options":"i","$ne":"y"}}', '{"a":{"$regex":5}}', '{"a":{"$regex":{"$regularExpression":{"pattern":"p","options":""}},"$options":"i"}}',
  '{"a":{"$timestamp":{"t":1700000000,"i":3}}}', '{"a":{"$timestamp":{"t":4294967295,"i":4294967295}}}', '{"a":{"$timestamp":{"t":-1,"i":0}}}', '{"a":{"$timestamp":{"t":1.5,"i":0}}}', '{"a":{"$timestamp":{"t":"1","i":0}}}', '{"a":{"$timestamp":{"t":4294967296,"i":0}}}',
  '{"a":{"$minKey":1}}', '{"a":{"$maxKey":1}}', '{"a":{"$minKey":null}}', '{"a":{"$symbol":"s"}}', '{"a":{"$undefined":true}}', '{"a":{"$undefined":false}}',
  '{"a":{"$id":1,"$ref":"c","x":2}}', '{"a":{"$ref":"c","$id":{"$oid":"0123456789abcdef01234567"},"$db":"d"}}', '{"a":{"$ref":"c","$id":1,"$db":5}}', '{"a":{"$ref":"c","$id":1,"$other":1}}', '{"a":{"$ref":5,"$id":1}}', '{"a":{"$dbPointer":{"$ref":"c","$id":{"$oid":"0123456789abcdef01234567"}}}}',
  '{"a":{"$foo":1}}', '{"a":{"$numberInt":null,"$numberLong":"7"}}', '{"a":{"x":1,"$numberInt":"3"}}', '{"$numberInt":"1"}', '{"a":{"$code":"f"}}', '{"a":{"$code":"f","$scope":{"x":1}}}', '{"a\\u0000b":1}',
  '{"filter":{"_id":{"$in":[{"$oid":"0123456789abcdef01234567"},1]}},"sort":{"b":1,"2":-1}}', '{"__proto__":{"a":1}}', '[1,{"$numberLong":"2"}]', '"x"', '5',
];
const ejsonVectors = ejsonInputs.map(text => {
  const r = attempt(() => parseInput(text, true));
  if (!('ok' in r)) return { text, ...r };
  let codeFound = false;
  try { guardMongo(r.ok); } catch { codeFound = true; }
  const value = r.ok;
  const isDoc = value !== null && typeof value === 'object' && !Array.isArray(value) && !value._bsontype;
  const wrapped = isDoc ? value : { v: value };
  const ser = attempt(() => Buffer.from(BSON.serialize(wrapped)).toString('hex'));
  return { text, wrapped: !isDoc, ...(ser.ok ? { bson: ser.ok } : { serializeError: ser.message }), guardRejects: codeFound };
});
save('internal/ejson/testdata/input.json', ejsonVectors);

// --- ejson: canonical output for server documents, as the driver hands them over
const { Int32, Double, Long, Decimal128, ObjectId, Binary, UUID, Timestamp, MinKey, MaxKey, Code, DBRef, BSONSymbol, BSONRegExp } = BSON;
const docs = {
  numbers: { i: new Int32(1), d: new Double(5), dh: new Double(1.5), dn: new Double(-0), nan: new Double(NaN), inf: new Double(Infinity), ninf: new Double(-Infinity), big: new Double(1e21), b20: new Double(1e20), b4: new Double(4e9), b19: new Double(1e19), tiny: new Double(5e-324), small: new Double(1.5e-7), frac: new Double(1 / 3),
    l: Long.fromString('5'), lmax: Long.fromString('9223372036854775807'), lneg: Long.fromString('-9007199254740993'), lsafe: Long.fromString('9007199254740991'), l32: Long.fromString('3000000000'), dec: Decimal128.fromString('-1.50E+3'), decnan: Decimal128.fromString('NaN'), decz: Decimal128.fromString('-0.000') },
  scalars: { s: 'héllo 😀 \u0000 \u2028', e: '', t: true, f: false, n: null, date: new Date(1700000000123), dneg: new Date(-62135596800000), dfar: new Date(8.64e15), dzero: new Date(0), oid: new ObjectId('0123456789abcdef01234567') },
  binary: { b0: new Binary(Buffer.from([1, 2, 3]), 0), b4: new Binary(Buffer.from('a0eebc999c0b4ef8bb6d6bb9bd380a11', 'hex'), 4), b4short: new Binary(Buffer.from([1, 2]), 4), b3: new Binary(Buffer.from([1]), 3), b2: new Binary(Buffer.from([7, 8]), 2), b80: new Binary(Buffer.from([]), 0x80), bff: new Binary(Buffer.from([9]), 0xff) },
  special: { ts: new Timestamp({ t: 4294967295, i: 1 }), min: new MinKey(), max: new MaxKey(), code: new Code('f()'), codews: new Code('g()', { x: new Int32(1), y: 'z' }), sym: new BSONSymbol('sym'), ref: new DBRef('c', new ObjectId('0123456789abcdef01234567'), 'db', { extra: new Int32(1) }), refnodb: new DBRef('c', new Int32(5)) },
  nesting: { a: [new Int32(1), [new Int32(2), { b: new Double(2) }], {}], o: { p: { q: [] } }, '2': new Int32(2), b: new Int32(1), '10': 'ten', 'k.dot': 1, '$dollar': 2 },
  refLike: { r1: { $ref: 'c', $id: new Int32(1) }, r2: { $id: new Int32(1), $ref: 'c', other: 'x' }, r3: { $ref: 'c', $id: new Int32(1), $bad: 1 }, r4: { $ref: 5, $id: 1 }, r5: { $id: null, $ref: 'c' }, r6: { $ref: 'c', $id: 1, $db: 7 } },
  regex: { r: new BSONRegExp('a/b', 'i'), rs: new BSONRegExp('x', 'imsx'), rn: new BSONRegExp('line\nbreak', ''), re: new BSONRegExp('', '') },
};
const outputVectors = Object.entries(docs).map(([name, doc]) => {
  const bytes = Buffer.from(BSON.serialize(doc));
  const plain = attempt(() => JSON.stringify(canonicalRow(BSON.deserialize(bytes, { promoteLongs: false, promoteValues: false }))));
  const promoted = attempt(() => JSON.stringify(canonicalRow(BSON.deserialize(bytes))));
  return { name, bson: bytes.toString('hex'), ...(plain.ok ? { plain: plain.ok } : { plainError: plain.message }), ...(promoted.ok ? { promoted: promoted.ok } : { promotedError: promoted.message }) };
});
// Undefined (0x06) and DBPointer (0x0C) cannot be built with js-bson's serializer, so their bytes are written by hand.
function rawDoc(type, name, payload) {
  const body = Buffer.concat([Buffer.from([type]), Buffer.from(name + '\0'), payload, Buffer.from([0])]);
  const len = Buffer.alloc(4); len.writeInt32LE(body.length + 4);
  return Buffer.concat([len, body]);
}
const ns = Buffer.from('db.coll\0'); const nsLen = Buffer.alloc(4); nsLen.writeInt32LE(ns.length);
for (const [name, bytes] of [['undefined', rawDoc(0x06, 'u', Buffer.alloc(0))], ['dbpointer', rawDoc(0x0c, 'p', Buffer.concat([nsLen, ns, Buffer.from('0123456789abcdef01234567', 'hex')]))]]) {
  outputVectors.push({ name, bson: bytes.toString('hex'), plain: JSON.stringify(canonicalRow(BSON.deserialize(bytes, { promoteLongs: false, promoteValues: false }))), promoted: JSON.stringify(canonicalRow(BSON.deserialize(bytes))) });
}
save('internal/ejson/testdata/output.json', outputVectors);

// --- ejson: inspect sampling over documents read without promotion
const sampleDocs = [
  { _id: new ObjectId('0123456789abcdef01234567'), s: 'x'.repeat(2049), s2: '😀'.repeat(1025), s3: '😀'.repeat(1024), n: new Int32(1), d: new Double(1), l: Long.fromString('1'), nul: null, arr: [1, 2, 3, 4], nested: { a: { b: { c: { d: { e: { f: 1 } } } } } }, bin: new Binary(Buffer.alloc(2049), 0), bin4: new Binary(Buffer.alloc(16), 4), date: new Date(0), t: true, dec: Decimal128.fromString('1'), code: new Code('x'), ts: new Timestamp({ t: 1, i: 1 }), min: new MinKey(), sym: new BSONSymbol('q'), ref: new DBRef('c', new Int32(1)) },
  { _id: new Int32(2), n: 'text', nul: new Int32(3), arr: [], nested: [{ x: 1 }, { y: [[[[[1]]]]] }], extra: { '2': 1, b: 2 } },
  {},
];
const wide = {}; for (let i = 0; i < 520; i++) wide['f' + i] = i;
const sampleSets = { mixed: sampleDocs, wide: [wide], deep: [{ a: [[[[[[1]]]]]] }], one: [sampleDocs[1]] };
const samplingVectors = Object.entries(sampleSets).map(([name, list]) => {
  const bytes = list.map(doc => Buffer.from(BSON.serialize(doc)).toString('hex'));
  const read = bytes.map(hex => BSON.deserialize(Buffer.from(hex, 'hex'), { promoteLongs: false, promoteValues: false }));
  return { name, bson: bytes, fields: JSON.stringify(canonicalRow(sampleFields(read))), previews: JSON.stringify(canonicalRow(read.map(doc => samplePreview(doc)))) };
});
save('internal/ejson/testdata/sampling.json', samplingVectors);

// --- mongo guard and request validation
const requestTexts = ['{"filter":{"a":1},"sort":{"a":-1,"b":{"$meta":"textScore"}},"pagesize":5,"page_no":3}', '{"sort":{"a":"1"}}', '{"sort":{"a":{"$numberLong":"-1"}}}', '{"sort":{"a":1.0}}', '{"sort":{"a":true}}', '{"sort":{"a":{"$meta":"textScore","x":1}}}',
  '{"pagesize":{"$numberInt":"5"}}', '{"pagesize":{"$numberDouble":"5.5"}}', '{"pagesize":"7"}', '{"page_no":{"$numberLong":"2"}}', '{"projection":null}', '{"filter":null}', '{"sort":null}'];
const requestVectors = requestTexts.map(text => { const r = attempt(() => { const v = mongoRequest(parseInput(text, true), false); return { pagesize: v.pagesize, page_no: v.page_no, offset: v.offset, sort: v.sort === undefined ? null : EJSON.stringify(v.sort, { relaxed: false }) }; }); return { text, ...r }; });
save('internal/mongo/testdata/requests.json', requestVectors);

// --- pg: result text parsing (with 2.0.1's text overrides) and parameter text
const TEXT_OIDS = new Set([20, 1700, 1082, 1083, 1114, 1184, 1186, 1266, 114, 3802, 1016, 1231, 1182, 1183, 1115, 1185, 1187, 1270, 199, 3807]);
const parse = (oid, text) => (TEXT_OIDS.has(oid) ? String : pgTypes.getTypeParser(oid, 'text'))(text);
const typeCases = [[21, '12'], [21, '-32768'], [23, '2147483647'], [26, '4294967295'], [700, '0.1'], [700, 'NaN'], [700, '-Infinity'], [701, '1.5e-07'], [701, '-0'], [701, '1e+300'], [701, 'Infinity'], [701, '3.141592653589793'],
  [16, 't'], [16, 'f'], [17, '\\x0001ff'], [17, '\\x'], [17, 'abc\\\\def\\001'], [600, '(1.5,-2)'], [600, 'x'], [718, '<(1,2),3>'], [718, '<(0,0),1.5>'], [651, '{10.0.0.0/8,NULL}'],
  [1000, '{t,f,NULL}'], [1000, '{}'], [1001, '{"\\\\x01ff",NULL}'], [1005, '{1,NULL,-3}'], [1007, '{{1,2},{3,NULL}}'], [1007, '[0:1]={5,6}'], [1028, '{1}'], [1017, '{"(1,2)",NULL}'], [1021, '{0.1,NaN}'], [1022, '{1e+300,-Infinity,-0}'],
  [1014, '{"ab","c "}'], [1015, '{a,"b c"}'], [1008, '{x}'], [1009, '{"a\\"b","c\\\\d",NULL,"NULL","",x}'], [1009, '{"{}",","}'], [1009, '{"a,b",c}'], [1040, '{08:00:2b:01:02:03}'], [1041, '{10.0.0.1}'], [3907, '{"[1,2)",empty}'], [2951, '{a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11}'], [791, '{$1.25}'],
  [20, '9007199254740993'], [1700, '1.50'], [1082, '2026-01-02'], [1114, '2026-01-02 03:04:05'], [1184, 'infinity'], [1186, '1 day'], [114, '{"a":1}'], [3802, '{"b": 2}'], [1016, '{1,NULL}'], [199, '{"{}"}'],
  [25, 'text'], [1043, 'v'], [2950, 'a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11'], [869, '10.0.0.1'], [790, '$1.00'], [1560, '1010'], [19, 'name'], [18, 'r'], [2205, 'public.x'], [3904, '[1,5)'], [16437, 'enumval'], [1009, '{"\\u00e9"}'], [1009, '{ a , b }'], [1009, '{"a" , "b"}']];
const typeVectors = typeCases.map(([oid, text]) => ({ oid, text, json: JSON.stringify(parse(oid, text)) }));
const paramTexts = ['[null,true,false,0,-0,1.5,1e-7,5e-324,0.1,"s","",[],[1,[2,null],"a\\"b\\\\c",true,{"k":1}],{"b":1,"2":"x","1":{"z":-0}},{"a":[1e-7,null]},123456789012]', '[[[]]]', '[[null]]', '[{"x":"\\u0000"}]', '["\\u2028"]'];
const paramVectors = paramTexts.map(text => ({ text, values: JSON.parse(text).map(v => { const p = pgUtils.prepareValue(v); return p === null ? null : String(p); }) }));
save('internal/pg/testdata/types.json', { types: typeVectors, params: paramVectors });

// --- cli: human output helpers
const humanInputs = ['plain', 'ctrl \u0000 \u0007 \u0009 \u000a \u000b \u001b[31m \u007f \u0080 \u009f \u00a0', '\u2028'];
const humanValues = [[{ a: 1, d: { $date: { $numberLong: '1700000000123' } }, e: { $date: { $numberLong: '8640000000000001' } }, f: { $date: { $numberLong: 'x' } }, g: { $date: { $numberLong: '1' }, x: 1 } }], [['a', 'b\u0001']], ['x'.repeat(12001)], [], [null]];
save('internal/cli/testdata/human.json', { safeText: humanInputs.map(v => ({ value: v, text: safeText(v) })), humanValue: humanValues.map(v => ({ value: v, text: humanValue(v) })) });

#!/usr/bin/env bash
# Starts throwaway postgres:16 and mongo:8.0 containers bound to 127.0.0.1, fills them with the
# test data, runs the given command with FIXTURE_* variables set, and removes the containers on exit.
# Usage: scripts/fixtures.sh COMMAND [ARGS...]
set -euo pipefail
pg_image=${PG_IMAGE:-postgres:16}
mongo_image=${MONGO_IMAGE:-mongo:8.0.10}
[[ $# -gt 0 ]] || { echo "Usage: $0 COMMAND [ARGS...]" >&2; exit 2; }
pg= mongo=
cleanup() {
  for id in "$pg" "$mongo"; do
    if [[ -n $id ]]; then docker rm -fv "$id" >/dev/null 2>&1 || true; fi
  done
}
trap cleanup EXIT INT TERM
pg=$(docker run -d --rm --label db-work-fixture=1 -p 127.0.0.1::5432 -e POSTGRES_PASSWORD=fixture "$pg_image")
mongo=$(docker run -d --rm --label db-work-fixture=1 -p 127.0.0.1::27017 \
  -e MONGO_INITDB_ROOT_USERNAME=root -e MONGO_INITDB_ROOT_PASSWORD=fixture "$mongo_image")

# Both images run a temporary server during first-start setup, so wait for the setup-complete log line too.
for _ in $(seq 1 120); do
  if docker logs "$pg" 2>&1 | grep -q 'PostgreSQL init process complete' &&
    docker exec "$pg" pg_isready -q -h 127.0.0.1 -U postgres; then break; fi
  sleep 1
done
for _ in $(seq 1 120); do
  if docker logs "$mongo" 2>&1 | grep -q 'MongoDB init process complete' &&
    docker exec "$mongo" mongosh --quiet -u root -p fixture --eval 'db.runCommand({ping:1}).ok' >/dev/null 2>&1; then break; fi
  sleep 1
done

docker exec -i "$pg" psql -q -v ON_ERROR_STOP=1 -U postgres >/dev/null <<'SQL'
CREATE TABLE events(id int PRIMARY KEY, message text);
INSERT INTO events VALUES (1, 'fixture log'), (2, 'second');
CREATE INDEX events_message ON events(message);
CREATE TABLE event_notes(id int PRIMARY KEY, event_id int REFERENCES events(id), note text DEFAULT 'none');
CREATE TABLE restricted(id int);
CREATE TABLE paging(id int PRIMARY KEY, title text);
INSERT INTO paging SELECT g, 'row ' || g FROM generate_series(1, 500) g;
CREATE TABLE locked(id int);
CREATE TABLE big(id int PRIMARY KEY, body text);
INSERT INTO big SELECT g, repeat('x', 300000) FROM generate_series(1, 5) g;
INSERT INTO big VALUES (100, repeat('y', 1100000));
CREATE TABLE "MixedCase"("Id" int, "Title" text);
INSERT INTO "MixedCase" VALUES (1, 'mixed');
CREATE TYPE mood AS ENUM ('sad', 'ok');
CREATE TABLE types(
  id int PRIMARY KEY,
  c_int2 int2, c_int4 int4, c_int8 int8, c_oid oid, c_numeric numeric, c_float4 float4, c_float8 float8,
  c_bool bool, c_text text, c_varchar varchar(20), c_char char(5), c_name name, c_uuid uuid, c_bytea bytea,
  c_json json, c_jsonb jsonb, c_date date, c_time time, c_timetz timetz, c_ts timestamp, c_tstz timestamptz,
  c_interval interval, c_point point, c_circle circle, c_inet inet, c_cidr cidr, c_macaddr macaddr,
  c_money money, c_bit bit(4), c_mood mood, c_range int4range,
  a_int2 int2[], a_int4 int4[], a_int8 int8[], a_oid oid[], a_numeric numeric[], a_float4 float4[], a_float8 float8[],
  a_bool bool[], a_text text[], a_varchar varchar[], a_char char(2)[], a_uuid uuid[], a_bytea bytea[],
  a_json json[], a_jsonb jsonb[], a_date date[], a_time time[], a_timetz timetz[], a_ts timestamp[], a_tstz timestamptz[],
  a_interval interval[], a_point point[], a_inet inet[], a_cidr cidr[], a_macaddr macaddr[], a_money money[],
  a_numrange numrange[], a_int4_2d int4[][], a_int4_dims int4[]
);
INSERT INTO types VALUES (
  1, 12, 123456, 9007199254740993, 4294967295, 12345678901234567890.123456789, 0.1, 1.5e-7,
  true, 'héllo "q" \ /', 'varchar', 'ab', 'pg_name', 'a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11', '\x0001ff7f',
  '{"n": 12345678901234567890, "b": [1, 2]}', '{"z": 1, "a": "x"}', '2026-01-02', '12:34:56.789', '12:34:56+05:30',
  '2026-01-02 03:04:05.123456', '2026-01-02 03:04:05.123456+00', '1 year 2 mons 3 days 04:05:06', '(1.5,-2)', '<(0,0),1.5>',
  '192.168.1.5/24', '10.0.0.0/8', '08:00:2b:01:02:03', 12.34, B'1010', 'ok', '[1,5)',
  '{1,NULL,-3}', '{1,2147483647}', '{9007199254740993,NULL}', '{1,4294967295}', '{1.50,NULL}', '{0.1,NaN}', '{1e300,-Infinity,-0}',
  '{t,f,NULL}', '{"a\"b","c\\d",NULL,"NULL","",x}', '{a,"b c"}', '{ab,c}', '{a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11,NULL}', '{"\\x01ff",NULL}',
  ARRAY['{"a":1}'::json, NULL], ARRAY['{"b": [1]}'::jsonb], '{2026-01-02,NULL}', '{12:00:00}', '{12:00:00+01}', '{"2026-01-02 03:04:05"}', '{"2026-01-02 03:04:05+00"}',
  '{"1 day",NULL}', '{"(1,2)",NULL,"(3.5,-4)"}', '{10.0.0.1,NULL}', '{10.0.0.0/8}', '{08:00:2b:01:02:03}', '{1.25,NULL}',
  '{"[1,2)",empty}', '{{1,2},{3,NULL}}', '[0:1]={5,6}'
);
INSERT INTO types(id) VALUES (2);
INSERT INTO types(id, c_int4, c_float4, c_float8, c_bool, c_text, c_bytea, c_numeric, c_date, c_ts, c_tstz, c_interval, c_point, c_json, a_text, a_bool, a_float8, a_int4)
VALUES (3, -2147483648, '-Infinity', '-0', false, E'ctrl \x01 \x1b[31m tab\t nl\n end', '', 'NaN', 'infinity', '-infinity', 'infinity',
  '-1 days', '(0,0)', '[]', '{}', '{}', '{NaN,Infinity}', '{}');
CREATE ROLE reader LOGIN PASSWORD 'fixture';
GRANT SELECT ON events, event_notes, paging, locked, big, "MixedCase", types TO reader;
CREATE DATABASE other;
SQL

docker exec -i "$mongo" mongosh --quiet -u root -p fixture >/dev/null <<'JS'
const d = db.getSiblingDB('logs');
d.events.insertMany([{ _id: Int32(1), id: Int32(1), message: 'fixture log' }, { _id: Int32(2), id: Int32(2), message: 'second' }]);
d.events.createIndex({ message: 1 });
d.paging.insertMany(Array.from({ length: 500 }, (_, i) => ({ _id: Int32(i + 1), n: Int32(i + 1) })));
d.big.insertMany(Array.from({ length: 5 }, (_, i) => ({ _id: Int32(i + 1), body: 'x'.repeat(300000) })));
d.big.insertOne({ _id: Int32(100), body: 'y'.repeat(1100000) });
d.types.insertOne({
  _id: ObjectId('65a1b2c3d4e5f60718293a4b'),
  dbl: Double(1.5), dblWhole: Double(5), dblNeg0: Double(-0), dblNaN: Double(NaN), dblInf: Double(Infinity),
  dblNegInf: Double(-Infinity), dbl1e21: Double(1e21), dbl1e20: Double(1e20), dblMax: Double(1.7976931348623157e308),
  dblMin: Double(5e-324), dblFrac: Double(0.1), dblSmall: Double(1.5e-7), dblBigWhole: Double(4000000000),
  i32: Int32(42), i32Min: Int32(-2147483648), i64: Long('9223372036854775807'), i64Small: Long('5'),
  i64Unsafe: Long('-9007199254740993'), dec: NumberDecimal('123.4500'), decNaN: NumberDecimal('NaN'),
  decNegInf: NumberDecimal('-Infinity'), decExp: NumberDecimal('1E+10'), decTiny: NumberDecimal('0.000001'),
  str: 'héllo \u0001 "q" \\ /  ', strEmoji: '😀 a', strEmpty: '', bool: true, nul: null,
  date: new Date(1700000000123), dateYear1: new Date(-62135596800000), dateFar: new Date(253402318800000),
  dateNeg: new Date(-1), oid: ObjectId('0123456789abcdef01234567'),
  bin0: BinData(0, 'AQID'), binUuid: UUID('a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11'), bin3: BinData(3, 'oO68mZwLTvi7bWu5vTgKEQ=='),
  bin80: BinData(128, 'AA=='), binEmpty: BinData(0, ''), bin5: BinData(5, 'AQID'),
  ts: Timestamp({ t: 1700000000, i: 7 }), minK: MinKey(), maxK: MaxKey(),
  code: Code('function () { return 1; }'),
  dbref: DBRef('coll', ObjectId('0123456789abcdef01234567'), 'otherdb'),
  dbrefNoDb: DBRef('coll', Int32(7)),
  nested: { a: { b: { c: { d: { e: { f: Int32(1) } } } } } },
  arr: [Int32(1), 'two', [Int32(3), Int32(4)], { five: Int32(5) }], arrLong: Array.from({ length: 10 }, (_, i) => Int32(i)),
  emptyDoc: {}, emptyArr: [], 'dotted.key': Int32(1), unicodeKey: { 'ключ': Int32(1) }
});
d.regex.insertOne({ _id: Int32(1), plain: /ab+c/i, slash: BSONRegExp('a/b', ''), dotall: BSONRegExp('x.y', 's'), ext: BSONRegExp('a b', 'x') });
// The server builds these documents from key/value pairs, so "2" stays where it is written;
// a mongosh object literal would move it to the front.
d.aggregate([
  { $documents: [
    { k: [['_id', Int32(1)], ['b', Int32(2)], ['2', Int32(1)]], s: [['10', Int32(1)], ['z', Int32(1)], ['1', Int32(2)]] },
    { k: [['_id', Int32(2)], ['b', Int32(1)], ['2', Int32(2)]] },
    { k: [['_id', Int32(3)], ['b', Int32(1)], ['2', Int32(1)]] }
  ] },
  { $replaceWith: { $cond: [{ $ifNull: ['$s', false] }, { $arrayToObject: { $concatArrays: ['$k', [['sub', { $arrayToObject: '$s' }]]] } }, { $arrayToObject: '$k' }] } },
  { $out: 'keyorder' }
]);
d.longtext.insertOne({ _id: Int32(1), s: 'x'.repeat(5000), short: 'tiny', bin: BinData(0, 'A'.repeat(6668)), emoji: '😀'.repeat(200) });
d.createView('events_view', 'events', [{ $project: { message: 1 } }]);
d.createCollection('series', { timeseries: { timeField: 't', metaField: 'm', granularity: 'hours' } });
d.series.insertOne({ t: new Date(1700000000000), m: 'meter', v: Int32(1) });
d.createUser({ user: 'reader', pwd: 'fixture', roles: [{ role: 'read', db: 'logs' }] });
db.getSiblingDB('secret').stuff.insertOne({ x: Int32(1) });
JS

export FIXTURE_PG_URI="postgres://reader:fixture@$(docker port "$pg" 5432/tcp | head -1)/postgres"
export FIXTURE_MONGO_URI="mongodb://reader:fixture@$(docker port "$mongo" 27017/tcp | head -1)/logs"
export FIXTURE_PG_CONTAINER=$pg FIXTURE_MONGO_CONTAINER=$mongo
"$@"

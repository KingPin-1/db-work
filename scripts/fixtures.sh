#!/usr/bin/env bash
# Starts throwaway PostgreSQL, MongoDB and Redis containers bound to 127.0.0.1, fills them with the
# test data, runs the given command with FIXTURE_* variables set, and removes the containers on exit.
# Usage: scripts/fixtures.sh COMMAND [ARGS...]
set -euo pipefail
pg_image=${PG_IMAGE:-postgres:16}
mongo_image=${MONGO_IMAGE:-mongo:8.0.10}
redis_image=${REDIS_IMAGE:-redis:7}
[[ $# -gt 0 ]] || { echo "Usage: $0 COMMAND [ARGS...]" >&2; exit 2; }
fixture_dir=$(mktemp -d)
child=
cleanup() {
  local idfile
  for idfile in "$fixture_dir"/*.cid; do
    if [[ -s $idfile ]]; then docker rm -fv "$(<"$idfile")" >/dev/null 2>&1 || true; fi
  done
  rm -rf -- "$fixture_dir"
}
interrupt() {
  if [[ -n $child ]]; then kill "$child" 2>/dev/null || true; fi
  exit "$1"
}
trap cleanup EXIT
trap 'interrupt 130' INT
trap 'interrupt 143' TERM

if [[ ${REDIS_ONLY:-0} != 1 ]]; then
pg=$(docker run -d --rm --cidfile "$fixture_dir/pg.cid" --label db-work-fixture=1 -p 127.0.0.1::5432 -e POSTGRES_PASSWORD=fixture "$pg_image")
mongo=$(docker run -d --rm --cidfile "$fixture_dir/mongo.cid" --label db-work-fixture=1 -p 127.0.0.1::27017 \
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
else
  unset FIXTURE_PG_URI FIXTURE_PG_CONTAINER FIXTURE_MONGO_URI FIXTURE_MONGO_CONTAINER
fi

redis_command=redis
if [[ $redis_image == *valkey* ]]; then redis_command=valkey; fi
redis_options=(--save '' --appendonly no --protected-mode no)

wait_redis() {
  local container=$1
  shift
  for _ in $(seq 1 60); do
    if [[ $(docker exec "$container" "$redis_command-cli" "$@" ping 2>/dev/null) == PONG ]]; then
      return
    fi
    sleep 1
  done
  echo "Redis fixture did not become ready." >&2
  return 1
}

seed_redis() {
  local container=$1 mode=$2 no_touch=0 dryrun=0 channels=0
  shift 2
  if [[ $(docker exec "$container" "$redis_command-cli" "$@" CLIENT NO-TOUCH ON 2>/dev/null) == OK ]]; then
    no_touch=1
  fi
  if [[ $mode == plain ]]; then export FIXTURE_REDIS_NO_TOUCH=$no_touch; fi
  if [[ $(docker exec "$container" "$redis_command-cli" "$@" ACL DRYRUN default TYPE fixture 2>/dev/null) == OK ]]; then
    dryrun=1
  fi
  if docker exec "$container" "$redis_command-cli" "$@" --raw ACL GETUSER default | tr -d '\r' | grep -qx channels >/dev/null; then
    channels=1
  fi
  # Pipe RESP so binary arguments and ACL passwords stay out of the command line and output.
  if ! python3 - "$mode" "$no_touch" "$dryrun" "$channels" <<'PY' | docker exec -i "$container" "$redis_command-cli" "$@" --pipe >/dev/null 2>&1
import sys

mode, no_touch, dryrun, channels = sys.argv[1:]
out = sys.stdout.buffer

def resp(*args):
    out.write(f"*{len(args)}\r\n".encode())
    for arg in args:
        value = arg if isinstance(arg, bytes) else str(arg).encode()
        out.write(f"${len(value)}\r\n".encode() + value + b"\r\n")

def account(name, *rules):
    resp("ACL", "SETUSER", name, "reset", "on", ">fixture", *rules)

full = ["~*", "+@read", "+select", "+info", "+acl|whoami"]
if no_touch == "1":
    full.append("+client|no-touch")
account("reader_full", *full)
if mode == "tls":
    resp("SELECT", 3)
    resp("SET", "fixture:db", "tls")
    sys.exit()

account("reader", "~*", "+@read")
account("limited", "~*", "+type", "+pttl", "+strlen", "+select", "+info")
account("admin", "~*", *(["&*"] if channels == "1" else []), "+@all")
account("narrow", "~*", "+type", "+pttl", "+strlen", "+getrange", "+acl|whoami", "+acl|getuser")
prefix = ["~app:*", "+@read", "+set", "+acl|whoami", "+acl|getuser"]
if dryrun == "1":
    prefix.append("+acl|dryrun")
account("prefix", *prefix)

resp("SET", "fixture:db", "zero")
resp("SET", "fixture:text", "Aé😀01")
resp("SET", "fixture:empty", "")
resp("SET", "fixture:ttl", "timed", "PX", 86400000)
resp("SET", "fixture:expired", "expired")
resp("PEXPIREAT", "fixture:expired", 1)
resp("SET", b"\xff\x00", b"01\x00\xff")
resp("SET", "fixture:nul\x00key", "value\x00with NUL")
resp("RPUSH", "fixture:list", "01", '{"n":1}', b"\xff\x00")
resp("HSET", "fixture:hash", "match:*0", "01", "match:*1", b"\xff\x00", "match:other", "skip")
resp("SADD", "fixture:set", "match:*0", "match:*1", "match:other", b"\xff\x00")
resp("ZADD", "fixture:zset", "-inf", "low", "1.25", "0007", "1.25", "0010", "+inf", "high")
resp("XADD", "fixture:stream", "1-0", "n", "01", "n", b"\xff\x00")
resp("XADD", "fixture:stream", "2-0", "kind", "next")
resp("XADD", "fixture:stream", "2-1", "n", "last")
resp("XADD", "fixture:stream-edge", "1-18446744073709551615", "n", "first")
resp("XADD", "fixture:stream-edge", "2-0", "n", "second")
resp("SET", "app:*?[x]\\hit", "literal")
resp("SET", "app:else", "decoy")
for i in range(350):
    resp("SET", f"walk:{i:03}", i)

resp("RPUSH", "budget:list", *[bytes([97 + i]) * 307200 for i in range(5)])
resp("RPUSH", "budget:oversized", "y" * 1100000, b"\xff" * 200)
resp("HSET", "budget:wire", "large", "z" * (2 * 1024 * 1024 + 1))
# Hashes must stay compact even when each value is large enough to hit the envelope cap.
resp("CONFIG", "SET", "hash-max-ziplist-value", 400000)
resp("HSET", "budget:hash", *[item for i in range(5) for item in (f"f{i}", chr(97 + i) * 307200)])
resp("SADD", "budget:set", *range(150))
resp("SELECT", 3)
resp("SET", "fixture:db", "three")
PY
  then
    echo "Could not seed the Redis fixture." >&2
    return 1
  fi
}

redis=$(docker run -d --rm --cidfile "$fixture_dir/redis.cid" --label db-work-fixture=1 -p 127.0.0.1::6379 "$redis_image" \
  "$redis_command-server" "${redis_options[@]}")
wait_redis "$redis"
seed_redis "$redis" plain
redis_address=$(docker port "$redis" 6379/tcp)
export FIXTURE_REDIS_CONTAINER=$redis FIXTURE_REDIS_IMAGE=$redis_image
export FIXTURE_REDIS_URI="redis://reader:fixture@$redis_address"
export FIXTURE_REDIS_FULL_URI="redis://reader_full:fixture@$redis_address"
export FIXTURE_REDIS_LIMITED_URI="redis://limited:fixture@$redis_address"
export FIXTURE_REDIS_ADMIN_URI="redis://admin:fixture@$redis_address"
export FIXTURE_REDIS_DEFAULT_URI="redis://$redis_address"
export FIXTURE_REDIS_NARROW_URI="redis://narrow:fixture@$redis_address"
export FIXTURE_REDIS_PREFIX_URI="redis://prefix:fixture@$redis_address"

if [[ ${REDIS_TLS:-0} == 1 ]]; then
  cert_dir="$fixture_dir"
  (
    umask 077
    cd "$cert_dir"
    openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj '/CN=db-work fixture CA' -keyout ca.key -out ca.crt
    openssl req -newkey rsa:2048 -nodes -subj '/CN=db-work fixture server' -keyout server.key -out server.csr
    printf '%s\n' 'subjectAltName=IP:127.0.0.1' 'extendedKeyUsage=serverAuth' >server.ext
    openssl x509 -req -in server.csr -CA ca.crt -CAkey ca.key -CAcreateserial -days 1 -extfile server.ext -out server.crt
    chmod 644 server.key server.crt ca.crt
  ) >/dev/null 2>&1
  redis_tls=$(docker run -d --rm --cidfile "$fixture_dir/redis-tls.cid" --label db-work-fixture=1 -p 127.0.0.1::6379 \
    --mount "type=bind,src=$cert_dir/server.key,dst=/fixture-server.key,readonly" \
    --mount "type=bind,src=$cert_dir/server.crt,dst=/fixture-server.crt,readonly" \
    --mount "type=bind,src=$cert_dir/ca.crt,dst=/fixture-ca.crt,readonly" "$redis_image" \
    "$redis_command-server" "${redis_options[@]}" --port 0 --tls-port 6379 --tls-auth-clients no \
    --tls-key-file /fixture-server.key --tls-cert-file /fixture-server.crt --tls-ca-cert-file /fixture-ca.crt)
  wait_redis "$redis_tls" --tls --cacert /fixture-ca.crt
  seed_redis "$redis_tls" tls --tls --cacert /fixture-ca.crt
  export FIXTURE_REDIS_TLS_URI="rediss://reader_full:fixture@$(docker port "$redis_tls" 6379/tcp)/3"
  export FIXTURE_REDIS_CA="$cert_dir/ca.crt"
fi

"$@" <&0 &
child=$!
wait "$child"

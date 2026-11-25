#!/usr/bin/env node
// npm launcher for db-work. It runs the program for this computer from a per-version copy outside
// node_modules: Windows cannot replace a running .exe, and the background service keeps running, so
// running it straight from node_modules would make the next `npm install -g` fail.
'use strict';
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { spawn } = require('node:child_process');

const pkg = require('../package.json');
const programs = { 'linux-x64': 'db-work', 'win32-x64': 'db-work.exe' };
const platform = `${process.platform}-${process.arch}`;

function fail(message) {
  process.stderr.write(`db-work: ${message}\n`);
  process.exit(1);
}

const exe = programs[platform];
if (!exe) fail(`this package supports Linux x64 and Windows x64; this computer is ${platform}.`);

let source;
try {
  source = path.join(path.dirname(require.resolve(`${pkg.name}-${platform}/package.json`)), 'bin', exe);
} catch {
  fail(`the program for ${platform} was not installed. Reinstall with: npm install -g ${pkg.name}`);
}

function cacheRoot() {
  if (process.platform === 'win32') return path.join(process.env.LOCALAPPDATA || path.join(os.homedir(), 'AppData', 'Local'), 'db-work-npm');
  return path.join(process.env.XDG_CACHE_HOME || path.join(os.homedir(), '.cache'), 'db-work-npm');
}

// Copies the program once per version; a copy is written under a temporary name and renamed, so a
// half-written file is never run.
function prepare() {
  const root = cacheRoot();
  const dir = path.join(root, pkg.version);
  const target = path.join(dir, exe);
  const size = fs.statSync(source).size;
  try {
    if (fs.statSync(target).size === size) return target;
  } catch {}
  fs.mkdirSync(dir, { recursive: true, mode: 0o700 });
  const tmp = `${target}.${process.pid}.tmp`;
  fs.copyFileSync(source, tmp);
  fs.chmodSync(tmp, 0o755);
  try {
    fs.renameSync(tmp, target);
  } catch (error) {
    fs.rmSync(tmp, { force: true });
    if (!fs.existsSync(target)) throw error;
  }
  // Older copies go once a new version is in place; one still running on Windows stays until next time.
  for (const old of fs.readdirSync(root)) {
    if (old === pkg.version) continue;
    try {
      fs.rmSync(path.join(root, old), { recursive: true, force: true });
    } catch {}
  }
  return target;
}

let program;
try {
  program = prepare();
} catch (error) {
  fail(`cannot prepare the program in ${cacheRoot()}: ${error.message}`);
}

const child = spawn(program, process.argv.slice(2), { stdio: 'inherit' });
// Ctrl+C reaches the program directly; a terminate or hang-up sent to this launcher is passed on.
process.on('SIGINT', () => {});
for (const signal of ['SIGTERM', 'SIGHUP']) process.on(signal, () => child.kill(signal));
child.on('error', (error) => fail(`cannot run ${program}: ${error.message}`));
child.on('exit', (code, signal) => process.exit(code ?? (signal ? 1 : 0)));

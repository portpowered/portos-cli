#!/usr/bin/env node
'use strict';
// Runs the prebuilt port binary from the platform package that npm, pnpm or yarn
// installed next to this one as an optional dependency. Nothing downloads at install.
const { spawn } = require('node:child_process');
const { chmodSync } = require('node:fs');
const { constants } = require('node:os');

const platforms = {
  'linux x64': '@portpowered/cli-linux-x64',
  'linux arm64': '@portpowered/cli-linux-arm64',
  'darwin x64': '@portpowered/cli-darwin-x64',
  'darwin arm64': '@portpowered/cli-darwin-arm64',
  'win32 x64': '@portpowered/cli-win32-x64',
  'win32 arm64': '@portpowered/cli-win32-arm64',
};

const target = `${process.platform} ${process.arch}`;
const name = platforms[target];
if (!name) {
  console.error(`@portpowered/cli has no prebuilt port binary for ${target}.`);
  console.error('Build it with: go install github.com/portpowered/portos-cli/cmd/port@latest');
  process.exit(1);
}

let binary;
try {
  binary = require.resolve(`${name}/bin/port${process.platform === 'win32' ? '.exe' : ''}`);
} catch {
  console.error(`${name} is not installed. It is an optional dependency of @portpowered/cli:`);
  console.error('reinstall without --omit=optional (or --no-optional).');
  process.exit(1);
}

// A supervisor signals this process only, so pass the signal on; the exit status is then port's own.
// Windows has no such signals: Ctrl+C there reaches port directly, and the handler only keeps the
// launcher waiting for it.
const signals = ['SIGINT', 'SIGTERM', 'SIGHUP'];
let child;
const forward = (signal) => {
  if (process.platform !== 'win32') child.kill(signal);
};
for (const signal of signals) process.on(signal, forward);

const run = (onError) => {
  child = spawn(binary, process.argv.slice(2), { stdio: 'inherit' });
  child.on('error', onError);
  child.on('exit', (code, signal) => {
    for (const name of signals) process.off(name, forward);
    process.exitCode = code ?? 128 + constants.signals[signal];
    if (signal) process.kill(process.pid, signal);
  });
};
const fail = (error) => {
  console.error(error.message);
  process.exit(1);
};
run((error) => {
  if (error.code !== 'EACCES') fail(error);
  // A package manager that dropped the executable bit; restore it once.
  chmodSync(binary, 0o755);
  run(fail);
});

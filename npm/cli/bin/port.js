#!/usr/bin/env node
'use strict';
// Runs the prebuilt port binary from the platform package that npm, pnpm or yarn
// installed next to this one as an optional dependency. Nothing downloads at install.
const { spawnSync } = require('node:child_process');
const { chmodSync } = require('node:fs');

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

const run = () => spawnSync(binary, process.argv.slice(2), { stdio: 'inherit' });
let result = run();
if (result.error && result.error.code === 'EACCES') {
  // A package manager that dropped the executable bit; restore it once.
  chmodSync(binary, 0o755);
  result = run();
}
if (result.error) {
  console.error(result.error.message);
  process.exit(1);
}
if (result.signal) process.kill(process.pid, result.signal);
process.exit(result.status ?? 1);

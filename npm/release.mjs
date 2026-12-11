// Builds and publishes the npm packages of a CLI release.
//
//   node npm/release.mjs stage <version> <dist-dir> <out-dir>
//   node npm/release.mjs publish <out-dir> [--provenance]
//
// stage turns the release binaries (port-<os>-<arch>[.exe] and SHA256SUMS in <dist-dir>)
// into one package per platform, @portpowered/cli-<platform> with os/cpu set, and the
// main package @portpowered/cli, whose launcher runs the binary of the platform package
// npm installed as an optional dependency. Every binary must match SHA256SUMS.
// publish publishes the staged packages, platform packages first, and skips any
// name@version the registry already has, so a rerun after a partial publish finishes it.
import { execFileSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { chmodSync, copyFileSync, cpSync, existsSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const here = path.dirname(fileURLToPath(import.meta.url));
const scope = '@portpowered';

// The release workflow's Go targets, as npm names them (process.platform, process.arch).
export const platforms = [
  { goos: 'linux', goarch: 'amd64', os: 'linux', cpu: 'x64' },
  { goos: 'linux', goarch: 'arm64', os: 'linux', cpu: 'arm64' },
  { goos: 'darwin', goarch: 'amd64', os: 'darwin', cpu: 'x64' },
  { goos: 'darwin', goarch: 'arm64', os: 'darwin', cpu: 'arm64' },
  { goos: 'windows', goarch: 'amd64', os: 'win32', cpu: 'x64' },
  { goos: 'windows', goarch: 'arm64', os: 'win32', cpu: 'arm64' },
].map(p => ({ ...p, name: `${scope}/cli-${p.os}-${p.cpu}`, dir: `cli-${p.os}-${p.cpu}`, exe: p.goos === 'windows' ? '.exe' : '' }));

const write = (file, text) => writeFileSync(file, text.endsWith('\n') ? text : `${text}\n`);
const json = value => JSON.stringify(value, null, 2);

function checksums(dist) {
  const sums = new Map();
  for (const line of readFileSync(path.join(dist, 'SHA256SUMS'), 'utf8').split('\n')) {
    const match = line.trim().match(/^([0-9a-f]{64})\s+\*?(\S+)$/);
    if (match) sums.set(match[2], match[1]);
  }
  return sums;
}

export function stage(version, dist, out) {
  if (!/^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$/.test(version)) throw new Error(`Not a semver version: ${version}`);
  const sums = checksums(dist);
  const template = JSON.parse(readFileSync(path.join(here, 'cli', 'package.json'), 'utf8'));
  const license = path.join(here, '..', 'LICENSE');
  rmSync(out, { recursive: true, force: true });
  const dirs = [];
  for (const p of platforms) {
    const asset = `port-${p.goos}-${p.goarch}${p.exe}`;
    const source = path.join(dist, asset);
    const digest = createHash('sha256').update(readFileSync(source)).digest('hex');
    if (sums.get(asset) !== digest) throw new Error(`${asset} does not match SHA256SUMS`);
    const dir = path.join(out, p.dir);
    mkdirSync(path.join(dir, 'bin'), { recursive: true });
    const binary = path.join(dir, 'bin', `port${p.exe}`);
    copyFileSync(source, binary);
    chmodSync(binary, 0o755);
    copyFileSync(license, path.join(dir, 'LICENSE'));
    write(path.join(dir, 'package.json'), json({
      name: p.name,
      version,
      description: `The ${p.os}-${p.cpu} binary of port, the Port OS command line interface. Install @portpowered/cli instead.`,
      license: template.license,
      homepage: template.homepage,
      repository: template.repository,
      os: [p.os],
      cpu: [p.cpu],
      files: ['bin'],
      preferUnplugged: true,
    }));
    write(path.join(dir, 'README.md'), `# ${p.name}\n\nThe ${p.os}-${p.cpu} binary of \`port\`, the Port OS command line interface.\nDo not install it directly: install \`@portpowered/cli\`, which picks the binary for your platform.\n`);
    dirs.push(dir);
  }
  const main = path.join(out, 'cli');
  cpSync(path.join(here, 'cli'), main, { recursive: true });
  chmodSync(path.join(main, 'bin', 'port.js'), 0o755);
  copyFileSync(license, path.join(main, 'LICENSE'));
  copyFileSync(path.join(here, 'README.md'), path.join(main, 'README.md'));
  const optionalDependencies = Object.fromEntries(platforms.map(p => [p.name, version]));
  write(path.join(main, 'package.json'), json({ ...template, version, optionalDependencies }));
  dirs.push(main);
  return dirs;
}

const npm = (args, options = {}) =>
  execFileSync('npm', args, { encoding: 'utf8', shell: process.platform === 'win32', ...options });

function published(name, version) {
  try {
    return npm(['view', `${name}@${version}`, 'version'], { stdio: ['ignore', 'pipe', 'ignore'] }).trim() === version;
  } catch {
    return false;
  }
}

export function publish(out, provenance) {
  const dirs = [...platforms.map(p => path.join(out, p.dir)), path.join(out, 'cli')];
  for (const dir of dirs) if (!existsSync(path.join(dir, 'package.json'))) throw new Error(`Not staged: ${dir}`);
  for (const dir of dirs) {
    const { name, version } = JSON.parse(readFileSync(path.join(dir, 'package.json'), 'utf8'));
    if (published(name, version)) {
      process.stdout.write(`[npm] ${name}@${version} is already published\n`);
      continue;
    }
    const args = ['publish', dir, '--access', 'public'];
    if (provenance) args.push('--provenance');
    npm(args, { stdio: 'inherit' });
    process.stdout.write(`[npm] published ${name}@${version}\n`);
  }
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const [command, ...args] = process.argv.slice(2);
  if (command === 'stage' && args.length === 3) {
    for (const dir of stage(args[0].replace(/^v/, ''), args[1], args[2])) process.stdout.write(`[npm] staged ${dir}\n`);
  } else if (command === 'publish' && args.length >= 1) {
    publish(args[0], args.includes('--provenance'));
  } else {
    process.stderr.write('usage: release.mjs stage <version> <dist-dir> <out-dir> | publish <out-dir> [--provenance]\n');
    process.exit(2);
  }
}

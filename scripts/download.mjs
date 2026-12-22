import { createHash, randomBytes } from 'node:crypto';
import { chmod, copyFile, link, mkdir, readFile, rename, rm, stat, writeFile } from 'node:fs/promises';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { gunzipSync, inflateRawSync } from 'node:zlib';

const NAME = 'ds-mcp';

const GOOS = { linux: 'linux', darwin: 'darwin', win32: 'windows' };
const GOARCH = { x64: 'amd64', arm64: 'arm64' };

export const thisInstall = {
  root: dirname(dirname(fileURLToPath(import.meta.url))),
  platform: process.platform,
  arch: process.arch,
  env: process.env,
};

export async function ensureBinary(install) {
  const exe = install.platform === 'win32' ? '.exe' : '';
  const dest = join(install.root, 'bin', `${NAME}-native${exe}`);
  if (await present(dest)) return dest;
  const pkg = JSON.parse(await readFile(join(install.root, 'package.json'), 'utf8'));
  const target = releasePlatform(pkg, install);
  const cached = join(cacheRoot(install), NAME, pkg.version, `${NAME}_${target}${exe}`);
  if (!(await present(cached))) await store(await fetchBinary(pkg, target), cached);
  await place(cached, dest);
  return dest;
}

export function releasePlatform(pkg, { platform, arch }) {
  const target = `${GOOS[platform]}_${GOARCH[arch]}`;
  if (!pkg.releasePlatforms.includes(target)) {
    throw new Error(
      `Unsupported platform ${platform}/${arch}. Build from source (${repositoryUrl(pkg)}#install) and set DS_MCP_BINARY.`,
    );
  }
  return target;
}

function repositoryUrl(pkg) {
  return pkg.repository.url.replace(/^git\+/, '').replace(/\.git$/, '');
}

async function fetchBinary(pkg, target) {
  const tag = `v${pkg.version}`;
  const windows = target.startsWith(`${GOOS.win32}_`);
  const release = `${repositoryUrl(pkg)}/releases/download/${tag}`;
  const data = await fetchAsset(release, `${NAME}_${tag}_${target}${windows ? '.zip' : '.tar.gz'}`);
  return windows ? unzip(data, `${NAME}.exe`) : untar(data, NAME);
}

function untar(gz, name) {
  const tar = gunzipSync(gz);
  for (let off = 0; off + 512 <= tar.length; ) {
    const header = tar.subarray(off, off + 512);
    if (header.every((b) => b === 0)) break;
    const field = (start, len) => header.toString('utf8', start, start + len).replace(/\0.*$/s, '');
    const size = parseInt(field(124, 12).trim() || '0', 8);
    off += 512;
    if (field(0, 100).replace(/^\.\//, '') === name) return tar.subarray(off, off + size);
    off += Math.ceil(size / 512) * 512;
  }
  throw new Error(`${name} not found in release archive`);
}

function unzip(zip, name) {
  const eocd = zip.lastIndexOf(Buffer.from([0x50, 0x4b, 0x05, 0x06]));
  if (eocd < 0) throw new Error('release archive is not a zip');
  let p = zip.readUInt32LE(eocd + 16);
  for (let i = zip.readUInt16LE(eocd + 10); i > 0; i--) {
    const method = zip.readUInt16LE(p + 10);
    const size = zip.readUInt32LE(p + 20);
    const nameLen = zip.readUInt16LE(p + 28);
    const local = zip.readUInt32LE(p + 42);
    if (zip.toString('utf8', p + 46, p + 46 + nameLen) === name) {
      const start = local + 30 + zip.readUInt16LE(local + 26) + zip.readUInt16LE(local + 28);
      const data = zip.subarray(start, start + size);
      if (method === 0) return data;
      if (method === 8) return inflateRawSync(data);
      throw new Error(`unsupported zip compression method ${method}`);
    }
    p += 46 + nameLen + zip.readUInt16LE(p + 30) + zip.readUInt16LE(p + 32);
  }
  throw new Error(`${name} not found in release archive`);
}

function cacheRoot({ platform, env }) {
  if (env.XDG_CACHE_HOME) return env.XDG_CACHE_HOME;
  const [variable, ...suffix] =
    { win32: ['LOCALAPPDATA'], darwin: ['HOME', 'Library', 'Caches'] }[platform] ?? ['HOME', '.cache'];
  const base = env[variable];
  if (!base) {
    throw new Error(`Cannot locate a cache directory: neither XDG_CACHE_HOME nor ${variable} is set`);
  }
  return join(base, ...suffix);
}

async function present(path) {
  try {
    const s = await stat(path);
    return s.isFile() && s.size > 0;
  } catch (err) {
    if (err.code === 'ENOENT') return false;
    throw err;
  }
}

async function place(cached, dest) {
  const tmp = await tmpBeside(dest);
  try {
    await link(cached, tmp).catch(() => copyFile(cached, tmp));
    await commit(tmp, dest);
  } finally {
    await rm(tmp, { force: true });
  }
}

async function commit(tmp, dest) {
  await chmod(tmp, 0o755);
  await rename(tmp, dest);
}

async function tmpBeside(file) {
  await mkdir(dirname(file), { recursive: true });
  return `${file}.${randomBytes(6).toString('hex')}.tmp`;
}

async function fetchAsset(release, asset) {
  const sums = (await get(`${release}/checksums.txt`)).toString('utf8');
  const want = sums
    .split('\n')
    .map((line) => line.trim().split(/\s+\*?/))
    .find(([, file]) => file === asset)?.[0];
  if (!want) throw new Error(`${asset} is not listed in ${release}/checksums.txt`);
  const data = await get(`${release}/${asset}`);
  if (createHash('sha256').update(data).digest('hex') !== want) {
    throw new Error(`Checksum mismatch for ${asset} from ${release}`);
  }
  return data;
}

async function get(url) {
  const res = await fetch(url, { redirect: 'follow' });
  if (!res.ok) throw new Error(`Failed to download ${url}: HTTP ${res.status}`);
  return Buffer.from(await res.arrayBuffer());
}

async function store(data, cached) {
  const tmp = await tmpBeside(cached);
  try {
    await writeFile(tmp, data);
    await commit(tmp, cached);
  } finally {
    await rm(tmp, { force: true });
  }
}

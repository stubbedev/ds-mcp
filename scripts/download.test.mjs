import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { mkdir, mkdtemp, readFile, rm, stat, writeFile } from 'node:fs/promises';
import { createServer } from 'node:http';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test } from 'node:test';
import { ensureBinary, releasePlatform, thisInstall } from './download.mjs';

const BINARY = '#!/bin/sh\necho fake\n';
const ARCHIVE = 'ds-mcp_v1.2.3_linux_amd64.tar.gz';

const pkg = JSON.parse(await readFile(join(thisInstall.root, 'package.json'), 'utf8'));

for (const [platform, arch, expected] of [
  ['linux', 'x64', 'linux_amd64'],
  ['linux', 'arm64', 'linux_arm64'],
  ['darwin', 'arm64', 'darwin_arm64'],
  ['win32', 'x64', 'windows_amd64'],
]) {
  test(`${platform}/${arch} installs ${expected}`, () => {
    assert.equal(releasePlatform(pkg, { platform, arch }), expected);
  });
}

for (const [platform, arch] of [['darwin', 'x64'], ['win32', 'arm64'], ['freebsd', 'x64'], ['linux', 'ia32']]) {
  test(`${platform}/${arch} is refused`, () => {
    assert.throws(() => releasePlatform(pkg, { platform, arch }), {
      message: `Unsupported platform ${platform}/${arch}. Build from source (https://github.com/stubbedev/ds-mcp#install) and set DS_MCP_BINARY.`,
    });
  });
}

async function serveRelease(t, checksums) {
  const dir = await mkdtemp(join(tmpdir(), 'ds-mcp-test-'));
  t.after(() => rm(dir, { recursive: true }));
  await writeFile(join(dir, 'ds-mcp'), BINARY);
  const archive = execFileSync('tar', ['-czf', '-', '-C', dir, 'ds-mcp']);
  const files = {
    [`/releases/download/v1.2.3/${ARCHIVE}`]: archive,
    '/releases/download/v1.2.3/checksums.txt': checksums(createHash('sha256').update(archive).digest('hex')),
  };
  const server = createServer((req, res) => res.writeHead(files[req.url] ? 200 : 404).end(files[req.url]));
  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
  t.after(() => {
    server.closeAllConnections();
    server.close();
  });

  const root = join(dir, 'package');
  await mkdir(root);
  await writeFile(
    join(root, 'package.json'),
    JSON.stringify({
      version: '1.2.3',
      releasePlatforms: ['linux_amd64'],
      repository: { url: `git+http://127.0.0.1:${server.address().port}.git` },
    }),
  );
  const cache = join(dir, 'cache');
  return {
    install: { root, platform: 'linux', arch: 'x64', env: { XDG_CACHE_HOME: cache } },
    cached: join(cache, 'ds-mcp', '1.2.3', 'ds-mcp_linux_amd64'),
  };
}

test('installs the binary of its own version', async (t) => {
  const { install, cached } = await serveRelease(t, (sum) => `${sum}  ${ARCHIVE}\n`);
  const bin = await ensureBinary(install);
  assert.equal(bin, join(install.root, 'bin', 'ds-mcp-native'));
  assert.equal(await readFile(bin, 'utf8'), BINARY);
  assert.equal((await stat(bin)).mode & 0o777, 0o755);
  assert.equal(await readFile(cached, 'utf8'), BINARY);
});

for (const [name, checksums, message] of [
  ['a wrong checksum', () => `${'0'.repeat(64)}  ${ARCHIVE}\n`, /^Checksum mismatch for ds-mcp_v1\.2\.3_linux_amd64\.tar\.gz/],
  ['a missing checksum', (sum) => `${sum}  other.tar.gz\n`, /^ds-mcp_v1\.2\.3_linux_amd64\.tar\.gz is not listed in/],
]) {
  test(`${name} installs nothing`, async (t) => {
    const { install, cached } = await serveRelease(t, checksums);
    await assert.rejects(ensureBinary(install), { message });
    await assert.rejects(stat(cached), { code: 'ENOENT' });
    await assert.rejects(stat(join(install.root, 'bin', 'ds-mcp-native')), { code: 'ENOENT' });
  });
}

<?php

declare(strict_types=1);

namespace Stubbedev\DsMcp\Tests;

use Stubbedev\DsMcp\Binary;

require_once __DIR__ . '/../src/Binary.php';

const BINARY = "#!/bin/sh\necho fake\n";
const VERSION = '1.2.3';

function same(mixed $expected, mixed $actual, string $what): void
{
    if ($expected !== $actual) {
        throw new \RuntimeException(sprintf('%s: expected %s, got %s', $what, var_export($expected, true), var_export($actual, true)));
    }
}

function run(string ...$command): void
{
    exec(implode(' ', array_map('escapeshellarg', $command)), $output, $status);
    same(0, $status, $command[0]);
}

function errorOf(callable $fn): ?string
{
    try {
        $fn();
    } catch (\RuntimeException $e) {
        return $e->getMessage();
    }

    return null;
}

/** @param callable(string): string $checksum */
function inRelease(string $target, callable $checksum, callable $test): void
{
    $dir = sys_get_temp_dir() . '/ds-mcp-test-' . bin2hex(random_bytes(6));
    $release = "{$dir}/releases/download/v" . VERSION;
    $asset = 'ds-mcp_v' . VERSION . "_{$target}.tar.gz";
    mkdir($release, recursive: true);
    mkdir("{$dir}/package");
    try {
        file_put_contents("{$dir}/ds-mcp", BINARY);
        run('tar', '-czf', "{$release}/{$asset}", '-C', $dir, 'ds-mcp');
        file_put_contents("{$release}/checksums.txt", $checksum(hash_file('sha256', "{$release}/{$asset}")) . "  {$asset}\n");
        $package = json_decode(file_get_contents(dirname(__DIR__, 3) . '/package.json'), true, flags: JSON_THROW_ON_ERROR);
        $package['version'] = VERSION;
        $package['repository']['url'] = "git+file://{$dir}.git";
        file_put_contents("{$dir}/package/package.json", json_encode($package, JSON_THROW_ON_ERROR));
        putenv("XDG_CACHE_HOME={$dir}/cache");
        $test("{$dir}/package", "{$dir}/cache/ds-mcp/" . VERSION . "/ds-mcp_{$target}");
    } finally {
        run('rm', '-r', $dir);
    }
}

$published = static fn(string $sum): string => $sum;
$tests = [];

foreach ([
    ['Linux', 'x86_64', 'linux_amd64'],
    ['Linux', 'aarch64', 'linux_arm64'],
    ['Darwin', 'arm64', 'darwin_arm64'],
] as [$os, $machine, $target]) {
    $tests["{$os}/{$machine} installs {$target}"] = static fn() => inRelease(
        $target,
        $published,
        static function (string $root, string $cached) use ($os, $machine): void {
            $bin = (new Binary($root, $os, $machine))->install();
            same($cached, $bin, 'path');
            same(BINARY, file_get_contents($bin), 'cached binary');
            same(0755, fileperms($bin) & 0777, 'mode');
        },
    );
}

$tests['Windows/AMD64 asks for the windows_amd64 zip'] = static fn() => inRelease(
    'linux_amd64',
    $published,
    static function (string $root): void {
        $error = errorOf(static fn() => (new Binary($root, 'Windows', 'AMD64'))->install());
        same(true, str_starts_with((string) $error, 'ds-mcp_v1.2.3_windows_amd64.zip is not listed in'), (string) $error);
    },
);

foreach ([['Darwin', 'x86_64'], ['Windows', 'ARM64'], ['BSD', 'amd64'], ['Linux', 'i686']] as [$os, $machine]) {
    $tests["{$os}/{$machine} is refused"] = static fn() => inRelease(
        'linux_amd64',
        $published,
        static function (string $root) use ($os, $machine): void {
            $error = errorOf(static fn() => (new Binary($root, $os, $machine))->install());
            same(true, str_starts_with((string) $error, "Unsupported platform {$os}/{$machine}."), (string) $error);
        },
    );
}

$tests['a package that cannot be written runs from the cache, without a second download'] = static fn() => inRelease(
    'linux_amd64',
    $published,
    static function (string $root, string $cached): void {
        chmod($root, 0555);
        same($cached, (new Binary($root, 'Linux', 'x86_64'))->install(), 'first path');
        run('rm', '-r', dirname($root) . '/releases');
        same($cached, (new Binary($root, 'Linux', 'x86_64'))->install(), 'second path');
        chmod($root, 0755);
    },
);

$tests['a wrong checksum installs nothing'] = static fn() => inRelease(
    'linux_amd64',
    static fn(): string => str_repeat('0', 64),
    static function (string $root, string $cached): void {
        $error = errorOf(static fn() => (new Binary($root, 'Linux', 'x86_64'))->install());
        same(true, str_starts_with((string) $error, 'Checksum mismatch for ds-mcp_v1.2.3_linux_amd64.tar.gz'), (string) $error);
        same(false, file_exists($cached), 'cached binary exists');
    },
);

$failures = 0;
foreach ($tests as $name => $test) {
    try {
        $test();
        echo "ok   {$name}\n";
    } catch (\Throwable $e) {
        $failures++;
        echo "FAIL {$name}: {$e->getMessage()}\n";
    }
}
exit($failures === 0 ? 0 : 1);

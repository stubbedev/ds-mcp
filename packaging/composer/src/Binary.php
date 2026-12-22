<?php

declare(strict_types=1);

namespace Stubbedev\DsMcp;

final class Binary
{
    private const NAME = 'ds-mcp';

    private const GOOS = ['Linux' => 'linux', 'Darwin' => 'darwin', 'Windows' => 'windows'];

    private const GOARCH = ['x86_64' => 'amd64', 'amd64' => 'amd64', 'aarch64' => 'arm64', 'arm64' => 'arm64'];

    public function __construct(
        private readonly string $root,
        private readonly string $osFamily,
        private readonly string $machine,
    ) {}

    public static function ensure(): string
    {
        return (new self(dirname(__DIR__, 3), PHP_OS_FAMILY, php_uname('m')))->install();
    }

    public function install(): string
    {
        $dest = "{$this->root}/bin/" . self::NAME . '-native' . $this->exe();
        if (self::present($dest)) {
            return $dest;
        }
        $package = $this->package();
        $target = $this->releasePlatform($package);
        $cached = "{$this->cacheRoot()}/" . self::NAME . "/{$package['version']}/" . self::NAME . "_{$target}{$this->exe()}";
        if (!self::present($cached)) {
            $this->fetch($package, $target, $cached);
        }
        self::place($cached, $dest);

        return $dest;
    }

    private function windows(): bool
    {
        return $this->osFamily === 'Windows';
    }

    private function exe(): string
    {
        return $this->windows() ? '.exe' : '';
    }

    /** @return array{version: string, releasePlatforms: list<string>, repository: array{url: string}} */
    private function package(): array
    {
        $file = "{$this->root}/package.json";
        $json = @file_get_contents($file);
        if ($json === false) {
            throw new \RuntimeException("Cannot read {$file}: " . self::lastError());
        }

        return json_decode($json, true, flags: JSON_THROW_ON_ERROR);
    }

    /** @param array{releasePlatforms: list<string>, repository: array{url: string}} $package */
    private function releasePlatform(array $package): string
    {
        $target = (self::GOOS[$this->osFamily] ?? '') . '_' . (self::GOARCH[strtolower($this->machine)] ?? '');
        if (!in_array($target, $package['releasePlatforms'], true)) {
            throw new \RuntimeException(sprintf(
                'Unsupported platform %s/%s. Build from source (%s#install) and set DS_MCP_BINARY.',
                $this->osFamily,
                $this->machine,
                self::repositoryUrl($package),
            ));
        }

        return $target;
    }

    /** @param array{repository: array{url: string}} $package */
    private static function repositoryUrl(array $package): string
    {
        return preg_replace('/^git\+|\.git$/', '', $package['repository']['url']);
    }

    /** @param array{version: string, repository: array{url: string}} $package */
    private function fetch(array $package, string $target, string $cached): void
    {
        $tag = "v{$package['version']}";
        $release = self::repositoryUrl($package) . "/releases/download/{$tag}";
        $archive = self::NAME . "_{$tag}_{$target}" . ($this->windows() ? '.zip' : '.tar.gz');
        self::inTmpDir($cached, function (string $tmp) use ($release, $archive, $cached): void {
            $file = self::fetchAsset($release, $archive, $tmp);
            $exe = self::NAME . $this->exe();
            if ($this->windows()) {
                $zip = new \ZipArchive();
                if ($zip->open($file) !== true || !$zip->extractTo($tmp, $exe)) {
                    throw new \RuntimeException("Cannot unpack {$archive}");
                }
                $zip->close();
            } else {
                (new \PharData($file))->extractTo($tmp, $exe, true);
            }
            self::commit("{$tmp}/{$exe}", $cached);
        });
    }

    private function cacheRoot(): string
    {
        $xdg = getenv('XDG_CACHE_HOME');
        if (is_string($xdg) && $xdg !== '') {
            return $xdg;
        }
        [$var, $suffix] = match ($this->osFamily) {
            'Windows' => ['LOCALAPPDATA', ''],
            'Darwin' => ['HOME', '/Library/Caches'],
            default => ['HOME', '/.cache'],
        };
        $base = getenv($var);
        if (!is_string($base) || $base === '') {
            throw new \RuntimeException("Cannot locate a cache directory: neither XDG_CACHE_HOME nor {$var} is set");
        }

        return $base . $suffix;
    }

    private static function present(string $file): bool
    {
        return is_file($file) && filesize($file) > 0;
    }

    private static function place(string $cached, string $dest): void
    {
        $tmp = self::tmpBeside($dest);
        try {
            if (!@link($cached, $tmp) && !@copy($cached, $tmp)) {
                throw new \RuntimeException("Cannot link or copy {$cached} to {$tmp}: " . self::lastError());
            }
            self::commit($tmp, $dest);
        } finally {
            @unlink($tmp);
        }
    }

    private static function commit(string $tmp, string $dest): void
    {
        if (!@chmod($tmp, 0755) || !@rename($tmp, $dest)) {
            throw new \RuntimeException("Cannot move {$tmp} into place at {$dest}: " . self::lastError());
        }
    }

    private static function tmpBeside(string $file): string
    {
        $dir = dirname($file);
        if (!is_dir($dir) && !@mkdir($dir, 0755, true) && !is_dir($dir)) {
            throw new \RuntimeException("Cannot create {$dir}: " . self::lastError());
        }

        return "{$file}." . bin2hex(random_bytes(6)) . '.tmp';
    }

    private static function inTmpDir(string $beside, callable $fn): void
    {
        $tmp = self::tmpBeside($beside);
        if (!@mkdir($tmp, 0755)) {
            throw new \RuntimeException("Cannot create {$tmp}: " . self::lastError());
        }
        try {
            $fn($tmp);
        } finally {
            array_map('unlink', glob("{$tmp}/*") ?: []);
            @rmdir($tmp);
        }
    }

    private static function fetchAsset(string $release, string $asset, string $dir): string
    {
        self::download("{$release}/checksums.txt", "{$dir}/checksums.txt");
        $sums = (string) file_get_contents("{$dir}/checksums.txt");
        if (!preg_match('/^([0-9a-f]{64})\s+\*?' . preg_quote($asset, '/') . '$/m', $sums, $m)) {
            throw new \RuntimeException("{$asset} is not listed in {$release}/checksums.txt");
        }
        $file = "{$dir}/{$asset}";
        self::download("{$release}/{$asset}", $file);
        if (!hash_equals($m[1], hash_file('sha256', $file))) {
            throw new \RuntimeException("Checksum mismatch for {$asset} from {$release}");
        }

        return $file;
    }

    private static function download(string $url, string $file): void
    {
        $out = @fopen($file, 'wb');
        if ($out === false) {
            throw new \RuntimeException("Cannot write {$file}: " . self::lastError());
        }
        try {
            if (function_exists('curl_init')) {
                self::curl($url, $out);
            } else {
                self::stream($url, $out);
            }
        } finally {
            fclose($out);
        }
        clearstatcache(true, $file);
        if (filesize($file) === 0) {
            throw new \RuntimeException("Failed to download {$url}: empty response");
        }
    }

    /** @param resource $out */
    private static function curl(string $url, $out): void
    {
        $ch = curl_init($url);
        curl_setopt_array($ch, [
            CURLOPT_FILE => $out,
            CURLOPT_FOLLOWLOCATION => true,
            CURLOPT_FAILONERROR => true,
            CURLOPT_USERAGENT => self::NAME . '-composer',
            CURLOPT_CONNECTTIMEOUT => 30,
            CURLOPT_LOW_SPEED_LIMIT => 1024,
            CURLOPT_LOW_SPEED_TIME => 30,
        ]);
        if (curl_exec($ch) === false) {
            throw new \RuntimeException("Failed to download {$url}: " . curl_error($ch));
        }
    }

    /** @param resource $out */
    private static function stream(string $url, $out): void
    {
        $ctx = stream_context_create(['http' => [
            'follow_location' => 1,
            'user_agent' => self::NAME . '-composer',
            'timeout' => 30,
        ]]);
        $in = @fopen($url, 'rb', false, $ctx);
        if ($in === false) {
            throw new \RuntimeException("Failed to download {$url}: " . self::lastError());
        }
        try {
            if (stream_copy_to_stream($in, $out) === false) {
                throw new \RuntimeException("Failed to download {$url}: " . self::lastError());
            }
        } finally {
            fclose($in);
        }
    }

    private static function lastError(): string
    {
        return error_get_last()['message'] ?? 'unknown error';
    }
}

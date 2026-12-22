class DsMcp < Formula
  desc "Multi-engine data-source MCP server (MySQL, Postgres, SQLite, MSSQL, ClickHouse, MongoDB, Redis)"
  homepage "https://github.com/stubbedev/ds-mcp"
  version "__VERSION__"
  license "MIT"

  on_macos do
    on_arm do
      url "https://github.com/stubbedev/ds-mcp/releases/download/v__VERSION__/ds-mcp_v__VERSION___darwin_arm64.tar.gz"
      sha256 "__SHA256_darwin_arm64__"
    end
  end

  on_linux do
    if Hardware::CPU.arm?
      url "https://github.com/stubbedev/ds-mcp/releases/download/v__VERSION__/ds-mcp_v__VERSION___linux_arm64.tar.gz"
      sha256 "__SHA256_linux_arm64__"
    else
      url "https://github.com/stubbedev/ds-mcp/releases/download/v__VERSION__/ds-mcp_v__VERSION___linux_amd64.tar.gz"
      sha256 "__SHA256_linux_amd64__"
    end
  end

  def install
    bin.install "ds-mcp"
  end

  test do
    assert_match version.to_s, shell_output("#{bin}/ds-mcp --version")
  end
end

{
  perSystem = {
    inputs',
    lib,
    pkgs,
    self',
    ...
  }: {
    packages.default = (pkgs.buildGoModule.override {go = inputs'.devtools.packages.go;}) {
      pname = "ds-mcp";
      version = (lib.importJSON ../package.json).version;

      src = lib.fileset.toSource {
        root = ../.;
        fileset = lib.fileset.unions [
          ../go.mod
          ../go.sum
          ../main.go
          ../package.json
          ../internal
        ];
      };

      proxyVendor = true;
      vendorHash = "sha256-FqvpxYkB1EqwEMf82bjgWO2SklCMvi2yy2lymlDKJoU=";
      subPackages = ["."];
      ldflags = ["-s" "-w"];
      env.CGO_ENABLED = 0;

      # CI runs the tests in their own job on the same commit.
      doCheck = false;

      meta = {
        description = "Multi-engine data-source MCP server";
        homepage = "https://github.com/stubbedev/ds-mcp";
        license = lib.licenses.mit;
        mainProgram = "ds-mcp";
      };
    };

    checks.default = self'.packages.default;
  };
}

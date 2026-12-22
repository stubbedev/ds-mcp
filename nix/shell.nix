{
  perSystem = {
    pkgs,
    self',
    ...
  }: {
    devShells.default = pkgs.mkShell {
      inputsFrom = [self'.packages.default];

      packages = with pkgs; [
        gopls
        golangci-lint
        delve
        just
        git
        gh
        jq
        zip
        nodejs
        php
        actionlint
        shellcheck
      ];

      env = {
        CGO_ENABLED = 0;
        GOTOOLCHAIN = "local";
      };
    };

    formatter = pkgs.alejandra;
  };
}

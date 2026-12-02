{
  description = "wp-fast: an agent-friendly, LocalWP-style WordPress CLI and MCP server";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";

  outputs =
    { self, nixpkgs }:
    let
      systems = [
        "aarch64-darwin"
        "x86_64-darwin"
        "aarch64-linux"
        "x86_64-linux"
      ];
      forAllSystems = f: nixpkgs.lib.genAttrs systems (system: f nixpkgs.legacyPackages.${system});
    in
    {
      devShells = forAllSystems (pkgs: {
        default = pkgs.mkShell {
          packages = with pkgs; [
            # Go toolchain
            go
            gopls
            gotools # goimports, etc.
            golangci-lint
            delve
            gotestsum
            goreleaser
            nixfmt

            # Task runner + general utilities
            just
            jq
            git
            gh

            # WordPress runtime stack, used for integration tests and local dev.
            # wp-fast will manage its own per-site binaries; these are the reference versions.
            php84
            php84Packages.composer
            wp-cli
            mariadb
            caddy
            mailpit
          ];

          env = {
            CGO_ENABLED = "0";
          };

          shellHook = ''
            export GOPATH="$PWD/.direnv/go"
            export GOBIN="$GOPATH/bin"
            export PATH="$GOBIN:$PATH"
          '';
        };
      });

      formatter = forAllSystems (pkgs: pkgs.nixfmt);
    };
}

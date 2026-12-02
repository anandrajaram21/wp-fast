{
  description = "wpf: fast, agent-friendly local WordPress sites from the command line, with an MCP server";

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
      packages = forAllSystems (pkgs: {
        default = pkgs.buildGoModule {
          pname = "wpf";
          version = self.shortRev or self.dirtyShortRev or "dev";
          src = ./.;
          vendorHash = "sha256-9O7IXG0S9Ntb1sjTYSAjJcElQhsAD9h1W4Mb9s96C3s=";
          subPackages = [ "cmd/wpf" ];
          env.CGO_ENABLED = "0";
          ldflags = [
            "-s"
            "-w"
            "-X github.com/anandrajaram21/wp-fast/internal/buildinfo.Version=${
              self.shortRev or self.dirtyShortRev or "dev"
            }"
          ];
          doCheck = false; # tests need network/ports; run `just check` instead
          meta.mainProgram = "wpf";
        };
      });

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

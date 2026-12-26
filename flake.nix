{
  # furrow — `nix run github:akira-toriyama/furrow` or `nix profile install`.
  #
  # vendorHash pins the vendored go modules; when go.mod/go.sum change, run
  # `sh scripts/repin-vendorhash.sh` (= set it back to pkgs.lib.fakeHash, run
  # `nix build`, paste the hash nix prints ("got: sha256-..."), and refresh the
  # stamp below to the new go.sum's sha256).
  # The stamp is what lets CI catch a forgotten re-pin without running nix
  # (scripts/check-version-lockstep.sh compares it against the real go.sum —
  # #127 changed go.sum without re-pinning, and every nix build after it failed
  # on a hash mismatch until the audit that added this guard noticed).
  # It sees go.sum alone: moving flake.lock changed the hash too, go.sum as it
  # was (t-s6qr), so after a flake.lock move run the script with --force.
  #
  # go.sum sha256: e251d133a7ff33455be5fd6e97beccedf8183f73480c5440a4e9ea38e9bac89e
  description = "Clonable, git-native plain-text task tracker — an alternative to GitHub Projects/Issues (per-task JSON shards + markdown bodies)";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    flake-utils.url = "github:numtide/flake-utils";
  };

  outputs = { self, nixpkgs, flake-utils }:
    flake-utils.lib.eachDefaultSystem (system:
      let
        pkgs = import nixpkgs { inherit system; };
        # THE release pin: a flake has no tag info at eval time, so this is the one
        # version literal release-prep bumps. scripts/check-version-lockstep.sh
        # holds the pushed tag to it at release time and check-readme-parity.sh
        # holds README's pin to it, so `nix run/install` never reports a stale
        # version (audit F9).
        version = "11.0.0";
        # The nix store src has no .git, so version.Resolve's VCS-stamp fallback
        # finds nothing; stamp Commit explicitly from the flake's own revision
        # (dirtyRev when the tree is uncommitted) so `furrow version` isn't blank.
        rev = self.rev or self.dirtyRev or "unknown";
      in
      {
        packages.default = pkgs.buildGoModule {
          pname = "furrow";
          inherit version;
          src = ./.;
          vendorHash = "sha256-UWEhXoJLFO+XZhcNrsDQtVK+5sBQLC2PjmXrl4/7H0A=";
          ldflags = [
            "-s" "-w"
            "-X github.com/akira-toriyama/furrow/v11/internal/version.Version=${version}"
            "-X github.com/akira-toriyama/furrow/v11/internal/version.Commit=${rev}"
          ];
          subPackages = [ "cmd/furrow" ];
          meta = with pkgs.lib; {
            description = "Clonable, git-native plain-text task tracker — an alternative to GitHub Projects/Issues";
            homepage = "https://github.com/akira-toriyama/furrow";
            license = licenses.mit;
            mainProgram = "furrow";
          };
        };

        apps.default = flake-utils.lib.mkApp {
          drv = self.packages.${system}.default;
          name = "furrow";
        };

        devShells.default = pkgs.mkShell {
          # go (not a pinned go_1_xx): nixpkgs removed EOL go versions; go.mod's
          # 1.27.0 floor is met by the go of the nixpkgs flake.lock pins
          # (1.27.5), which also builds the package above (GOTOOLCHAIN=local).
          packages = [ pkgs.go pkgs.golangci-lint pkgs.goreleaser pkgs.git-cliff ];
        };
      });
}

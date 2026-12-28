{
  # furrow — `nix run github:akira-toriyama/furrow` or `nix profile install`.
  #
  # vendorHash pins the vendored go modules. After a change to go.mod or go.sum,
  # the first import of a package or the removal of its last one, run
  # `sh scripts/repin-vendorhash.sh`: it derives the hash with nix, and writes
  # it and the two stamps below.
  # The stamps let CI catch a forgotten re-pin without running nix: #127 changed
  # go.sum without one, and every nix build failed on a hash mismatch until an
  # audit noticed. The go.sum stamp alone does not see an import. `go mod vendor`
  # copies only the packages that are imported, so the first import of one whose
  # module go.sum already has changes the hash and not go.sum (#755 did it with
  # golang.org/x/text/unicode/norm). The modules.txt stamp sees that. The script's
  # --check, which the ci job runs, compares both.
  #
  # go.sum sha256: e251d133a7ff33455be5fd6e97beccedf8183f73480c5440a4e9ea38e9bac89e
  # vendor/modules.txt sha256: a76d5b00d47579fcf65bba952a637a709783663a01807afe7ceac6e15a342947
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

#!/bin/sh
# check-release-invariants.sh — pin the release-config invariants that YAML/shell
# cannot express, so a one-token regression can't ship SILENTLY (green CI, broken
# tag). furrow already asserts the release ARTIFACT SHAPE (check-release-artifacts
# .sh); this guards the release CONFIG/BEHAVIOR. Pure text-extraction — no
# goreleaser, no toolchain — so it always runs (unlike the artifact dry-run).
set -eu
cd "$(dirname "$0")/.."

fail=0
note() { printf 'check-release-invariants: %s\n' "$1" >&2; fail=1; }
# A line that is commented out does nothing, so it must not satisfy a check. In
# YAML, sh and nix alike a # at the start of a word opens a comment. Nix's other
# form, /* … */, is not seen.
uncommented() { sed -E 's/(^|[[:space:]])#.*//' "$1"; }

# (1) ldflags -X symbol path. The build stamps
# <module>/internal/version.{Version,Commit,Date} from THREE places
# (.goreleaser.yaml, build.sh, flake.nix). Go's `-X` does NOT warn on an unknown
# symbol, so if the package moves, a var is renamed, or one line's path is
# mistyped, that -X no-ops and the release / nix / install ships the var's
# default (Version="dev"). Assert (a) each config stamps each var through the
# whole path, (b) the path resolves to the REAL package+vars, which a grep of the
# configs alone can't see.
module="$(awk '/^module /{print $2; exit}' go.mod)"
verpkg="$module/internal/version"

# (1a) each config stamps each var, looked for as path and var TOGETHER: found
# apart, one line's wrong path hides behind the lines that are right. build.sh
# writes the path once, as PKG=…, so there the two halves are the PKG line
# (whole-line, or a longer path like internal/versionXX would match) and
# ${PKG}.<Var>=. flake.nix stamps Version+Commit only (nix has no commit-date
# input; Resolve backfills Date).
stamps() {
	uncommented "$1" | grep -qF -- "$2.$3=" || note "$1 does not stamp $3 via -X $2.$3= (path mistyped, package moved, or line dropped or commented out?)"
}
grep -qxF "PKG=$verpkg" build.sh || note "build.sh does not set PKG=$verpkg, the ldflags target path (package moved or path extended?)"
for v in Version Commit Date; do
	stamps .goreleaser.yaml "$verpkg" "$v"
	stamps build.sh "\${PKG}" "$v"
done
for v in Version Commit; do
	stamps flake.nix "$verpkg" "$v"
done

# (1b) that path resolves to a real package declaring the stamped vars, so a
# rename of EITHER side (config or code) is caught — the check a grep of the
# configs alone cannot make.
dir="internal/version"
if [ ! -d "$dir" ]; then
	note "ldflags target $verpkg has no package dir $dir/ (package moved — every -X would no-op)"
else
	grep -rqs '^package version' "$dir"/*.go || note "$dir/ does not declare 'package version'"
	for v in Version Commit Date; do
		grep -rqs "^[[:space:]]*$v = " "$dir"/*.go || note "$dir/ does not declare var $v (ldflags -X $verpkg.$v would no-op)"
	done
fi

# (2) GoReleaser publishes at tag time, NOT as a draft: a draft's assets are 404
# to anonymous clients while update-tap pushes the cask in the same run (cifail's
# 17-day brew-404 window). `draft: true` is a one-token regression that only
# surfaces after the tag ships.
grep -Eq '^[[:space:]]*draft:[[:space:]]*false' .goreleaser.yaml || note ".goreleaser.yaml release.draft must be explicitly false"
if grep -Eq '^[[:space:]]*draft:[[:space:]]*true' .goreleaser.yaml; then
	note ".goreleaser.yaml sets draft: true — assets 404 during the same-run tap push"
fi

# (3) release.yml renders its body with glyph's release-notes action and hands
# GoReleaser that action's file. The action owns the tag-time exits — 1
# (nothing release-worthy) and 3 (a wedge-escape tag's walk) publish a
# placeholder body instead of failing the already-tagged job — which a
# hand-rolled step loses (the one the action replaced failed the job on 3,
# leaving the tag without assets); a --release-notes naming any other file
# ships a body glyph never wrote.
grep -Eq '^[[:space:]]*uses: akira-toriyama/glyph/\.github/actions/release-notes@v[0-9]' .github/workflows/release.yml || note "release.yml no longer renders its body with glyph's release-notes action (the action is what turns glyph's exits 1 and 3 into a placeholder body instead of a failed tagged job)"
uncommented .github/workflows/release.yml | grep -qF -- '--release-notes ${{ steps.notes.outputs.file }}' || note "release.yml's GoReleaser no longer reads the release-notes action's file (--release-notes \${{ steps.notes.outputs.file }})"

# (4) sync-task-lane.yml downloads the provenance bundle by the name release.yml
# uploads it under. The two meet only once a release is out: with a name changed
# in one of them, no repo that raises its pin to that release can install furrow.
asset="$(uncommented .github/workflows/release.yml | sed -n 's/.*gh release upload "\$TAG" \([^ ]*\) .*/\1/p')"
if [ -z "$asset" ]; then
	note "release.yml no longer uploads the provenance bundle (gh release upload \"\$TAG\" <file> …), which sync-task-lane.yml installs from"
else
	uncommented .github/workflows/sync-task-lane.yml | grep -qF -- "\"\$base/$asset\"" || note "sync-task-lane.yml does not download $asset, the provenance bundle release.yml uploads"
fi

if [ "$fail" -ne 0 ]; then
	printf '  release-config invariants drifted — a regression here ships silently (green CI, broken tag).\n' >&2
	exit 1
fi
echo "ok — release-config invariants hold (ldflags path -> real package, draft:false, body from glyph's release-notes action, one name for the provenance bundle)"

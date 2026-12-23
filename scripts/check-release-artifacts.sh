#!/bin/sh
# check-release-artifacts.sh — assert that what GoReleaser actually produced in
# dist/ matches what release.yml is about to DO with it. Both v0.8.0 release
# defects were of exactly this shape: the config was schema-valid (`goreleaser
# check` passed) and the workflow was syntactically fine, but the artifact names
# on disk did not line up with the paths the next step fed to another tool. That
# is invisible until a tag is pushed — by which point GoReleaser has already
# published the draft and pushed the Homebrew cask, so the failure ships.
#
# This runs on every PR against a `--snapshot` build (build.yml) AND inside the
# real release (release.yml), so a config change is exercised before it is tagged.
#
# It also OWNS the version derivation (release.yml consumes it via GITHUB_OUTPUT),
# so the paths asserted here and the paths attested there cannot drift apart.
#
# Usage: sh scripts/check-release-artifacts.sh [dist-dir]
set -eu
cd "$(dirname "$0")/.."
dist="${1:-dist}"

[ -d "$dist" ] || { echo "✖ no such directory: $dist (run goreleaser first)" >&2; exit 1; }

# The platform set has ONE source: .goreleaser.yaml's goos × goarch. Everything
# below is derived from it (or from the archives on disk) and cross-checked, so
# adding a goarch cannot leave a platform unasserted here or unattested in
# release.yml — the two lists used to be hand-copied in three places, and a
# fifth platform would have shipped without an SBOM attestation while every
# guard stayed green. Pure text extraction, like check-version-lockstep.sh.
goos="$(sed -n 's/^[[:space:]]*goos:[[:space:]]*\[\(.*\)\].*/\1/p' .goreleaser.yaml | head -1 | tr ',' ' ')"
goarch="$(sed -n 's/^[[:space:]]*goarch:[[:space:]]*\[\(.*\)\].*/\1/p' .goreleaser.yaml | head -1 | tr ',' ' ')"
[ -n "$goos" ] && [ -n "$goarch" ] || { echo "✖ could not read goos/goarch from .goreleaser.yaml (expected the one-line \`goos: [a, b]\` form)" >&2; exit 1; }
expected=""
for os in $goos; do
  for arch in $goarch; do
    expected="$expected ${os}_${arch}"
  done
done

# The version as it appears IN THE FILENAMES — not from git. In a snapshot build
# it is something like 0.8.1-SNAPSHOT-abc1234; at release it is 0.8.0. Deriving it
# from an artifact that actually exists is the whole point: it is what makes the
# concrete paths below concrete.
f=""
for candidate in "$dist"/furrow_*_*_*.tar.gz; do
  [ -f "$candidate" ] && { f="$candidate"; break; }
done
[ -n "$f" ] || { echo "✖ no furrow_<version>_<os>_<arch>.tar.gz in $dist/ — did the build pipe run?" >&2; exit 1; }
v="${f#"$dist"/furrow_}"
v="${v%_*_*.tar.gz}"
echo "release artifacts: version=$v"

fail=0
note() { echo "✖ $*" >&2; fail=1; }

# ---------------------------------------------------------------------------
# 1. The archives on disk are EXACTLY the configured platform set, and every
#    path release.yml hands to the attest action resolves to a REAL file —
#    checked as the literal string, never a glob.
#
#    This is v0.8.0's first CRITICAL: the attest action glob-expands
#    `subject-path` but fs.stat()s `sbom-path` VERBATIM, so `dist/furrow_*_...json`
#    stat'd a filename containing a literal `*` and threw "SBOM file not found"
#    — after the cask was already pushed. Asserting the exact pair per platform is
#    what would have caught it on the PR.
# ---------------------------------------------------------------------------
actual=""
for a in "$dist"/furrow_"${v}"_*_*.tar.gz; do
  p="${a#"$dist"/furrow_"${v}"_}"
  actual="$actual ${p%.tar.gz}"
done
for platform in $actual; do
  case " $expected " in
    *" $platform "*) : ;;
    *) note "dist/ carries $platform, which .goreleaser.yaml does not configure (goos × goarch = $expected)" ;;
  esac
done

archives=""
for platform in $expected; do
  archive="furrow_${v}_${platform}.tar.gz"
  sbom="${archive}.spdx.sbom.json"
  archives="$archives $archive"

  [ -f "$dist/$archive" ] || note "attest subject-path does not exist: $dist/$archive"
  [ -f "$dist/$sbom" ]    || note "attest sbom-path does not exist: $dist/$sbom (sbom-path is NOT glob-expanded — it must be a concrete path)"

  # The SPDX version is load-bearing, not cosmetic: actions/attest derives the
  # attestation's predicateType FROM the document ("SPDX-2.3" ->
  # https://spdx.dev/Document/v2.3), and that predicate type is what the README
  # tells users to pass to `gh attestation verify`. If syft's output version
  # floats, the docs go quietly wrong.
  if [ -f "$dist/$sbom" ] && ! grep -q '"spdxVersion"[: ]*"SPDX-2.3"' "$dist/$sbom"; then
    note "$sbom is not SPDX-2.3 — attest would publish a different predicateType than the README documents"
  fi

  # release.yml attests one SBOM per platform, one step each (actions/attest
  # takes a single sbom-path per call). A platform with no such step ships
  # WITHOUT an SBOM attestation and nothing else would say so — release.yml
  # only runs at a tag.
  if ! grep -q "sbom-path: dist/furrow_\${{ steps.rel.outputs.version }}_${platform}.tar.gz.spdx.sbom.json" .github/workflows/release.yml; then
    note "release.yml has no 'Attest SBOM' step for $platform — add one (sbom-path: dist/furrow_\${{ steps.rel.outputs.version }}_${platform}.tar.gz.spdx.sbom.json)"
  fi
done
# …and no attest step for a platform that is no longer built (it would stat a
# missing file and fail the release after the cask was pushed).
attested_list="$(sed -n 's/^[[:space:]]*sbom-path: dist\/furrow_\${{ steps\.rel\.outputs\.version }}_\([a-z0-9]*_[a-z0-9]*\)\.tar\.gz\.spdx\.sbom\.json.*/\1/p' .github/workflows/release.yml)"
for attested in $attested_list; do
  case " $expected " in
    *" $attested "*) : ;;
    *) note "release.yml attests an SBOM for $attested, which .goreleaser.yaml no longer builds" ;;
  esac
done

# ---------------------------------------------------------------------------
# 2. checksums.txt must name each archive on EXACTLY ONE line, as a whole field.
#
#    This is v0.8.0's second CRITICAL: an SBOM's name EXTENDS its archive's name
#    (furrow_X_linux_amd64.tar.gz ⊂ furrow_X_linux_amd64.tar.gz.spdx.sbom.json),
#    so once GoReleaser started listing SBOMs in checksums.txt, the consumer's
#    substring `grep -F "  $file"` matched TWO lines and fed sha256sum a checksum
#    for a file it never downloaded — breaking `furrow` install in every repo
#    pinning the release. The consumer now matches on $2; assert the shape that
#    makes that correct.
# ---------------------------------------------------------------------------
sums="$dist/checksums.txt"
if [ ! -f "$sums" ]; then
  note "no $sums"
else
  for archive in $archives; do
    n="$(awk -v f="$archive" '$2 == f' "$sums" | wc -l | tr -d ' ')"
    [ "$n" = "1" ] || note "checksums.txt names $archive on $n line(s) as an exact field — want exactly 1"
  done
fi

# ---------------------------------------------------------------------------
# 3. The runner-native binary must actually CARRY the stamped version. Go's -X
#    silently no-ops on an unknown symbol path, so a moved or renamed version
#    package ships every artifact reporting "furrow dev" while this whole file
#    stays green — the filenames keep the version, the contents lose it.
#    Executing the binary is the only pre-tag check that can see that.
# ---------------------------------------------------------------------------
os="$(uname | tr '[:upper:]' '[:lower:]')"
case "$(uname -m)" in
  x86_64) arch=amd64 ;;
  aarch64|arm64) arch=arm64 ;;
  *) arch="" ;;
esac
native="$dist/furrow_${v}_${os}_${arch}.tar.gz"
if [ -n "$arch" ] && [ -f "$native" ]; then
  tmp="$(mktemp -d "${TMPDIR:-/tmp}/check-release-artifacts.XXXXXX")"
  if tar -xzf "$native" -C "$tmp" furrow 2>/dev/null; then
    got="$("$tmp/furrow" --version 2>/dev/null || true)"
    case "$got" in
      *"$v"*) : ;;
      *) note "the ${os}_${arch} binary reports ${got:-<no output>}, not version $v — ldflags -X no-op'd (version package moved/renamed?)" ;;
    esac
  else
    note "$native does not contain a top-level 'furrow' binary"
  fi
  rm -rf "$tmp"
else
  echo "note: no runner-native archive (${os}_${arch}) in $dist/ — binary version check skipped" >&2
fi

if [ "$fail" -ne 0 ]; then
  echo >&2
  echo "The release config produced artifacts that release.yml's next step cannot use." >&2
  echo "At a real tag this fails AFTER GoReleaser has published the draft and pushed" >&2
  echo "the Homebrew cask — i.e. it ships broken. Fix it here." >&2
  exit 1
fi

# release.yml consumes this instead of re-deriving the version itself, so the
# paths asserted above are literally the paths it attests.
if [ -n "${GITHUB_OUTPUT:-}" ]; then
  echo "version=$v" >> "$GITHUB_OUTPUT"
fi

n="$(echo "$expected" | wc -w | tr -d ' ')"
echo "ok — $n archives ($(echo "$expected" | tr -s ' ' | sed 's/^ //')) + $n SPDX-2.3 SBOMs, every attest path concrete and attested in release.yml, checksums.txt exact-field unique, native binary carries $v"

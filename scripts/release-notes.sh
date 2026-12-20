#!/bin/sh
# Print the release notes for a version: its CHANGELOG.md section, with
# repository paths made absolute at the version's tag (release pages do not
# resolve them): pictures to raw/, pages to blob/.
#
#   scripts/release-notes.sh 0.1.0 [OWNER/REPO]
#
# OWNER/REPO defaults to $GITHUB_REPOSITORY (set in GitHub Actions).
set -eu
cd "$(dirname "$0")/.."
ver=${1#v}
repo=${2:-${GITHUB_REPOSITORY:?give OWNER/REPO or set GITHUB_REPOSITORY}}
awk -v h="## [$ver]" '
  index($0, h) == 1 { on = 1; next }
  on && /^## \[/ { exit }
  on { print }
' CHANGELOG.md |
  sed -E "s#\]\((docs/[^)]*\.(png|jpg|gif|webp))\)#](https://github.com/$repo/raw/v$ver/\1)#g;
          s#\]\(((docs/)?[A-Za-z0-9_./-]+\.md(\#[^)]*)?)\)#](https://github.com/$repo/blob/v$ver/\1)#g" |
  sed '/./,$!d' > "${TMPDIR:-/tmp}/notes.$$"
if [ ! -s "${TMPDIR:-/tmp}/notes.$$" ]; then
  echo "no CHANGELOG.md section for $ver" >&2
  rm -f "${TMPDIR:-/tmp}/notes.$$"
  exit 1
fi
cat "${TMPDIR:-/tmp}/notes.$$"
rm -f "${TMPDIR:-/tmp}/notes.$$"

#!/bin/sh
# Builds the release the server installs from, as a directory and as an archive:
# the manifest, the page, one program per platform and the checksums. It needs
# Go 1.27 and curl. The marketplace builds its own from the same commit, see
# .github/workflows/release.yml.
#
# Usage: sh build.sh
set -eu
cd "$(dirname "$0")"

CORE=v0.1.0-beta.4
NAME=octoprint
OUT=release

# The module is built against the SDK of the release it is meant for.
if [ ! -d .core/sdk ]; then
	echo "fetching the SDK of prusa-connect $CORE"
	mkdir -p .core
	curl -fsSL "https://github.com/prusa3d/prusa-connect/archive/refs/tags/$CORE.tar.gz" |
		tar -xz -C .core --strip-components=1 --wildcards '*/sdk' '*/LICENSE'
fi

go vet ./...
go test ./...

rm -rf "$OUT"
mkdir -p "$OUT"
cp module.yaml LICENSE README.md CHANGELOG.md "$OUT"/
cp -R ui "$OUT"/ui

for platform in $(sed -n '/^platforms:/,/^$/s/^  - //p' module.yaml); do
	os=${platform%_*} arch=${platform#*_} suffix=
	[ "$os" = windows ] && suffix=.exe
	echo "building $platform"
	CGO_ENABLED=0 GOOS=$os GOARCH=$arch \
		go build -trimpath -ldflags '-s -w' -o "$OUT/${NAME}_$platform$suffix" .
done

if command -v sha256sum >/dev/null 2>&1; then sum=sha256sum; else sum='shasum -a 256'; fi
(
	cd "$OUT"
	find . -type f ! -name checksums.txt | sed 's|^\./||' | LC_ALL=C sort | while IFS= read -r file; do
		$sum "$file"
	done > checksums.txt
)

# The same as one file. The server installs from either. It refuses an archive
# with an entry for ./, so the files are named one by one.
version=$(sed -n 's/^version: //p' module.yaml)
archive=connect-octoprint-$version.tar.gz
(cd "$OUT" && tar -czf "../$archive" -- *)

echo "done: $OUT and $archive"

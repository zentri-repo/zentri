#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
#
# make release-dry-run: runs the real .goreleaser.yaml as a snapshot, signed
# with a throwaway key, then checks every artifact and installs from dist/ with
# deploy/install/install.sh. Nothing is pushed, tagged or published.
#
# It checks:
#   - five targets of zentri and zentri-server archives, with their files;
#   - each binary's GOOS, GOARCH, CGO_ENABLED=0 and build tags (go version -m),
#     and its stamped version;
#   - checksums.txt against every archive and SBOM, and its SSH signature;
#   - one SPDX SBOM per archive;
#   - the Homebrew cask (version, darwin checksums, zt, quarantine step);
#   - each zentri-server image's platform and `--version`;
#   - scripts/check-release-key.sh, which the release workflow runs;
#   - install.sh, latest and pinned, from dist/ served on 127.0.0.1.
#
# The images it loads are removed on exit; dist/ stays for inspection.
#
# Env: GORELEASER_VERSION and SYFT_VERSION (the Makefile pins both). Needs Go,
# Docker with buildx (linux/amd64 and linux/arm64), python3 and ssh-keygen.

set -eu

: "${GORELEASER_VERSION:?the Makefile sets GORELEASER_VERSION}"
: "${SYFT_VERSION:?the Makefile sets SYFT_VERSION}"

root=$(cd "$(dirname "$0")/.." && pwd)
cd "$root"
work=$(mktemp -d "${TMPDIR:-/tmp}/zentri-release-dry-run.XXXXXX")
server=
images=
cleanup() {
	if [ -n "$server" ]; then
		kill "$server" 2>/dev/null || true
		wait "$server" 2>/dev/null || true
	fi
	for image in $images; do
		docker image rm "$image" >/dev/null 2>&1 || true
	done
	rm -rf "$work"
}
trap cleanup EXIT

started=$(date +%s)
step() { printf '\n== %s\n' "$*"; }
die() {
	printf 'release-dry-run: %s\n' "$*" >&2
	exit 1
}

step "syft $SYFT_VERSION"
# CI puts the pinned syft on PATH. Elsewhere, go install builds it into
# bin/tools, checked against the Go checksum database.
if [ "$(syft version 2>/dev/null | awk '/^Version:/ { print $2 }')" != "${SYFT_VERSION#v}" ]; then
	tools=$root/bin/tools
	if [ "$(cat "$tools/syft.version" 2>/dev/null || true)" != "$SYFT_VERSION" ]; then
		mkdir -p "$tools"
		GOBIN=$tools go install "github.com/anchore/syft/cmd/syft@$SYFT_VERSION"
		printf '%s\n' "$SYFT_VERSION" >"$tools/syft.version"
	fi
	PATH=$tools:$PATH
	export PATH
fi
command -v syft

step "goreleaser $GORELEASER_VERSION snapshot"
ssh-keygen -q -t ed25519 -N '' -C release@zentri.dev -f "$work/release-key"
ZENTRI_RELEASE_SIGNING_KEY_FILE=$work/release-key HOMEBREW_TAP_TOKEN='' \
	go run "github.com/goreleaser/goreleaser/v2@$GORELEASER_VERSION" release --snapshot --clean --skip=notarize
images=$(python3 -c '
import json
for a in json.load(open("dist/artifacts.json")):
    if a["type"] == "Docker Image":
        print(a["name"])
')
version=$(python3 -c 'import json; print(json.load(open("dist/metadata.json"))["version"])')
tag=$(python3 -c 'import json; print(json.load(open("dist/metadata.json"))["tag"])')
echo "version $version, tag $tag"

step "archives, binaries, checksums, SBOMs, cask"
python3 - "$version" "$work/bins" <<'EOF'
import hashlib, json, os, re, subprocess, sys, tarfile, zipfile

version, bins = sys.argv[1], sys.argv[2]
targets = ["linux_amd64", "linux_arm64", "darwin_amd64", "darwin_arm64", "windows_amd64"]
grammar_tags = ["grammar_subset", "grammar_subset_javascript", "grammar_subset_typescript",
                "grammar_subset_tsx", "grammar_subset_python", "gotreesitter_no_copyleft"]
errors = []
def check(ok, msg):
    if not ok:
        errors.append(msg)

def sha256(path):
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for block in iter(lambda: f.read(1 << 20), b""):
            h.update(block)
    return h.hexdigest()

archives = []
for project in ["zentri", "zentri-server"]:
    for target in targets:
        goos, goarch = target.split("_")
        exe = project + (".exe" if goos == "windows" else "")
        name = f"{project}_{target}." + ("zip" if goos == "windows" else "tar.gz")
        path = os.path.join("dist", name)
        if not os.path.exists(path):
            errors.append(f"missing {name}")
            continue
        archives.append(name)
        out = os.path.join(bins, f"{project}_{target}")
        os.makedirs(out)
        if name.endswith(".zip"):
            with zipfile.ZipFile(path) as z:
                members = z.namelist()
                if exe in members:
                    z.extract(exe, out)
        else:
            with tarfile.open(path) as t:
                members = t.getnames()
                if exe in members:
                    t.extract(exe, out, filter="data")
        for want in [exe, "LICENSE", "NOTICE", "README.md"]:
            check(want in members, f"{name} lacks {want}")
        binary = os.path.join(out, exe)
        if not os.path.exists(binary):
            continue
        info = subprocess.run(["go", "version", "-m", binary], capture_output=True, text=True).stdout
        settings = dict(re.findall(r"^\s+build\s+(\S+?)=(.*)$", info, re.M))
        check(settings.get("GOOS") == goos, f"{name}: GOOS is {settings.get('GOOS')}")
        check(settings.get("GOARCH") == goarch, f"{name}: GOARCH is {settings.get('GOARCH')}")
        check(settings.get("CGO_ENABLED") == "0", f"{name}: CGO_ENABLED is {settings.get('CGO_ENABLED')}")
        # -trimpath keeps -ldflags out of the build info, so look for the
        # stamped version in the binary itself.
        with open(binary, "rb") as f:
            check(version.encode() in f.read(), f"{name}: version {version} is not stamped")
        if project == "zentri":
            tags = settings.get("-tags", "").split(",")
            check(sorted(tags) == sorted(grammar_tags), f"{name}: build tags are {tags}")
print(f"{len(archives)} archives, {len(archives)} binaries checked")

# Every archive and its SBOM is listed, and every listed file matches.
sums = {}
with open("dist/checksums.txt") as f:
    for line in f:
        digest, file = line.split()
        sums[file] = digest
for name in archives:
    sbom = name + ".sbom.json"
    for file in (name, sbom):
        check(file in sums, f"checksums.txt lacks {file}")
    try:
        with open(os.path.join("dist", sbom)) as f:
            doc = json.load(f)
        check(doc.get("spdxVersion", "").startswith("SPDX-"), f"{sbom} is not SPDX JSON")
        check(len(doc.get("packages", [])) > 0, f"{sbom} lists no packages")
    except FileNotFoundError:
        errors.append(f"missing {sbom}")
for file, digest in sums.items():
    path = os.path.join("dist", file)
    check(os.path.exists(path) and sha256(path) == digest, f"checksums.txt is wrong for {file}")
print(f"{len(sums)} checksums and {len(archives)} SBOMs checked")

with open("dist/homebrew/Casks/zentri.rb") as f:
    cask = f.read()
check(f'version "{version}"' in cask, "cask has the wrong version")
for target in ["darwin_amd64", "darwin_arm64", "linux_amd64", "linux_arm64"]:
    name = f"zentri_{target}.tar.gz"
    check(f'sha256 "{sums.get(name)}"' in cask, f"cask lacks the checksum of {name}")
check('binary "zentri"\n' in cask, "cask does not install zentri")
check('binary "zentri", target: "zt"' in cask, "cask does not install zt")
check('"com.apple.quarantine"' in cask, "cask lacks the quarantine step")
print("cask checked")

if errors:
    print("\n".join("FAIL " + e for e in errors), file=sys.stderr)
    sys.exit(1)
EOF

step "signature"
printf 'release@zentri.dev namespaces="zentri-release" %s\n' "$(cut -d ' ' -f 1,2 "$work/release-key.pub")" >"$work/allowed_signers"
ssh-keygen -Y verify -f "$work/allowed_signers" -I release@zentri.dev -n zentri-release \
	-s dist/checksums.txt.sig <dist/checksums.txt
{
	cat dist/checksums.txt
	echo "0000000000000000000000000000000000000000000000000000000000000000  extra"
} >"$work/tampered.txt"
if ssh-keygen -Y verify -f "$work/allowed_signers" -I release@zentri.dev -n zentri-release \
	-s dist/checksums.txt.sig <"$work/tampered.txt" >/dev/null 2>&1; then
	die "the signature also verifies a changed checksums.txt"
fi
echo "a changed checksums.txt is rejected"

step "images"
[ "$(printf '%s\n' "$images" | grep -c .)" -ge 2 ] || die "expected an amd64 and an arm64 image, got: $images"
for image in $images; do
	arch=${image##*-}
	platform=$(docker image inspect -f '{{.Os}}/{{.Architecture}}' "$image")
	[ "$platform" = "linux/$arch" ] || die "$image is $platform"
	out=$(docker run --rm --platform "linux/$arch" "$image" --version)
	case $out in
	"zentri-server $version "*"linux/$arch)") echo "$image: $out" ;;
	*) die "$image --version printed: $out" ;;
	esac
done

step "release key check"
mkdir "$work/installers"
key=$(cat "$work/release-key.pub")
sed "s|^release_key=.*|release_key='$key'|" deploy/install/install.sh >"$work/installers/install.sh"
sed "s|^\$ReleaseKey = .*|\$ReleaseKey = '$key'|" deploy/install/install.ps1 >"$work/installers/install.ps1"
sh scripts/check-release-key.sh "$work/release-key" "$work/installers"
if sh scripts/check-release-key.sh "$work/release-key" >/dev/null 2>&1; then
	die "check-release-key.sh accepted the installers' placeholder key"
fi
echo "the placeholder key in deploy/install is refused"

step "install.sh from dist/"
mkdir -p "$work/www/releases/download" "$work/www/releases/latest"
ln -s "$root/dist" "$work/www/releases/download/$tag"
ln -s "../download/$tag" "$work/www/releases/latest/download"
python3 -u -m http.server 0 --bind 127.0.0.1 --directory "$work/www" >"$work/server.log" 2>&1 &
server=$!
port=
i=0
while [ -z "$port" ] && [ "$i" -lt 100 ]; do
	port=$(sed -n 's/.* port \([0-9][0-9]*\).*/\1/p' "$work/server.log" | head -n 1)
	[ -n "$port" ] || sleep 0.1
	i=$((i + 1))
done
[ -n "$port" ] || die "the release server did not start: $(cat "$work/server.log")"
for pin in '' "$tag"; do
	rm -rf "${work:?}/home"
	mkdir -p "$work/home"
	HOME=$work/home ZENTRI_DOWNLOAD_URL=http://127.0.0.1:$port/releases ZENTRI_VERSION=$pin \
		ZENTRI_INSTALL_DIR=$work/home/bin sh "$work/installers/install.sh"
	for name in zentri zt; do
		out=$("$work/home/bin/$name" --version)
		case $out in
		"zentri $version "*) ;; # zt is the same binary
		*) die "$name --version printed: $out" ;;
		esac
	done
done
echo "installed and ran zentri and zt $version, latest and pinned to $tag"

printf '\nrelease-dry-run: ok in %ss; artifacts in dist/, nothing published\n' "$(($(date +%s) - started))"

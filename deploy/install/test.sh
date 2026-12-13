#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
#
# Tests install.sh, and install.ps1 when pwsh is on PATH, against fake
# releases served from 127.0.0.1. Each run makes a fresh release key and a
# stranger's key with ssh-keygen; neither is stored. Each fake archive holds a
# zentri that is a shell script printing its target, so every target runs on
# any host, and a stub uname picks the target.
#
#   sh deploy/install/test.sh
#
# Set ZENTRI_TEST_REQUIRE_PWSH=1 to fail, not skip, when pwsh is missing (CI).
# Needs python3, ssh-keygen (OpenSSH 8.1 or later), curl, tar and gzip.

set -eu
umask 022

here=$(cd "$(dirname "$0")" && pwd)
root=$(mktemp -d "${TMPDIR:-/tmp}/zentri-install-test.XXXXXX")
server=
cleanup() {
	if [ -n "$server" ]; then
		kill "$server" 2>/dev/null || true
		wait "$server" 2>/dev/null || true
	fi
	rm -rf "$root"
}
trap cleanup EXIT

failures=0
passes=0
case_failed=0
fail() {
	printf 'FAIL %s: %s\n' "$case_name" "$*" >&2
	failures=$((failures + 1))
	case_failed=1
}
# passed counts the case unless one of its checks failed.
passed() {
	[ "$case_failed" -eq 1 ] || passes=$((passes + 1))
}

sha256() {
	if command -v sha256sum >/dev/null 2>&1; then sha256sum "$@"; else shasum -a 256 "$@"; fi
}

tag=v9.9.9
targets='linux_amd64 linux_arm64 darwin_amd64 darwin_arm64'

ssh-keygen -q -t ed25519 -N '' -C release@zentri.dev -f "$root/release-key"
ssh-keygen -q -t ed25519 -N '' -C someone@example.com -f "$root/other-key"

# make_release NAME KEY builds www/NAME/releases/{download/v9.9.9,latest/download}
# the way GitHub serves them, with checksums.txt signed by KEY.
make_release() {
	rel=$root/www/$1/releases/download/$tag
	mkdir -p "$rel" "$root/www/$1/releases/latest"
	for t in $targets; do
		mkdir "$root/pkg"
		printf '#!/bin/sh\necho "zentri 9.9.9 (fake %s)"\n' "$t" >"$root/pkg/zentri"
		chmod 755 "$root/pkg/zentri"
		printf 'license\n' >"$root/pkg/LICENSE"
		tar -czf "$rel/zentri_$t.tar.gz" -C "$root/pkg" zentri LICENSE
		rm -rf "$root/pkg"
	done
	python3 - "$rel/zentri_windows_amd64.zip" <<-'EOF'
		import sys, zipfile
		with zipfile.ZipFile(sys.argv[1], "w") as z:
		    z.writestr("zentri.exe", "fake windows build\n")
	EOF
	(cd "$rel" && sha256 zentri_*.tar.gz zentri_*.zip >checksums.txt)
	ssh-keygen -q -Y sign -f "$2" -n zentri-release "$rel/checksums.txt"
	ln -s ../download/$tag "$root/www/$1/releases/latest/download"
}

make_release good "$root/release-key"

# An attacker who controls the download server but not the key.
make_release bad-archive "$root/release-key"
printf 'x' >>"$root/www/bad-archive/releases/download/$tag/zentri_linux_amd64.tar.gz"

make_release bad-checksums "$root/release-key"
d=$root/www/bad-checksums/releases/download/$tag
printf 'x' >>"$d/zentri_linux_amd64.tar.gz"
new=$(cd "$d" && sha256 zentri_linux_amd64.tar.gz)
grep -v ' zentri_linux_amd64.tar.gz$' "$d/checksums.txt" >"$d/sums.tmp"
printf '%s\n' "$new" >>"$d/sums.tmp"
mv "$d/sums.tmp" "$d/checksums.txt"

make_release wrong-key "$root/other-key"

make_release no-sig "$root/release-key"
rm "$root/www/no-sig/releases/download/$tag/checksums.txt.sig"

make_release no-entry "$root/release-key"
d=$root/www/no-entry/releases/download/$tag
grep -v ' zentri_linux_amd64.tar.gz$' "$d/checksums.txt" >"$d/sums.tmp"
mv "$d/sums.tmp" "$d/checksums.txt"
rm "$d/checksums.txt.sig"
ssh-keygen -q -Y sign -f "$root/release-key" -n zentri-release "$d/checksums.txt"

python3 -u -m http.server 0 --bind 127.0.0.1 --directory "$root/www" >"$root/server.log" 2>&1 &
server=$!
port=
i=0
while [ -z "$port" ] && [ "$i" -lt 100 ]; do
	port=$(sed -n 's/.* port \([0-9][0-9]*\).*/\1/p' "$root/server.log" | head -n 1)
	[ -n "$port" ] || sleep 0.1
	i=$((i + 1))
done
[ -n "$port" ] || {
	cat "$root/server.log" >&2
	echo "the fake release server did not start" >&2
	exit 1
}
url=http://127.0.0.1:$port

# The installers under test, with the test release key in place of the
# placeholder. Each must hold exactly one key line, and the same one.
key=$(cat "$root/release-key.pub")
sh_key=$(sed -n "s/^release_key='\(.*\)'$/\1/p" "$here/install.sh")
ps_key=$(sed -n "s/^\$ReleaseKey = '\(.*\)'$/\1/p" "$here/install.ps1")
[ "$(grep -c '^release_key=' "$here/install.sh")" = 1 ] || {
	echo "install.sh must have exactly one release_key line" >&2
	exit 1
}
[ "$sh_key" = "$ps_key" ] || {
	echo "install.sh and install.ps1 embed different release keys" >&2
	exit 1
}
sed "s|^release_key=.*|release_key='$key'|" "$here/install.sh" >"$root/install.sh"
sed "s|^\$ReleaseKey = .*|\$ReleaseKey = '$key'|" "$here/install.ps1" >"$root/install.ps1"
# Copies that still trust the placeholder, for the guard against a release
# made before the key ceremony.
placeholder='ssh-ed25519 REPLACE_WITH_THE_RELEASE_PUBLIC_KEY release@zentri.dev'
sed "s|^release_key=.*|release_key='$placeholder'|" "$here/install.sh" >"$root/install-placeholder.sh"
sed "s|^\$ReleaseKey = .*|\$ReleaseKey = '$placeholder'|" "$here/install.ps1" >"$root/install-placeholder.ps1"

stubs=$root/stubs
mkdir -p "$stubs"
cat >"$stubs/uname" <<'EOF'
#!/bin/sh
case ${1:-} in
-s) echo "${STUB_UNAME_S:-Linux}" ;;
-m) echo "${STUB_UNAME_M:-x86_64}" ;;
*) echo "${STUB_UNAME_S:-Linux}" ;;
esac
EOF
cat >"$stubs/sysctl" <<'EOF'
#!/bin/sh
echo "${STUB_ROSETTA:-0}"
EOF
chmod 755 "$stubs/uname" "$stubs/sysctl"

# A PATH with the tools install.sh uses, minus ssh-keygen.
nokeygen=$root/nokeygen
mkdir -p "$nokeygen"
for t in awk cat chmod cp curl cut gzip ln mkdir mktemp mv rm sed sha256sum shasum openssl tar; do
	p=$(command -v "$t" 2>/dev/null) && ln -s "$p" "$nokeygen/$t"
done
cp "$stubs/uname" "$stubs/sysctl" "$nokeygen/"

# run CASE [VAR=value ...]: runs install.sh with a clean environment, a fresh
# HOME, and the stubs first on PATH. Sets out, status, and bindir.
run() {
	case_name=$1
	case_failed=0
	shift
	home=$root/home/$case_name
	mkdir -p "$home"
	bindir=$home/.local/bin
	status=0
	out=$(env -i HOME="$home" PATH="$stubs:$PATH" TMPDIR="$root" "$@" sh "${INSTALLER:-$root/install.sh}" 2>&1) || status=$?
}

expect_ok() {
	if [ "$status" -ne 0 ]; then
		fail "exit $status, want 0; output:"
		printf '%s\n' "$out" >&2
		return
	fi
	for want in "$@"; do
		case $out in
		*"$want"*) ;;
		*) fail "output lacks \"$want\"; output: $out" ;;
		esac
	done
	passed
}

expect_fail() {
	if [ "$status" -eq 0 ]; then
		fail "exit 0, want a failure; output: $out"
		return
	fi
	case $out in
	*"$1"*) ;;
	*) fail "output lacks \"$1\"; output: $out" ;;
	esac
	if [ -e "$bindir/zentri" ] || [ -e "$bindir/zt" ]; then
		fail "installed zentri although a check failed"
	fi
	passed
}

good=$url/good/releases

run latest ZENTRI_DOWNLOAD_URL="$good"
expect_ok "zentri 9.9.9 (fake linux_amd64)" "signature and SHA-256 checked" "is not on your PATH" "zt doctor"
[ -x "$bindir/zentri" ] || fail "no executable $bindir/zentri"
[ "$(readlink "$bindir/zt")" = zentri ] || fail "zt is not a symlink to zentri"
[ "$("$bindir/zt" --version)" = "zentri 9.9.9 (fake linux_amd64)" ] || fail "zt does not run zentri"

# The PATH advice names the file that a new terminal of the person's shell reads.
run zsh ZENTRI_DOWNLOAD_URL="$good" SHELL=/bin/zsh STUB_UNAME_S=Darwin STUB_UNAME_M=arm64
expect_ok '>> ~/.zshrc' "zt quickstart"
run bash-linux ZENTRI_DOWNLOAD_URL="$good" SHELL=/usr/bin/bash
expect_ok '>> ~/.bashrc'
run bash-darwin ZENTRI_DOWNLOAD_URL="$good" SHELL=/bin/bash STUB_UNAME_S=Darwin STUB_UNAME_M=arm64
expect_ok '>> ~/.bash_profile'
run fish ZENTRI_DOWNLOAD_URL="$good" SHELL=/usr/bin/fish
expect_ok "fish_add_path \"$root/home/fish/.local/bin\""
run other-shell ZENTRI_DOWNLOAD_URL="$good" SHELL=/bin/sh
expect_ok '>> ~/.profile'

run pinned-arm64 ZENTRI_DOWNLOAD_URL="$good" ZENTRI_VERSION=$tag STUB_UNAME_M=aarch64 \
	ZENTRI_INSTALL_DIR="$root/home/pinned-arm64/tools"
expect_ok "zentri 9.9.9 (fake linux_arm64)" "downloading $tag for linux/arm64"
[ -x "$root/home/pinned-arm64/tools/zentri" ] || fail "ZENTRI_INSTALL_DIR was not used"

run on-path ZENTRI_DOWNLOAD_URL="$good" ZENTRI_INSTALL_DIR="$stubs"
expect_ok "zentri 9.9.9"
case $out in *"not on your PATH"*) fail "asked to add a directory already on PATH" ;; esac
rm -f "$stubs/zentri" "$stubs/zt"

run darwin-rosetta ZENTRI_DOWNLOAD_URL="$good" STUB_UNAME_S=Darwin STUB_UNAME_M=x86_64 STUB_ROSETTA=1
expect_ok "zentri 9.9.9 (fake darwin_arm64)"

run darwin-intel ZENTRI_DOWNLOAD_URL="$good" STUB_UNAME_S=Darwin STUB_UNAME_M=x86_64
expect_ok "zentri 9.9.9 (fake darwin_amd64)"

bindir=$root/home/upgrade/.local/bin
mkdir -p "$bindir"
printf '#!/bin/sh\necho old\n' >"$bindir/zentri"
chmod 755 "$bindir/zentri"
run upgrade ZENTRI_DOWNLOAD_URL="$good"
expect_ok "zentri 9.9.9 (fake linux_amd64)"
run upgrade ZENTRI_DOWNLOAD_URL="$good"
expect_ok "zentri 9.9.9 (fake linux_amd64)"
left=$(cd "$bindir" && find . -mindepth 1 | sort | tr '\n' ' ')
[ "$left" = "./zentri ./zt " ] || fail "a rerun left files behind: $left"

run bad-archive ZENTRI_DOWNLOAD_URL="$url/bad-archive/releases"
expect_fail "SHA-256 of zentri_linux_amd64.tar.gz is"

run bad-checksums ZENTRI_DOWNLOAD_URL="$url/bad-checksums/releases"
expect_fail "not signed by the Zentri release key"

run wrong-key ZENTRI_DOWNLOAD_URL="$url/wrong-key/releases"
expect_fail "not signed by the Zentri release key"

run no-sig ZENTRI_DOWNLOAD_URL="$url/no-sig/releases"
expect_fail "download failed: $url/no-sig/releases/latest/download/checksums.txt.sig"

run no-entry ZENTRI_DOWNLOAD_URL="$url/no-entry/releases"
expect_fail "checksums.txt has no entry for zentri_linux_amd64.tar.gz"

run unknown-version ZENTRI_DOWNLOAD_URL="$good" ZENTRI_VERSION=v0.0.1
expect_fail "download failed"

case_name=no-ssh-keygen
case_failed=0
home=$root/home/$case_name
mkdir -p "$home"
bindir=$home/.local/bin
status=0
out=$(env -i HOME="$home" PATH="$nokeygen" TMPDIR="$root" ZENTRI_DOWNLOAD_URL="$good" /bin/sh "$root/install.sh" 2>&1) || status=$?
expect_fail "needs ssh-keygen"

INSTALLER=$root/install-placeholder.sh run placeholder-key ZENTRI_DOWNLOAD_URL="$good"
expect_fail "no release signing key yet"

run freebsd ZENTRI_DOWNLOAD_URL="$good" STUB_UNAME_S=FreeBSD
expect_fail "no Zentri build for FreeBSD"

run windows-shell ZENTRI_DOWNLOAD_URL="$good" STUB_UNAME_S=MINGW64_NT-10.0
expect_fail "install.ps1"

run riscv ZENTRI_DOWNLOAD_URL="$good" STUB_UNAME_M=riscv64
expect_fail "no Zentri build for riscv64"

run version-path ZENTRI_DOWNLOAD_URL="$good" ZENTRI_VERSION=v1/../../evil
expect_fail "ZENTRI_VERSION must look like v0.1.0"

run version-word ZENTRI_DOWNLOAD_URL="$good" ZENTRI_VERSION=latest
expect_fail "ZENTRI_VERSION must look like v0.1.0"

run plain-http ZENTRI_DOWNLOAD_URL=http://example.com/releases
expect_fail "must start with https://"

if command -v pwsh >/dev/null 2>&1; then
	# install.ps1 picks the host's own target; the fake zentri runs anywhere.
	case $(uname -s) in Darwin) os=darwin ;; *) os=linux ;; esac
	case $(uname -m) in arm64 | aarch64) arch=arm64 ;; *) arch=amd64 ;; esac
	pwsh_run() {
		case_name=$1
		case_failed=0
		shift
		home=$root/home/$case_name
		mkdir -p "$home"
		bindir=$home/.local/bin
		status=0
		out=$(env -i HOME="$home" PATH="$PATH" TMPDIR="$root" "$@" pwsh -NoLogo -NoProfile -NonInteractive -File "${PS_INSTALLER:-$root/install.ps1}" 2>&1) || status=$?
	}
	pwsh_run ps-latest ZENTRI_DOWNLOAD_URL="$good"
	expect_ok "zentri 9.9.9 (fake ${os}_$arch)" "signature and SHA-256 checked" "zt doctor"
	[ "$("$bindir/zt" --version 2>&1)" = "zentri 9.9.9 (fake ${os}_$arch)" ] || fail "zt does not run zentri"
	pwsh_run ps-pinned ZENTRI_DOWNLOAD_URL="$good" ZENTRI_VERSION=$tag
	expect_ok "zentri 9.9.9 (fake ${os}_$arch)"
	pwsh_run ps-rerun ZENTRI_DOWNLOAD_URL="$good"
	pwsh_run ps-rerun ZENTRI_DOWNLOAD_URL="$good"
	expect_ok "zentri 9.9.9"
	if [ "$os" = linux ] && [ "$arch" = amd64 ]; then
		pwsh_run ps-bad-archive ZENTRI_DOWNLOAD_URL="$url/bad-archive/releases"
		expect_fail "SHA-256 of zentri_linux_amd64.tar.gz is"
	fi
	pwsh_run ps-bad-checksums ZENTRI_DOWNLOAD_URL="$url/bad-checksums/releases"
	expect_fail "not signed by the Zentri release key"
	pwsh_run ps-wrong-key ZENTRI_DOWNLOAD_URL="$url/wrong-key/releases"
	expect_fail "not signed by the Zentri release key"
	pwsh_run ps-no-sig ZENTRI_DOWNLOAD_URL="$url/no-sig/releases"
	expect_fail "download failed"
	PS_INSTALLER=$root/install-placeholder.ps1 pwsh_run ps-placeholder-key ZENTRI_DOWNLOAD_URL="$good"
	expect_fail "no release signing key yet"
	pwsh_run ps-version ZENTRI_DOWNLOAD_URL="$good" ZENTRI_VERSION='v1/../evil'
	expect_fail "ZENTRI_VERSION must look like v0.1.0"
	pwsh_run ps-plain-http ZENTRI_DOWNLOAD_URL=http://example.com/releases
	expect_fail "must start with https://"
elif [ -n "${ZENTRI_TEST_REQUIRE_PWSH:-}" ]; then
	echo "install-test: pwsh not found, and ZENTRI_TEST_REQUIRE_PWSH is set" >&2
	exit 1
else
	echo "install-test: pwsh not found; install.ps1 was not tested"
fi

if [ "$failures" -ne 0 ]; then
	echo "install-test: $failures failed, $passes passed" >&2
	exit 1
fi
echo "install-test: $passes cases passed"

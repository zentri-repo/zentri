#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
#
# Smoke test for zt-paste. Each case runs it with a clean environment and a
# PATH that holds only stub zt, tmux, uname, osascript, wl-paste, and xclip
# plus the few real tools it needs, so no real clipboard, tmux server, or
# network is touched. Runs on macOS and Linux: `sh integrations/terminal/test.sh`.

set -eu
umask 022

here=$(cd "$(dirname "$0")" && pwd)
script=$here/zt-paste
root=$(mktemp -d "${TMPDIR:-/tmp}/zt-paste-test.XXXXXX")
trap 'rm -rf "$root"' EXIT
bin=$root/bin
mkdir -p "$bin" "$root/tmp" "$root/uploads"

for t in cat cp cut date grep ls mktemp rm sed tail; do
	ln -s "$(command -v "$t")" "$bin/$t"
done

stub() {
	{
		printf '#!/bin/sh\n'
		cat
	} >"$bin/$1"
	chmod +x "$bin/$1"
}

# The image bytes hold shell syntax, so running them would leave $root/pwned.
stub uname <<'EOF'
printf '%s\n' "${STUB_UNAME:-Linux}"
EOF

stub osascript <<'EOF'
for a; do last=$a; done
case ${STUB_CLIP:-} in
png) printf 'mac-png $(touch "$STUB_ROOT/pwned")' >"$last"; echo ok ;;
*) echo none ;;
esac
EOF

stub xclip <<'EOF'
case "$*" in
*TARGETS*) [ "${STUB_CLIP:-}" = png ] || { echo 'Error: target TARGETS not available' >&2; exit 1; }
	printf 'TARGETS\nimage/png\n' ;;
*image/png*) printf 'x11-png `touch "$STUB_ROOT/pwned"`' ;;
esac
EOF

stub wl-paste <<'EOF'
case "$*" in
*--list-types*) [ "${STUB_CLIP:-}" = png ] || { echo 'No selection' >&2; exit 1; }
	printf 'image/png\ntext/plain\n' ;;
*image/png*) printf 'wayland-png' ;;
esac
EOF

stub tmux <<'EOF'
printf '%s\n' "$*" >"$STUB_ROOT/tmux.args"
[ -n "${STUB_TMUX_SID:-}" ] || { echo 'unknown variable: ZENTRI_SESSION_ID' >&2; exit 1; }
echo "ZENTRI_SESSION_ID=$STUB_TMUX_SID"
EOF

# zt upload copies the file, as the real one does, and records what it saw.
stub zt <<'EOF'
[ "$1" = upload ] || exit 2
shift
printf '%s\n' "$@" >"$STUB_ROOT/zt.args"
ls -l "$1" | cut -c1-10 >"$STUB_ROOT/zt.mode"
if [ -n "${STUB_ZT_FAIL:-}" ]; then
	printf 'warming up\n%s\n\n' "$STUB_ZT_FAIL" >&2
	exit 1
fi
if [ -n "${STUB_ZT_PRINT:-}" ]; then
	printf '%s\n' "$STUB_ZT_PRINT"
	exit 0
fi
dst=$STUB_ROOT/uploads/${1##*/}
cp "$1" "$dst"
printf '%s\n' "$dst"
EOF

fails=0
status=0
out=
err=

# run VAR=value... executes zt-paste with only those variables set.
run() {
	rm -f "$root/zt.args" "$root/zt.mode" "$root/tmux.args" "$root/uploads"/*
	set +e
	out=$(/usr/bin/env -i PATH="$bin" TMPDIR="$root/tmp" STUB_ROOT="$root" "$@" "$script" 2>"$root/stderr")
	status=$?
	set -e
	err=$(cat "$root/stderr")
}

fail() {
	printf 'FAIL %s: %s\n' "$name" "$1"
	fails=$((fails + 1))
}

# expect_ok checks a run that uploaded an image with the given bytes.
expect_ok() {
	[ "$status" -eq 0 ] || fail "exit $status, stderr: $err"
	[ -z "$err" ] || fail "stderr not empty: $err"
	case $out in
	"$root"/uploads/clipboard-*.png) ;;
	*) fail "stdout is not the uploaded path: $out" ;;
	esac
	[ -f "$out" ] && [ "$(cat "$out")" = "$1" ] || fail "uploaded bytes differ"
	[ "$(cat "$root/zt.mode")" = "-rw-------" ] || fail "temp file mode $(cat "$root/zt.mode"), want -rw-------"
}

# expect_err checks a failed run and its one stderr line.
expect_err() {
	[ "$status" -eq 1 ] || fail "exit $status, want 1"
	[ -z "$out" ] || fail "stdout not empty: $out"
	[ "$err" = "zt-paste: $1" ] || fail "stderr: $err"
}

expect_session() {
	if [ -z "$1" ]; then
		! grep -q -- '--session' "$root/zt.args" || fail "zt got a --session flag: $(cat "$root/zt.args")"
	else
		grep -qx -- "--session=$1" "$root/zt.args" || fail "zt args: $(cat "$root/zt.args"), want --session=$1"
	fi
}

check() {
	[ ! -e "$root/pwned" ] || fail "clipboard data ran as shell"
	[ -z "$(ls -A "$root/tmp")" ] || fail "temp files left: $(ls -A "$root/tmp")"
	rm -rf "${root:?}/tmp/"*
	printf '%s %s\n' "$([ "$fails" -eq "$before" ] && echo ok || echo FAIL)" "$name"
}

case_() {
	name=$1
	before=$fails
}

# shellcheck disable=SC2016 # the bytes must stay unexpanded
mac_png='mac-png $(touch "$STUB_ROOT/pwned")'
# shellcheck disable=SC2016
x11_png='x11-png `touch "$STUB_ROOT/pwned"`'

case_ "macOS, session from the pane's tmux session wins over the environment"
run STUB_UNAME=Darwin STUB_CLIP=png TMUX_PANE=%7 STUB_TMUX_SID=sid-tmux ZENTRI_SESSION_ID=sid-env
expect_ok "$mac_png"
expect_session sid-tmux
grep -q -- '-t %7 ZENTRI_SESSION_ID' "$root/tmux.args" || fail "tmux args: $(cat "$root/tmux.args")"
check

case_ "tmux session without a Zentri session falls back to ZENTRI_SESSION_ID"
run STUB_UNAME=Darwin STUB_CLIP=png TMUX_PANE=%7 ZENTRI_SESSION_ID=sid-env
expect_ok "$mac_png"
expect_session sid-env
check

case_ "no session anywhere leaves the choice to zt upload"
run STUB_UNAME=Darwin STUB_CLIP=png
expect_ok "$mac_png"
expect_session ""
check

case_ "ZT names the zt binary"
mv "$bin/zt" "$bin/zt-dev"
run STUB_UNAME=Darwin STUB_CLIP=png ZT=zt-dev ZENTRI_SESSION_ID=sid-env
expect_ok "$mac_png"
mv "$bin/zt-dev" "$bin/zt"
check

case_ "Linux X11 uses xclip"
run STUB_UNAME=Linux STUB_CLIP=png DISPLAY=:0 ZENTRI_SESSION_ID=sid-env
expect_ok "$x11_png"
expect_session sid-env
check

case_ "Linux Wayland prefers wl-paste over xclip"
run STUB_UNAME=Linux STUB_CLIP=png WAYLAND_DISPLAY=wayland-0 DISPLAY=:0 ZENTRI_SESSION_ID=sid-env
expect_ok "wayland-png"
check

case_ "macOS: no image"
run STUB_UNAME=Darwin STUB_CLIP=text ZENTRI_SESSION_ID=sid-env
expect_err "no image on the clipboard"
[ ! -e "$root/zt.args" ] || fail "zt ran"
check

case_ "Linux X11: no image"
run STUB_UNAME=Linux STUB_CLIP=text DISPLAY=:0
expect_err "no image on the clipboard"
check

case_ "Linux Wayland: no image"
run STUB_UNAME=Linux STUB_CLIP=text WAYLAND_DISPLAY=wayland-0
expect_err "no image on the clipboard"
check

case_ "Linux X11: no display"
run STUB_UNAME=Linux STUB_CLIP=png
expect_err "no display: DISPLAY is unset (tmux keeps the environment it started with)"
check

case_ "zt upload fails, its last stderr line is reported"
run STUB_UNAME=Darwin STUB_CLIP=png STUB_ZT_FAIL='zt: no live session; pass --session'
expect_err "zt upload failed: zt: no live session; pass --session"
check

case_ "zt upload prints a relative path"
run STUB_UNAME=Darwin STUB_CLIP=png STUB_ZT_PRINT=uploads/x.png
expect_err "zt upload printed no absolute path"
check

case_ "zt upload prints a path with an escape character"
run STUB_UNAME=Darwin STUB_CLIP=png STUB_ZT_PRINT="$(printf '/w/.zentri/uploads/\033[2Jx.png')"
expect_err "zt upload printed a path with control characters"
check

case_ "zt not found"
run STUB_UNAME=Darwin STUB_CLIP=png ZT=zt-missing
expect_err "zt-missing not found; put zt on PATH or set ZT to its path"
check

rm "$bin/osascript" "$bin/xclip" "$bin/wl-paste"

case_ "macOS: no osascript"
run STUB_UNAME=Darwin STUB_CLIP=png
expect_err "osascript not found"
check

case_ "Linux: no clipboard tool"
run STUB_UNAME=Linux STUB_CLIP=png WAYLAND_DISPLAY=wayland-0 DISPLAY=:0
expect_err "no clipboard tool: install wl-clipboard (Wayland) or xclip (X11)"
check

if [ "$fails" -ne 0 ]; then
	printf '%d check(s) failed\n' "$fails"
	exit 1
fi
echo "all zt-paste checks passed"

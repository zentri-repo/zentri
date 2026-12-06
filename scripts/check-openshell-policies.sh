#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Checks the OpenShell policy templates in sandbox/openshell/policies.
# Each agent template is rendered twice, with and without the git remote
# rule, the same way sandbox/openshell/policies/policies.go renders it. The
# push template, push/push.yaml, is rendered once, with its git remote. The check
# fails when a rendered policy has a network endpoint without
# `enforcement: enforce`, or a placeholder left unfilled. When the openshell
# CLI is on PATH, or OPENSHELL_BIN names it, each rendered policy also goes
# through `openshell policy lint`, which works offline.
set -euo pipefail

cd "$(dirname "$0")/.."
dir=sandbox/openshell/policies

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

lint=""
if [[ -n "${OPENSHELL_BIN:-}" ]]; then
	if [[ ! -x "$OPENSHELL_BIN" ]]; then
		echo "OPENSHELL_BIN=$OPENSHELL_BIN is not an executable file" >&2
		exit 1
	fi
	lint="$OPENSHELL_BIN"
elif command -v openshell >/dev/null 2>&1; then
	lint="$(command -v openshell)"
fi

# render TEMPLATE OUT WITH_GIT
render() {
	local fill=(
		-e 's/@COORDINATOR_HOST@/host.openshell.internal/g'
		-e 's/@COORDINATOR_PORT@/8080/g'
		-e 's/@GIT_HOST@/git.example.com/g'
		-e 's/@GIT_PORT@/443/g'
		-e 's#@GIT_PATH@#/example/repo.git#g'
	)
	if [[ "$3" == yes ]]; then
		sed -e '/# @GIT_BEGIN@/d' -e '/# @GIT_END@/d' "${fill[@]}" "$1" >"$2"
	else
		sed -e '/# @GIT_BEGIN@/,/# @GIT_END@/d' "${fill[@]}" "$1" >"$2"
	fi
}

# check_enforced FILE prints one line per endpoint that is not enforced.
# An endpoint starts at "- host:" and ends at the next endpoint, at its
# rule's binaries, or at a line indented no deeper than its dash.
check_enforced() {
	awk '
		function close_endpoint() {
			if (open && !enforced) printf "%s:%d: endpoint %s has no enforcement: enforce\n", FILENAME, start, host
			open = 0
		}
		/^[[:space:]]*#/ || /^[[:space:]]*$/ { next }
		/^[[:space:]]*-[[:space:]]*\{/ && /host/ {
			printf "%s:%d: write endpoints in block style so this check can read them\n", FILENAME, NR
			next
		}
		{
			match($0, /^[[:space:]]*/)
			indent = RLENGTH
		}
		/^[[:space:]]*-[[:space:]]+host:/ {
			close_endpoint()
			open = 1; enforced = 0; start = NR; dash = indent
			host = $0; sub(/^[^:]*:[[:space:]]*/, "", host)
			next
		}
		open && (indent <= dash || /^[[:space:]]*binaries:/) { close_endpoint() }
		open && /^[[:space:]]*enforcement:[[:space:]]*enforce[[:space:]]*$/ { enforced = 1 }
		END { close_endpoint() }
	' "$1"
}

fail=0
shopt -s nullglob
templates=("$dir"/*.yaml)
if [[ ${#templates[@]} -eq 0 ]]; then
	echo "no policy templates in $dir" >&2
	exit 1
fi

for t in "${templates[@]}" "$dir/push/push.yaml"; do
	name="$(basename "$t" .yaml)"
	modes=(yes no)
	if [[ "$t" == "$dir/push/push.yaml" ]]; then
		modes=(yes)
	fi
	if ! head -n 5 "$t" | grep -q 'SPDX-License-Identifier: Apache-2.0'; then
		echo "$t: missing SPDX-License-Identifier in the first 5 lines" >&2
		fail=1
	fi
	for git in "${modes[@]}"; do
		out="$tmp/$name-git-$git.yaml"
		render "$t" "$out" "$git"
		if left="$(grep -n '@[A-Z_]*@' "$out")"; then
			echo "$t (git=$git): placeholder left after rendering:" >&2
			echo "$left" >&2
			fail=1
		fi
		if ! grep -q '^network_policies:' "$out"; then
			echo "$t (git=$git): no network_policies section" >&2
			fail=1
		fi
		problems="$(check_enforced "$out")"
		if [[ -n "$problems" ]]; then
			echo "$t (git=$git):" >&2
			echo "$problems" >&2
			fail=1
		fi
		if [[ -n "$lint" ]] && ! "$lint" policy lint "$out" >"$tmp/lint.log" 2>&1; then
			echo "$t (git=$git): openshell policy lint failed:" >&2
			cat "$tmp/lint.log" >&2
			fail=1
		fi
	done
done

if [[ $fail -ne 0 ]]; then
	exit 1
fi
if [[ -n "$lint" ]]; then
	echo "OpenShell policies are enforced and pass $("$lint" --version) policy lint."
else
	echo "OpenShell policies are enforced. openshell is not on PATH, so policy lint was skipped."
fi

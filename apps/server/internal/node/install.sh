#!/bin/sh
# Downloads the ocellus-node this Ocellus carries for this machine into the current directory, checks its SHA-256 and starts it in the background:
#   curl -fsSL <gateway>/api/v1/nodes/install.sh | OCELLUS_NODE_TOKEN=<token> OCELLUS_GATEWAY=<gateway> sh
# Arguments after `sh -s --` go to ocellus-node, such as --capacity 4.
set -eu

fail() {
	echo "ocellus-node install: $*" >&2
	exit 1
}

main() {
	[ -n "${OCELLUS_NODE_TOKEN:-}" ] || fail "OCELLUS_NODE_TOKEN is not set"
	[ -n "${OCELLUS_GATEWAY:-}" ] || fail "OCELLUS_GATEWAY is not set"
	command -v curl >/dev/null 2>&1 || fail "curl is required"
	case "$(uname -s)" in
	Linux) os=linux ;;
	Darwin) os=darwin ;;
	*) fail "no node release for $(uname -s)" ;;
	esac
	case "$(uname -m)" in
	x86_64 | amd64) arch=amd64 ;;
	aarch64 | arm64) arch=arm64 ;;
	*) fail "no node release for $(uname -m)" ;;
	esac

	tmp=$(mktemp ./ocellus-node.XXXXXX)
	trap 'rm -f "$tmp" "$tmp.headers"' EXIT
	# The token goes to curl on stdin, so it stays out of the process list.
	status=$(printf 'header = "Authorization: Bearer %s"\n' "$OCELLUS_NODE_TOKEN" |
		curl -sSL -K - -D "$tmp.headers" -o "$tmp" -w '%{http_code}' \
			"${OCELLUS_GATEWAY%/}/api/v1/nodes/release?os=$os&arch=$arch") || fail "cannot reach $OCELLUS_GATEWAY"
	if [ "$status" != 200 ]; then
		message=$(sed -n 's/.*"message":"\([^"]*\)".*/\1/p' "$tmp")
		fail "download refused ($status): ${message:-$(cat "$tmp")}"
	fi

	want=$(tr -d '\r' <"$tmp.headers" | awk 'tolower($1) == "ocellus-node-release-sha256:" { sum = $2 } END { print sum }')
	if command -v sha256sum >/dev/null 2>&1; then
		got=$(sha256sum "$tmp" | cut -d ' ' -f 1)
	else
		got=$(shasum -a 256 "$tmp" | cut -d ' ' -f 1)
	fi
	[ -n "$want" ] && [ "$got" = "$want" ] || fail "SHA-256 mismatch: got $got, the gateway sent ${want:-none}"

	chmod +x "$tmp"
	mv -f "$tmp" ocellus-node
	rm -f "$tmp.headers"
	trap - EXIT
	exec ./ocellus-node -d "$@"
}

main "$@"

#!/bin/sh
set -eu

DIR="${1:-$(dirname "$0")}"
ENV_FILE="$DIR/.env"
EXAMPLE="$DIR/.env.example"

rand_hex() {
    openssl rand -hex "$1"
}

rand_b64() {
    openssl rand -base64 "$1"
}

ensure_kv() {
    key="$1"
    val="$2"
    if ! grep -Eq "^${key}=.+" "$ENV_FILE" 2>/dev/null; then
        if grep -Eq "^${key}=" "$ENV_FILE" 2>/dev/null; then
            tmp="${ENV_FILE}.tmp.$$"
            sed "s|^${key}=.*|${key}=${val}|" "$ENV_FILE" > "$tmp"
            chmod 600 "$tmp"
            mv "$tmp" "$ENV_FILE"
        else
            printf '\n%s=%s\n' "$key" "$val" >> "$ENV_FILE"
        fi
    fi
}

if [ -f "$ENV_FILE" ]; then
    ensure_kv "OCELLUS_AUTH_SECRET" "$(rand_hex 32)"
    ensure_kv "AGENT_SECRET_KEY" "$(rand_b64 32)"
    exit 0
fi

PG_PASS="$(rand_hex 16)"
ADMIN_PASS="$(rand_hex 12)"
AUTH_SECRET="$(rand_hex 32)"
AGENT_KEY="$(rand_b64 32)"
DB_URL="postgres://ocellus:${PG_PASS}@127.0.0.1:15432/ocellus?sslmode=disable"

sed \
    -e "s|^POSTGRES_PASSWORD=.*|POSTGRES_PASSWORD=${PG_PASS}|" \
    -e "s|^DATABASE_URL=.*|DATABASE_URL=${DB_URL}|" \
    -e "s|^ADMIN_PASSWORD=.*|ADMIN_PASSWORD=${ADMIN_PASS}|" \
    -e "s|^OCELLUS_AUTH_SECRET=.*|OCELLUS_AUTH_SECRET=${AUTH_SECRET}|" \
    -e "s|^AGENT_SECRET_KEY=.*|AGENT_SECRET_KEY=${AGENT_KEY}|" \
    "$EXAMPLE" > "$ENV_FILE"

chmod 600 "$ENV_FILE"
echo "[+] initialized $ENV_FILE (ADMIN_PASSWORD=${ADMIN_PASS})"

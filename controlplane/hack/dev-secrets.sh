#!/usr/bin/env bash
# Create the dev Postgres admin Secrets at install time (decision 3a,
# constraint no-credentials-in-deploy). Run once after
#   kubectl apply -k deploy/overlays/dev
#
# It generates a random 32-byte admin password and creates two Secrets with
# the same credentials (Pods cannot reference Secrets across namespaces):
#   controlplane-system/postgres-admin
#       keys host, port, user, password, sslmode, dbname; read by the
#       operator through --postgres-admin-secret.
#   controlplane-postgres/postgres-superuser
#       keys user, password; read by the Postgres StatefulSet.
#
# Idempotent and non-rotating: if the operator Secret already exists its
# credentials are reused, because POSTGRES_PASSWORD only takes effect when
# the data directory is first initialised. Values never appear on a command
# line (they travel through files in a private temp directory), and nothing
# is printed except Secret names.
#
# Usage: controlplane/hack/dev-secrets.sh [--context <kube-context>]
# Requires kubectl, and openssl or /dev/urandom with base64.
set -euo pipefail

operator_ns=controlplane-system
operator_secret=postgres-admin
postgres_ns=controlplane-postgres
postgres_secret=postgres-superuser

admin_user=postgres
pg_host=postgres.${postgres_ns}.svc.cluster.local
pg_port=5432
# The dev server has no TLS; production admin Secrets should use
# require or verify-full.
pg_sslmode=disable
pg_dbname=postgres

kubectl_args=()
if [[ ${1:-} == "--context" && -n ${2:-} ]]; then
	kubectl_args=(--context "$2")
elif [[ $# -gt 0 ]]; then
	echo "usage: $0 [--context <kube-context>]" >&2
	exit 2
fi

# The expansion guard keeps bash 3.2 (macOS) happy under set -u.
kc() { kubectl ${kubectl_args[@]+"${kubectl_args[@]}"} "$@"; }

random_password() {
	# 32 random bytes, base64url without padding (43 characters).
	if command -v openssl >/dev/null 2>&1; then
		openssl rand 32
	else
		head -c 32 /dev/urandom
	fi | base64 | tr -d '\n=' | tr '+/' '-_'
}

workdir=$(mktemp -d)
chmod 700 "$workdir"
trap 'rm -rf "$workdir"' EXIT
umask 077

ensure_namespace() {
	kc get namespace "$1" >/dev/null 2>&1 || kc create namespace "$1" >/dev/null
}

secret_exists() {
	kc -n "$1" get secret "$2" >/dev/null 2>&1
}

ensure_namespace "$operator_ns"
ensure_namespace "$postgres_ns"

if secret_exists "$operator_ns" "$operator_secret"; then
	echo "reusing existing ${operator_ns}/${operator_secret}"
	kc -n "$operator_ns" get secret "$operator_secret" -o 'jsonpath={.data.user}' | base64 -d >"$workdir/user"
	kc -n "$operator_ns" get secret "$operator_secret" -o 'jsonpath={.data.password}' | base64 -d >"$workdir/password"

	if [[ ! -s "$workdir/user" || ! -s "$workdir/password" ]]; then
		echo "${operator_ns}/${operator_secret} lacks user or password; delete it to regenerate" >&2
		exit 1
	fi
else
	printf '%s' "$admin_user" >"$workdir/user"
	random_password >"$workdir/password"

	if [[ $(wc -c <"$workdir/password") -lt 43 ]]; then
		echo "password generation failed" >&2
		exit 1
	fi

	printf '%s' "$pg_host" >"$workdir/host"
	printf '%s' "$pg_port" >"$workdir/port"
	printf '%s' "$pg_sslmode" >"$workdir/sslmode"
	printf '%s' "$pg_dbname" >"$workdir/dbname"

	kc -n "$operator_ns" create secret generic "$operator_secret" \
		--from-file=host="$workdir/host" \
		--from-file=port="$workdir/port" \
		--from-file=user="$workdir/user" \
		--from-file=password="$workdir/password" \
		--from-file=sslmode="$workdir/sslmode" \
		--from-file=dbname="$workdir/dbname" >/dev/null
	kc -n "$operator_ns" label secret "$operator_secret" \
		app.kubernetes.io/part-of=headscale-controlplane app.kubernetes.io/component=postgres-admin >/dev/null
	echo "created ${operator_ns}/${operator_secret}"
fi

if secret_exists "$postgres_ns" "$postgres_secret"; then
	echo "keeping existing ${postgres_ns}/${postgres_secret}"
else
	kc -n "$postgres_ns" create secret generic "$postgres_secret" \
		--from-file=user="$workdir/user" \
		--from-file=password="$workdir/password" >/dev/null
	kc -n "$postgres_ns" label secret "$postgres_secret" \
		app.kubernetes.io/part-of=headscale-controlplane app.kubernetes.io/component=postgres-admin >/dev/null
	echo "created ${postgres_ns}/${postgres_secret}"
fi

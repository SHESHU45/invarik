#!/bin/sh
# Generates throwaway local-only secrets for the Lago spike stack into .env (chmod 600, git-ignored).
set -e
cd "$(dirname "$0")"
[ -f .env ] && { echo ".env exists, leaving it"; exit 0; }
umask 077
{
  echo "LAGO_RSA_PRIVATE_KEY=$(openssl genrsa 2048 2>/dev/null | base64 | tr -d '\n')"
  echo "SECRET_KEY_BASE=$(openssl rand -hex 64)"
  echo "LAGO_ENCRYPTION_PRIMARY_KEY=$(openssl rand -hex 16)"
  echo "LAGO_ENCRYPTION_DETERMINISTIC_KEY=$(openssl rand -hex 16)"
  echo "LAGO_ENCRYPTION_KEY_DERIVATION_SALT=$(openssl rand -hex 16)"
  echo "LAGO_ORG_API_KEY=spike-$(openssl rand -hex 16)"
  echo "LAGO_ORG_USER_PASSWORD=Sp1ke-$(openssl rand -hex 8)"
} > .env
printf '.env\n' > .gitignore
echo "wrote .env"

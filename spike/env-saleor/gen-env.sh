#!/bin/sh
# Generates a throwaway local-only Django SECRET_KEY for the Saleor spike stack into .env (chmod 600, git-ignored).
set -e
cd "$(dirname "$0")"
[ -f .env ] && { echo ".env exists, leaving it"; exit 0; }
umask 077
echo "SECRET_KEY=$(openssl rand -hex 32)" > .env
printf '.env\n' > .gitignore
echo "wrote .env"

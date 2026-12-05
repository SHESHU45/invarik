#!/usr/bin/env bash
# Seed one alf.io instance for the CVE-2024-45300 spike.
# Usage: ./seed.sh <app_port> <db_name>
# Creates: organization + API-key user (SQL fixture), event with 1 paid category via the real v1 admin API,
# and a base promo code SPIKE (50%, max_usage=1). Requires the image server on :8099 (see run_image_server.sh).
set -euo pipefail
PORT=${1:?port}; DB=${2:?db}
export PGPASSWORD=alfio
PSQL=(psql -h localhost -p 55432 -U alfio -d "$DB" -v ON_ERROR_STOP=1 -Atq)
APIKEY="spike-apikey-$DB"

"${PSQL[@]}" <<SQL
INSERT INTO configuration(c_key, c_value, description)
  SELECT 'BASE_URL', 'http://localhost:$PORT/', 'spike'
  WHERE NOT EXISTS (SELECT 1 FROM configuration WHERE c_key='BASE_URL');
INSERT INTO organization(name, description, email, slug)
  SELECT 'spike-org', 'invarik spike', 'spike@example.test', 'spike-org'
  WHERE NOT EXISTS (SELECT 1 FROM organization WHERE name='spike-org');
INSERT INTO ba_user(username, password, first_name, last_name, email_address, enabled, user_type)
  SELECT '$APIKEY', 'unused', 'api', 'key', 'spike@example.test', true, 'API_KEY'
  WHERE NOT EXISTS (SELECT 1 FROM ba_user WHERE username='$APIKEY');
INSERT INTO authority(username, role)
  SELECT '$APIKEY', 'ROLE_API_CLIENT' WHERE NOT EXISTS (SELECT 1 FROM authority WHERE username='$APIKEY');
INSERT INTO j_user_organization(user_id, org_id)
  SELECT u.id, o.id FROM ba_user u, organization o
  WHERE u.username='$APIKEY' AND o.name='spike-org'
    AND NOT EXISTS (SELECT 1 FROM j_user_organization j WHERE j.user_id=u.id);
SQL

if "${PSQL[@]}" -c "select 1 from event where short_name='spike-event'" | grep -q 1; then
  echo "event already exists"
else
  START=$(date -v+30d +%Y-%m-%dT10:00:00); END=$(date -v+30d +%Y-%m-%dT18:00:00)
  SELL_FROM=$(date -v-1d +%Y-%m-%dT00:00:00); SELL_TO=$(date -v+29d +%Y-%m-%dT00:00:00)
  curl -sS -f -X POST "http://localhost:$PORT/api/v1/admin/event/create" \
    -H "Authorization: apikey $APIKEY" -H 'Content-Type: application/json' -d @- <<JSON
{
  "title": "Invarik Spike Event", "slug": "spike-event",
  "description": [{"lang": "en", "body": "spike"}],
  "location": {"fullAddress": "Zurich", "coordinate": {"latitude": "47.37", "longitude": "8.54"}},
  "timezone": "Europe/Zurich", "startDate": "$START", "endDate": "$END",
  "websiteUrl": "https://example.test", "termsAndConditionsUrl": "https://example.test/tc",
  "imageUrl": "http://host.docker.internal:8099/logo.png",
  "tickets": {
    "freeOfCharge": false, "max": 2000, "currency": "CHF", "taxPercentage": 0, "taxIncludedInPrice": true,
    "paymentMethods": ["OFFLINE"],
    "categories": [{"name": "standard", "description": [{"lang": "en", "body": "std"}], "maxTickets": 2000,
                    "price": 10, "startSellingDate": "$SELL_FROM", "endSellingDate": "$SELL_TO"}]
  }
}
JSON
  echo
fi
# Promo codes: the v1 API's promo path fails ("eventId or organizationId must be not null") and has no
# max_usage field, so the limited code is a SQL fixture. Trial codes are created per run by the harness.
"${PSQL[@]}" -c "select e.short_name, e.id, (select count(*) from ticket t where t.event_id = e.id) as tickets from event e"

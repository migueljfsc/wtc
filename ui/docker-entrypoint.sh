#!/bin/sh
# Regenerate the runtime config from WTC_API_BASE_URL on every container start,
# so one built image talks to any wtc server. Runs via nginx:alpine's
# /docker-entrypoint.d/ hook before nginx starts.
#
# Empty (the default) means "same origin" — correct when a reverse proxy fronts
# both the SPA and the API. Otherwise set it to the wtc API's public URL and add
# this SPA's origin to the server's server.cors.allowed_origins.
set -eu

: "${WTC_API_BASE_URL:=}"

cat > /usr/share/nginx/html/config.js <<EOF
window.__WTC_CONFIG__ = { apiBaseUrl: "${WTC_API_BASE_URL}" };
EOF

# Same origin without a proxy in front: pass /api on to wtc ourselves.
: "${WTC_API_UPSTREAM:=}"

if [ -n "$WTC_API_UPSTREAM" ]; then
  cat > /etc/nginx/wtc-api.conf <<EOF
location /api/ {
    proxy_pass ${WTC_API_UPSTREAM};
    proxy_connect_timeout 5s;   # wtc may have just been replaced
    proxy_http_version 1.1;
    proxy_set_header Host \$host;
    proxy_set_header Connection "";
    proxy_buffering off;        # live updates are a stream
    proxy_read_timeout 1h;
}
EOF
else
  echo 'location /api/ { return 404; }' > /etc/nginx/wtc-api.conf
fi

echo "wtc-ui: apiBaseUrl=\"${WTC_API_BASE_URL}\""

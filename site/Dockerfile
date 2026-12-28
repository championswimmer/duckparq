FROM caddy:2.10-alpine

COPY Caddyfile /etc/caddy/Caddyfile
COPY . /srv

RUN caddy validate --config /etc/caddy/Caddyfile --adapter caddyfile \
    && rm -f /srv/Caddyfile

EXPOSE 8080

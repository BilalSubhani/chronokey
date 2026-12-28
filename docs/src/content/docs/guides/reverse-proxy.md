---
title: Behind a reverse proxy
description: Serve Chronokey over HTTPS with Caddy or Nginx.
---

Keep Chronokey on localhost (or a private network) and let a proxy handle
TLS. The live view uses server-sent events, so the proxy must not buffer
`/api/stream`.

## Caddy

```
chronokey.example.com {
	encode zstd gzip
	reverse_proxy 127.0.0.1:7379 {
		flush_interval -1
	}
}
```

Caddy gets and renews the certificate itself. For per-IP rate limits, see
the [caddy-ratelimit](https://github.com/mholt/caddy-ratelimit) plugin.

## Nginx

```nginx
server {
    listen 443 ssl;
    server_name chronokey.example.com;
    # ssl_certificate ... ;

    location / {
        proxy_pass http://127.0.0.1:7379;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
    location /api/stream {
        proxy_pass http://127.0.0.1:7379;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_buffering off;
        proxy_read_timeout 1h;
    }
}
```

Chronokey reads `X-Forwarded-Proto` only to decide whether the session
cookie is marked Secure.

#!/usr/bin/env bash
# demo-server.sh sets up a read-only ahto demo on a fresh Ubuntu server, as root:
# ahto serves the lake on 127.0.0.1:8080, Caddy serves the UI and sends /api/* to ahto,
# ufw lets in ssh, http and https only. Run it again after a change; it overwrites its own
# files. It expects the binary at /usr/local/bin/ahto and the built UI in /opt/ahto/ui
# (atlas/studies/0007-demo-server.md).
#
#   scripts/demo-server.sh            # set up and (re)start
#   DOMAIN=demo.example.org scripts/demo-server.sh   # Caddy gets a certificate for it
#
# This script is the source of truth for what a demo server runs. The Ansible role
# deploy/ansible/roles/ahto does the same steps with variables; `scripts/deploy-check.sh ansible`
# fails when its units, Caddyfile or ahto.yaml differ from the files written below. Change a
# unit here, then copy it into the role's templates/ (deploy/ansible/README.md).
set -euo pipefail

[[ $(id -u) == 0 ]] || { echo "run as root" >&2; exit 1; }
command -v ahto >/dev/null || { echo "no /usr/local/bin/ahto" >&2; exit 1; }
site=${DOMAIN:+https://$DOMAIN and }http://:80
named=
[[ -n ${DOMAIN:-} ]] && named=$(printf '%s {\n\timport demo\n}\n' "$DOMAIN")$'\n'

apt-get install -y -qq caddy ufw git time python3 jq >/dev/null

id ahto >/dev/null 2>&1 || useradd --system --home-dir /var/lib/ahto --create-home --shell /usr/sbin/nologin ahto
install -d -o ahto -g ahto /var/lib/ahto/lake
install -d /etc/ahto

# Read-only: every rpc that changes the lake or runs code is denied, so it does not exist
# on any surface. Public mode keeps DuckDB's error text to itself.
cat >/etc/ahto/ahto.yaml <<'EOF'
public: true
log:
  format: json
lake:
  dir: /var/lib/ahto/lake
  lock_timeout: 6h
  sync_interval: 1h
  # DuckDB's share of the 10G the unit allows; the rest is git, parsing and the gateway.
  limits:
    query_memory: 4GB
  git:
    allow_local: false
    local_logins: false
protocol:
  # Only Caddy reaches the loopback listener; it forwards the visitor's Host and Origin,
  # which the local-only guard would refuse.
  listen: 127.0.0.1:8080
  allow_remote: true
  rpcs:
    deny:
      - source.AddRepository
      - source.SyncRepository
      - source.RemoveRepository
      - source.SetSyncSchedule
      - function.Add
      - function.Remove
      # function.Call stays: public mode runs built-ins and refuses wasm functions.
      # The feeds download hundreds of MB; the timer below refreshes them, not visitors.
      - security.SyncAdvisories
EOF

cat >/etc/systemd/system/ahto.service <<'EOF'
[Unit]
Description=ahto gateway (read-only demo)
After=network-online.target
Wants=network-online.target

[Service]
User=ahto
Group=ahto
Environment=AHTO_ENV=production
# New lake files come out group-readable (0640, dirs 0750): ahto-bundle.service reads the
# lake as ahto-publish through the ahto group.
UMask=0027
ExecStart=/usr/local/bin/ahto --config /etc/ahto/ahto.yaml serve
Restart=always
RestartSec=2
MemoryMax=10G
CPUWeight=50
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
ReadWritePaths=/var/lib/ahto

[Install]
WantedBy=multi-user.target
EOF

# One alert for every timer's service (#550): OnFailure= starts this, which logs at crit and,
# when the owner made /etc/ahto/alert.env with AHTO_ALERT_WEBHOOK, posts to that webhook.
# The file is optional (the leading - in EnvironmentFile); the repository holds no value.
cat >/etc/systemd/system/ahto-failed@.service <<'EOF'
[Unit]
Description=alert that %i failed

[Service]
Type=oneshot
DynamicUser=yes
SupplementaryGroups=systemd-journal
EnvironmentFile=-/etc/ahto/alert.env
ExecStart=/opt/ahto/src/scripts/unit-failed.sh %i
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
EOF

# The advisory feeds (OSV, KEV, EPSS) are refreshed by a timer through the CLI, which
# waits for the lake lock like a crawl; the gateway picks up the new manifest itself.
cat >/etc/systemd/system/ahto-advisories.service <<'EOF'
[Unit]
Description=ahto advisory feeds refresh
After=network-online.target ahto.service
OnFailure=ahto-failed@%n.service

[Service]
Type=oneshot
User=ahto
Group=ahto
Environment=AHTO_ENV=production
UMask=0027
ExecStart=/usr/local/bin/ahto --config /etc/ahto/ahto.yaml --log-level error security sync
MemoryMax=3G
CPUWeight=20
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
ReadWritePaths=/var/lib/ahto
EOF

cat >/etc/systemd/system/ahto-advisories.timer <<'EOF'
[Unit]
Description=refresh the ahto advisory feeds every 6 hours

[Timer]
OnBootSec=10min
OnUnitActiveSec=6h
RandomizedDelaySec=10min

[Install]
WantedBy=timers.target
EOF

# The site's Speed numbers for this machine (atlas/rfc/0010): a nightly speed pass on a
# scratch lake of its own, crawled from GitHub each night, written to server.json only
# after a clean run. It runs the scripts deploy.sh sent and the binary it built.
install -d -o ahto -g ahto /var/lib/ahto-speed
install -d -o ahto -g ahto -m 755 /srv/ahto-site/speed
cat >/etc/systemd/system/ahto-speed.service <<'EOF'
[Unit]
Description=ahto speed pass for the site
OnFailure=ahto-failed@%n.service
After=network-online.target
Wants=network-online.target

[Service]
Type=oneshot
User=ahto
Group=ahto
Environment=HOME=/var/lib/ahto-speed HOME_DIR=/var/lib/ahto-speed
Environment=AHTO=/usr/local/bin/ahto OUT=/srv/ahto-site/speed/server.json
ExecStart=/opt/ahto/src/scripts/speed-publish.sh
TimeoutStartSec=2h
MemoryMax=5G
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
ReadWritePaths=/var/lib/ahto-speed /srv/ahto-site/speed
EOF

cat >/etc/systemd/system/ahto-speed.timer <<'EOF'
[Unit]
Description=run the ahto speed pass every night at a quiet hour

[Timer]
OnCalendar=*-*-* 03:30:00 UTC
RandomizedDelaySec=15min

[Install]
WantedBy=timers.target
EOF

# Language bundles (atlas/rfc/0044, chunk 6): a timer publishes go, rust and kernel as signed
# bundles when a tip moved and a week has passed. It runs as its own user, so the signing
# key and the bucket credentials in /etc/ahto/publish.env (0640 root:ahto-publish, made by
# the owner, never by this script) are not readable by ahto, which serves the web. The user
# reads the lake through the ahto group, read-only: ReadOnlyPaths, no lock, no write. With
# no env file the unit is skipped cleanly (ConditionPathExists); with an env file and no
# AHTO_PUBLISH_BUNDLES the script exits 0.
id ahto-publish >/dev/null 2>&1 || useradd --system --home-dir /var/lib/ahto-publish --create-home --shell /usr/sbin/nologin --groups ahto ahto-publish
install -d -o ahto-publish -g ahto-publish -m 700 /var/lib/ahto-publish
chmod g+rx /var/lib/ahto
# Lake files written before UMask=0027 (and before the lake wrote 0640) may be owner-only:
# open the lake, and only the lake, to the group once, before the timer is enabled. Idempotent.
[[ -d /var/lib/ahto/lake ]] && chmod -R g+rX /var/lib/ahto/lake
cat >/etc/systemd/system/ahto-bundle.service <<'EOF'
[Unit]
Description=ahto language bundles to S3-compatible storage
After=network-online.target
Wants=network-online.target
ConditionPathExists=/etc/ahto/publish.env
OnFailure=ahto-failed@%n.service

[Service]
Type=oneshot
User=ahto-publish
Group=ahto-publish
SupplementaryGroups=ahto
EnvironmentFile=/etc/ahto/publish.env
Environment=AHTO_ENV=production
ExecStart=/opt/ahto/src/scripts/bundle-publish.sh
TimeoutStartSec=12h
MemoryMax=3G
CPUWeight=10
Nice=10
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
ReadOnlyPaths=/var/lib/ahto
ReadWritePaths=/var/lib/ahto-publish
EOF

cat >/etc/systemd/system/ahto-bundle.timer <<'EOF'
[Unit]
Description=look for a moved language tip every night; the script decides if a bundle is due

[Timer]
OnCalendar=*-*-* 04:30:00 UTC
RandomizedDelaySec=30min

[Install]
WantedBy=timers.target
EOF

# The published APT repository's probe (atlas/adr/0008, #602): once a day it fetches
# dists/stable/InRelease, checks the signature against the public key the owner pinned in
# /etc/ahto/apt/ahto.gpg, and fails on a bad signature, a missing or old Date or an expired
# Valid-Until; OnFailure= raises the usual alert. Installed but NOT enabled below: the
# repository (lake.ahto.dev/apt) does not exist yet. When it does, the owner places the key
# and runs `systemctl enable --now ahto-apt-probe.timer`. The key is a public key,
# mode 0644, in world-traversable directories (the unit is a DynamicUser). With no key file the unit skips.
cat >/etc/systemd/system/ahto-apt-probe.service <<'EOF'
[Unit]
Description=probe the published ahto APT repository
After=network-online.target
Wants=network-online.target
ConditionPathExists=/etc/ahto/apt/ahto.gpg
OnFailure=ahto-failed@%n.service

[Service]
Type=oneshot
DynamicUser=yes
ExecStart=/opt/ahto/src/scripts/apt-probe.sh
TimeoutStartSec=2min
MemoryMax=256M
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
EOF

cat >/etc/systemd/system/ahto-apt-probe.timer <<'EOF'
[Unit]
Description=probe the published ahto APT repository every day

[Timer]
OnCalendar=*-*-* 06:00:00 UTC
RandomizedDelaySec=30min

[Install]
WantedBy=timers.target
EOF

# Nightly self-review (issue 514, atlas/rfc/0040 step 3): `ahto self-review --nightly` files
# the top findings into the task tree. The unit and timer are installed but the timer is NOT
# enabled below, and the command is a no-op until self_review.nightly is true in the config.
# Both are the owner's, after the spot check in atlas/studies/0051 agrees on four of five.
# To go live: point it at a non-public gateway (see the unit), then
# systemctl enable --now ahto-self-review.timer  (and self_review.nightly: true).
cat >/etc/systemd/system/ahto-self-review.service <<'EOF'
[Unit]
Description=ahto self-review nightly run (files the top findings as tasks)
After=network-online.target ahto.service
Wants=ahto.service
OnFailure=ahto-failed@%n.service

[Service]
Type=oneshot
User=ahto
Group=ahto
Environment=AHTO_ENV=production
UMask=0027
# The lake is read without a lock (lake.Read: the analysis, selectRepo and the function
# service all open it that way), so it works while ahto serve runs; the task file is held by
# serve, so the run writes through the gateway (--gateway).
# NEEDS A NON-PUBLIC GATEWAY. The demo runs `public: true`, and a public gateway refuses the
# whole task service, to a loopback caller with the write token as well (task.Server.store:
# "tasks are the owner's own"; test TestTaskCommandGatewayPublic). With allow_remote there is
# no write token either. So on this demo the run files nothing: keep the timer disabled
# until it points at a private gateway (public: false, loopback only) that holds the tasks.
ExecStart=/usr/local/bin/ahto --config /etc/ahto/ahto.yaml --log-level error self-review --nightly --gateway 127.0.0.1:8080
TimeoutStartSec=2h
MemoryMax=3G
CPUWeight=10
Nice=10
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
PrivateDevices=true
ProtectKernelTunables=true
RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6
ReadWritePaths=/var/lib/ahto
EOF

cat >/etc/systemd/system/ahto-self-review.timer <<'EOF'
[Unit]
Description=run the ahto self-review every night (not enabled until the spot check agrees)

[Timer]
OnCalendar=*-*-* 05:30:00 UTC
RandomizedDelaySec=15min

[Install]
WantedBy=timers.target
EOF

# With DOMAIN, Caddy gets a certificate for it and serves it on 443; plain :80 keeps
# answering for the address and any other name, so the demo stays reachable by IP.
cat >/etc/caddy/Caddyfile <<EOF
(demo) {
	encode zstd gzip
	# The prefix tells ahto where it is mounted, so /api/openapi.json, /api/llms.txt and
	# /api/agent name paths that resolve here (atlas/rfc/0012).
	handle_path /api/* {
		reverse_proxy 127.0.0.1:8080 {
			header_up X-Forwarded-Prefix /api
		}
	}
	# Hashed chunks never change, so they are cached for good; a missing one is a 404, not
	# index.html, so an old tab fails cleanly and reloads (deploy.sh keeps old chunks 7 days).
	handle /assets/* {
		root * /opt/ahto/ui
		@asset file
		header @asset Cache-Control "public, max-age=31536000, immutable"
		# Said outright, or the proxy in front adds its own 4-hour default to the 404.
		@missing not file
		header @missing Cache-Control "no-store"
		file_server
	}
	# The docs as Markdown and the text files for agents (ui/app dist): a missing one is a 404,
	# not index.html, and .md goes out as text/markdown.
	@text path /docs/*.md /llms.txt /llms-full.txt
	handle @text {
		root * /opt/ahto/ui
		header Cache-Control "no-cache"
		@md {
			path /docs/*.md
			file
		}
		header @md Content-Type "text/markdown; charset=utf-8"
		@missing not file
		header @missing Cache-Control "no-store"
		file_server
	}
	# The docs (atlas/rfc/0025): the build writes each page as HTML for crawlers and the app
	# starts over it. /docs/<slug> is docs/<slug>.html, every /docs/api/... is the API
	# explorer's page; a page that is not there is a 404, and an .html address is never
	# served under a second name.
	@docs path /docs /docs/*
	handle @docs {
		root * /opt/ahto/ui
		header Cache-Control "no-cache"
		route {
			redir /docs/ /docs 308
			@html path *.html
			error @html 404
			@api path /docs/api /docs/api/*
			rewrite @api /docs/api.html
			@page file {path}.html
			rewrite @page {path}.html
			@missing not file
			error @missing 404
			file_server
		}
	}
	# The app (its own pages are #/ addresses), sitemap.xml, robots.txt, the icons. They are
	# checked on every load, so a deploy shows at once. Any other path is a 404, not the app
	# with a 200, which search engines would count as a page.
	handle {
		root * /opt/ahto/ui
		header Cache-Control "no-cache"
		route {
			@html {
				path *.html
				not path /index.html
			}
			error @html 404
			# / is the directory, which file_server answers with index.html.
			@missing {
				not path /
				not file
			}
			error @missing 404
			file_server
		}
	}
	# Error routes do not get the headers above: the 404 page is said outright never to be
	# cached, or the proxy in front keeps it 4 hours.
	handle_errors 404 {
		root * /opt/ahto/ui
		header Cache-Control "no-store"
		rewrite * /404.html
		file_server
	}
}
${named}:80 {
	import demo
}
# Other sites on this host (the ahto.dev front page) drop a file here.
import /etc/caddy/sites/*
EOF
mkdir -p /etc/caddy/sites

ufw allow OpenSSH >/dev/null
ufw allow 80/tcp >/dev/null
ufw allow 443/tcp >/dev/null
ufw --force enable >/dev/null

systemctl daemon-reload
systemctl enable --now ahto >/dev/null
systemctl restart ahto
systemctl enable --now ahto-advisories.timer >/dev/null
systemctl enable --now ahto-speed.timer >/dev/null
systemctl enable --now ahto-bundle.timer >/dev/null
caddy validate --config /etc/caddy/Caddyfile >/dev/null
systemctl enable caddy >/dev/null
systemctl reload-or-restart caddy
echo "ahto and caddy are up on $site"

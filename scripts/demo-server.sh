#!/usr/bin/env bash
# demo-server.sh sets up the read-only ahto demo on an Ubuntu server by running the Ansible
# role deploy/ansible/roles/ahto against it over ssh, from this machine. Nothing is installed
# on the server for it: ansible-playbook runs here, the server needs only ssh and python3.
# The role is the one description of what a demo server runs (units, Caddyfile, ahto.yaml, ufw);
# its defaults are the demo's values. It expects the binary at /usr/local/bin/ahto
# (scripts/deploy.sh puts it there) and the built UI in /opt/ahto/ui (atlas/prd/0011).
#
#   scripts/demo-server.sh root@<host>                  set up and (re)start
#   DOMAIN=demo.example.org scripts/demo-server.sh root@<host>   Caddy gets a certificate for it
#   DOMAIN=demo.example.org,demo.example.net scripts/demo-server.sh root@<host>   one site, a certificate per name
#   scripts/demo-server.sh root@<host> --check --diff   show what would change, change nothing
#   scripts/demo-server.sh root@<host> --tags ahto_config   only write /etc/ahto/ahto.yaml, restart ahto if it changed
#
# DOMAIN is required: the Caddyfile has a site block only for the domain, so a run without it
# removes the host's certificate site (a dry run shows that as a diff). NO_DOMAIN=1 says the
# host really has none (plain :80). Extra demo names are passed in DOMAIN itself, separated by
# commas (they become ahto_domains; one name becomes ahto_domain), so the guard sees every name
# the Caddy block will list: the old and the new demo name (demo.ahto.dev,demo.ahto.sh), never
# the front page's name (ahto.sh), whose site block is a file in /etc/caddy/sites/ outside this
# repository (the site's own repository writes it; the role's Caddyfile imports that directory).
#
# Anything after the host goes to ansible-playbook (for example -e ahto_caddy_repo=true).
# The host is an argument, never written in the repository.
set -euo pipefail

target=${1:?usage: scripts/demo-server.sh <user@host> [ansible-playbook args]}
shift
command -v ansible-playbook >/dev/null || { echo "ansible-playbook is not installed (mise run deploy:ansible installs it)" >&2; exit 1; }
cd "$(dirname "$0")/../deploy/ansible"

if [[ -z ${DOMAIN:-} && -z ${NO_DOMAIN:-} ]]; then
  echo "set DOMAIN=<the host's domain>, or NO_DOMAIN=1 if it has none: without a domain the Caddyfile loses its site block" >&2
  exit 1
fi

host=${target#*@}
user=root
[[ $target == *@* ]] && user=${target%@*}
inv=$(mktemp)
trap 'rm -f "$inv"' EXIT
printf '[ahto]\n%s ansible_user=%s\n' "$host" "$user" >"$inv"

ansible-galaxy collection install -r requirements.yml >/dev/null
# DOMAIN is one name or several separated by commas: they become ahto_domains, which the role's
# one Caddy site block lists (RFC 0055). One name stays ahto_domain.
domain_args=()
if [[ -n ${DOMAIN:-} ]]; then
	[[ $DOMAIN =~ ^[A-Za-z0-9.-]+(,[A-Za-z0-9.-]+)*$ ]] || { echo "DOMAIN must be host names separated by commas" >&2; exit 1; }
	if [[ $DOMAIN == *,* ]]; then
		domain_args=(-e "{\"ahto_domains\":[\"${DOMAIN//,/\",\"}\"]}")
	else
		domain_args=(-e "ahto_domain=$DOMAIN")
	fi
fi
exec ansible-playbook -i "$inv" playbooks/ahto.yml ${domain_args[@]+"${domain_args[@]}"} "$@"

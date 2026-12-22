---
kind: study
number: 139
title: /etc/ahto was readable by every user, and every host's unit said read-only demo
status: built
date: 2026-12-21
public: true
summary: "The deploy role made /etc/ahto 0755 and ahto.yaml 0644 and wrote one fixed unit description; the directory is now root:ahto 0750, the config root:ahto 0640, and the description is a variable."
---

# What was asked

Diagram: art-ba438fae885e18ea5a53

Make `/etc/ahto` readable only by the service, and give the systemd unit a description per host (PRD 0001, RFC 0054).

# What was found

- `deploy/ansible/roles/ahto/tasks/users.yml` made `/etc/ahto` root:root 0755 and `tasks/main.yml` wrote `ahto.yaml` with mode 0644, so any local user could read the config (2026-12-21).
- `templates/ahto.service.j2` said "read-only demo" on every host.
- Every unit that reads the config runs as `ahto`; `ahto-bundle` runs as `ahto-publish` with `SupplementaryGroups=ahto`; `publish.env` and `alert.env` are read by systemd as root. The role writes no other file under `/etc/ahto`; the backups of `ahto.yaml` are made as root with `mode: preserve`, and a restore keeps the destination's owner.

- `ahto-apt-probe.service` runs as a `DynamicUser` and read `/etc/ahto/apt/ahto.gpg` (`scripts/apt-probe.sh` said it needed `/etc/ahto` at 0755), so it would have failed under 0750. The health probe and `ahto-failed@` are also DynamicUser units but read nothing there (the alert env file is loaded by systemd as root); Caddy reads nothing there.

# What was decided

The probe key moves to `/usr/share/keyrings/ahto-apt-probe.gpg` (root 0644, variable `ahto_apt_probe_key`); the role copies an old key there and removes the old file.

`/etc/ahto` is root:ahto 0750 and `ahto.yaml` root:ahto 0640, written after the user task that makes the group. `ahto_service_description` (default `ahto gateway`) is the unit's description; `vars/demo-relay.yml` sets the demo's wording. Files the owner puts there keep their own modes.

# What was built

`users.yml`, `main.yml`, `ahto.service.j2`, `defaults/main.yml`, `vars/demo-relay.yml`, the role README.

# What stays unproven

Only `ansible-playbook --syntax-check` and ansible-lint ran, on the Mac; no host was changed and the play was not run against one.

# The lake folder too (added 2026-12-22)

Diagram: art-c856d4a60d458b80e7f5 (artifacts/diagrams/lake-folder-access.json)

Asked: give `/var/lib/ahto/lake` the same treatment as `/etc/ahto`. The lake holds the crawled history of every repository the host serves, so only the service and its group should enter it.

Found (2026-12-22, read from the role):

- `users.yml` listed the lake without a mode, so it took the loop's default, 0755. The files inside are already 0640 and the folders 0750 when `ahto` writes them (`UMask=0027` in `ahto.service`), so the top folder was the one place that said otherwise.
- Everything that uses the lake runs as `ahto`, or as `ahto-publish` with `SupplementaryGroups=ahto` (`ahto-bundle`). The `DynamicUser` units (the apt probe, the health probe, `ahto-failed@`) and Caddy do not read it.
- The later task that opens the lake to the group (`g+rX`) adds nothing to a 0750 folder, so the two tasks do not undo each other and a second run stays without changes.

Decided: the lake is `ahto:ahto` 0750, set where the folder is made. The site and speed folders keep 0755, because Caddy serves them.

Built: the mode in `users.yml`, and a check in `scripts/deploy-check.sh ansible-docker` that reads both folders after a run and fails unless they are `750 root:ahto` and `750 ahto:ahto`. Before this, nothing tested the mode of either folder. The check runs in the `ansible-converge` workflow.

Not proven: no host was changed. A host set up earlier gets the new mode on its next run.

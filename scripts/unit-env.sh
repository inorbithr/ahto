#!/usr/bin/env bash
# unit-env.sh is sourced (by scripts/deploy.sh, on the server, as root) and defines unit_env: it
# reads the Environment of a systemd unit (default ahto) into the bash array `unitenv`, one
# NAME=value element each, so the caller passes "${unitenv[@]}" to env without word splitting
# or globbing: a value with a space or a * arrives as it is.
#
# `systemctl show -p Environment` prints the assignments separated by spaces, and wraps one that
# holds a space or a quote in double quotes. From systemd 247 a backslash goes only before " \ ` and $,
# and a control character is printed raw inside the quotes; \n and \t are read too. systemd 245 and
# older print no quotes at all, so a value with a space would split: the hosts run 247 or later. This reads
# exactly that and refuses anything else (another escape, an element without NAME=). It does not
# read EnvironmentFile=: the unit has none (deploy/ansible/roles/ahto/templates/ahto.service.j2),
# so a unit that has one is refused instead of half read.
unit_env() {
	local unit=${1:-ahto} files v cur='' quoted=0 has=0 c i
	unitenv=()
	files=$(systemctl show -p EnvironmentFiles --value "$unit")
	if [[ -n $files ]]; then
		echo "unit-env: $unit has EnvironmentFile= ($files); this reader does not load it" >&2
		return 1
	fi
	v=$(systemctl show -p Environment --value "$unit")
	for ((i = 0; i < ${#v}; i = i + 1)); do
		c=${v:i:1}
		if ((quoted)); then
			case $c in
			'"') quoted=0 ;;
			\\)
				i=$((i + 1))
				c=${v:i:1}
				case $c in
				n) cur+=$'\n' ;;
				t) cur+=$'\t' ;;
				'"' | \\ | '$' | '`') cur+=$c ;;
				*)
					echo "unit-env: the unit's Environment has the escape \\$c, which this reader does not know" >&2
					return 1
					;;
				esac
				;;
			*) cur+=$c ;;
			esac
		else
			case $c in
			'"')
				quoted=1
				has=1
				;;
			' ')
				if ((has)); then
					unitenv+=("$cur")
					cur='' has=0
				fi
				;;
			*)
				cur+=$c
				has=1
				;;
			esac
		fi
	done
	if ((quoted)); then
		echo "unit-env: the unit's Environment has an unclosed quote" >&2
		return 1
	fi
	if ((has)); then unitenv+=("$cur"); fi
	for c in ${unitenv[@]+"${unitenv[@]}"}; do
		[[ $c == [A-Za-z_]*=* ]] || { echo "unit-env: '$c' is not NAME=value" >&2; return 1; }
	done
}

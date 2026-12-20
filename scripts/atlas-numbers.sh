#!/usr/bin/env bash
# atlas-numbers.sh fails when the numbers of the atlas documents disagree:
#  (a) a document with front matter whose `number:` differs from the number in its file name
#      (atlas/rfc/0062-....md says `number: 61`, #1921);
#  (b) two files of one kind (prd, rfc, adr, studies) that share a file-name number, except
#      the historical pairs in ALLOW below.
# A file with no front matter (a line `---` first) is skipped. Usage: atlas-numbers.sh [atlas dir].
# Prints one line per problem. Exit 0 clean, 1 on a problem.
set -euo pipefail
cd "$(dirname "$0")/.."
dir=${1:-atlas}

# Pairs that already share a number. Files are cited by number, so none is renumbered.
# Each line is <kind>/<number>. Never add to this list.
ALLOW=(
	adr/0036     # historical pair, cited by number; never add to this list
	rfc/0025     # historical pair, cited by number; never add to this list
	studies/0023 # historical pair, cited by number; never add to this list
	studies/0024 # historical pair, cited by number; never add to this list
	studies/0025 # historical pair, cited by number; never add to this list
	studies/0037 # historical pair, cited by number; never add to this list
	studies/0057 # historical pair, cited by number; never add to this list
)

rc=0
for kind in prd rfc adr studies; do
	seen=""
	for f in "$dir/$kind"/[0-9]*.md; do
		[ -e "$f" ] || continue
		base=${f##*/}
		fn=$((10#${base%%-*}))
		key=$(printf '%s/%04d' "$kind" "$fn")
		# (b) a second file with the same file-name number
		case " $seen " in
		*" $fn "*)
			ok=0
			for a in "${ALLOW[@]}"; do [ "$a" = "$key" ] && ok=1; done
			if [ $ok = 0 ]; then
				echo "$f: another $kind file already has number $fn"
				rc=1
			fi
			;;
		esac
		seen="$seen $fn"
		# (a) front matter number against the file name
		[ "$(head -n 1 "$f")" = "---" ] || continue
		num=$(awk 'NR>1 && /^---/ {exit} /^number:/ {print $2; exit}' "$f")
		num=${num//[\"\']/}
		[ -n "$num" ] || continue
		case $num in
		*[!0-9]*)
			echo "$f: number is not a number: $num"
			rc=1
			continue
			;;
		esac
		if [ "$((10#$num))" != "$fn" ]; then
			echo "$f: front matter says number: $num, the file name says $fn"
			rc=1
		fi
	done
done
exit $rc

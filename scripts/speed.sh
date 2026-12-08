#!/usr/bin/env bash
# speed.sh measures the numbers on the site's Speed section and prints them as one JSON
# document (schema "ahto.speed/v1") on stdout; progress goes to stderr. The method is the
# one of atlas/studies/0008 ("Speed pass for the site"): golang/go pinned at 4f55df07,
# every number a fresh process with start-up included, the median of RUNS runs, and git
# reading the lake's own bare mirror with no global git config.
#
#   LAKE=<scratch dir> scripts/speed.sh > speed.json
#
# Settings (environment):
#   LAKE    the lake to measure; required. Never point it at a lake you care about: with
#           CRAWL=1 it is deleted and crawled again.
#   AHTO    the binary (default dist/ahto, from mise run build)
#   SOURCE  what to crawl (default https://github.com/golang/go); a local bare mirror of
#           golang/go works too and saves the download. The first crawl writes it to
#           <lake>/.speed-source and later runs default to it, because crawling another
#           source adds a second repository to the lake (and downloads it).
#   PIN     the commit (default 4f55df07b9744679e23218b5b277f6de9cb4bed7)
#   RUNS    runs per measure (default 5)
#   CRAWL   auto (crawl when LAKE has no lake yet, the default), 1 (delete LAKE and crawl)
#           or 0 (never crawl; crawl_first is null)
#   AUTHOR  the author email for author_commits (default the lake's most frequent author).
#           It is never printed.
#   LAKE2   the second lake of the shared_authors row (default <LAKE>.example); SOURCE2 and
#           PIN2 name what it crawls (golang/example at a pinned commit). CRAWL=0 leaves the row out.
#   ROWS    all (default) or tools: only the tool rows (get_file_*, search_*), the others null; a
#           quick check on an existing lake, never a document to publish
#   KIND    mac, server or linux (default mac on macOS, server elsewhere; linux is a Linux
#           box that is not the cloud server); LABEL overrides the machine label
#
# The tool rows (get_file_cold, get_file_warm, get_file_past_end, search_symbol, search_phrase,
# search_author) start a gateway of the script's own on a free loopback port; SEARCH_SYMBOL,
# SEARCH_PHRASE and SEARCH_AUTHOR (default: the author's name) choose the queries.
#
# The JSON holds no host name, address, path or email.
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
# shellcheck source=lib/host.sh source-path=SCRIPTDIR
. "$root/scripts/lib/host.sh"
: "${LAKE:?set LAKE to a scratch lake directory}"
A=${AHTO:-$root/dist/ahto}
SOURCE=${SOURCE:-$(cat "$LAKE/.speed-source" 2>/dev/null || echo https://github.com/golang/go)}
PIN=${PIN:-4f55df07b9744679e23218b5b277f6de9cb4bed7}
RUNS=${RUNS:-5}
CRAWL=${CRAWL:-auto}
P=${PIN:0:8} # the commit as the shown commands write it
F=src/runtime/proc.go # the busy file of the Wins rows and the tool rows
export GIT_CONFIG_GLOBAL=/dev/null
L=$LAKE

srv=""
cleanup() { rm -f "${cfg:-}"; stop_server; }
trap cleanup EXIT

say() { printf 'speed: %s\n' "$*" >&2; }
js() { perl -e 'my $s = shift; $s =~ s/(["\\])/\\$1/g; $s =~ s/\n/\\n/g; $s =~ s/\t/\\t/g; print "\"$s\""' "$1"; }
num() { if [[ -n ${1:-} ]]; then printf '%s' "$1"; else printf null; fi; }
du_bytes() { { du -sk "$1" 2>/dev/null || true; } | awk '{ printf "%.0f", $1 * 1024 }'; }

# procs prints "pid ppid cpu_s rss_kb" for every process. cpu_s is its CPU seconds so far; on
# Linux it also holds the children it reaped (/proc stat fields 14-17), macOS ps has no such sum.
procs() {
	if [[ $(uname) == Darwin ]]; then
		ps -A -o pid=,ppid=,time=,rss= | awk '{ n = split($3, p, ":"); s = 0; for (i = 1; i <= n; i++) s = s * 60 + p[i]; print $1, $2, s, $4 }'
	else
		{ cat /proc/[0-9]*/stat 2>/dev/null || true; } | awk -v tck="$(getconf CLK_TCK)" -v pg="$(getconf PAGESIZE)" \
			'{ s = $0; sub(/^.*\) /, "", s); split(s, f, " "); print $1, f[2], (f[12] + f[13] + f[14] + f[15]) / tck, f[22] * pg / 1024 }'
	fi
}

# tree_tick <pid> <state> prints "cpu_s rss_kb n" for the processes under <pid> (not <pid>
# itself): the CPU seconds they used since the last tick, their resident memory and how many
# they are. <state> keeps each one's CPU seconds between ticks, so a process that ends drops
# out without taking its earlier seconds with it.
tree_tick() {
	touch "$2"
	procs | awk -v root="$1" -v state="$2" -v out="$2.new" 'FILENAME == state { was[$1] = $2; next }
		{ kids[$2] = kids[$2] " " $1; cpu[$1] = $3; rss[$1] = $4 }
		END { q = root; c = 0; r = 0; n = 0; printf "" >out
			while (q != "") { split(q, h, " "); q = ""; for (i in h) { k = split(kids[h[i]], ks, " ")
				for (j = 1; j <= k; j++) { p = ks[j]; d = cpu[p] - was[p]; c += d < 0 ? cpu[p] : d; r += rss[p]; n++
					print p, cpu[p] >out; q = q " " p } } }
			printf "%.2f %.0f %d\n", c, r, n }' "$2" - && mv -f "$2.new" "$2"
}

# sample_tree <pid> <dir> <out> appends "t cpu_s rss_kb disk_bytes" to <out> about every 2 s
# while <pid> runs: seconds since the start, then tree_tick and du of <dir>.
sample_tree() {
	local pid=$1 dir=$2 out=$3 t0 t u
	set +e
	t0=$(perl -MTime::HiRes=time -e 'printf "%.2f", time')
	while kill -0 "$pid" 2>/dev/null; do
		sleep 2
		t=$(perl -MTime::HiRes=time -e 'printf "%.2f", time - shift' "$t0")
		u=$(tree_tick "$pid" "$out.state")
		[[ -z $u || ${u##* } == 0 ]] && continue # the crawl ended during the sleep
		printf '%s %s %s\n' "$t" "${u% *}" "$(du_bytes "$dir")" >>"$out"
	done
	rm -f "$out.state" "$out.state.new"
}

# samples_json <file> <cpus> is sample_tree's lines as [t_s, cpu_pct, rss_bytes, disk_bytes]
# rows, at most 600, thinned evenly. cpu_pct is the share of all cores since the row before,
# so a thinned row averages its whole interval.
samples_json() {
	awk -v cpus="$2" -v max=600 -v n=0 'NF == 4 { t[n] = $1; s += $2; c[n] = s; r[n] = $3; d[n] = $4; n++ }
		END { m = n > max ? max : n; pt = 0; pc = 0; printf "["
			for (i = 0; i < m; i++) { j = n > max ? int(i * (n - 1) / (m - 1) + 0.5) : i
				p = t[j] > pt ? (c[j] - pc) / (t[j] - pt) / cpus * 100 : 0
				if (p > 100) p = 100
				printf "%s[%.1f,%.1f,%.0f,%.0f]", i ? "," : "", t[j], p, r[j] * 1024, d[j]; pt = t[j]; pc = c[j] }
			printf "]" }' "$1"
}

# measure <runs> <cmd...> prints "median min max" and then every run, in seconds. Timing
# happens in one perl process around fork and exec, so no helper start-up is counted.
measure() {
	perl -MTime::HiRes=time -e '
		my $n = shift; my @t;
		open(my $out, ">&", \*STDOUT) or die; open(my $err, ">&", \*STDERR) or die;
		open(STDOUT, ">", "/dev/null"); open(STDERR, ">", "/dev/null");
		for (1 .. $n) {
			my $s = time; my $rc = system(@ARGV); my $d = time - $s;
			if ($rc != 0) { print $err "speed: exit $rc from $ARGV[0] $ARGV[1]\n"; exit 1 }
			push @t, $d;
		}
		my @s = sort { $a <=> $b } @t; my $m = @s % 2 ? $s[$#s / 2] : ($s[@s / 2 - 1] + $s[@s / 2]) / 2;
		printf $out "%.4f %.4f %.4f %s\n", $m, $s[0], $s[-1], join(",", map { sprintf "%.4f", $_ } @t);
	' "$RUNS" "$@"
}

# timing <cmd...> is the JSON fields of measure's result.
timing() {
	local r m lo hi all
	r=$(measure "$@") || { printf '"median_s":null,"min_s":null,"max_s":null,"runs_s":[]'; return; }
	read -r m lo hi all <<<"$r"
	printf '"median_s":%s,"min_s":%s,"max_s":%s,"runs_s":[%s]' "$m" "$lo" "$hi" "$all"
}

row() { # row <rows> <command shown> <git object or null> <timing fields> [extra fields]
	local rows=$1 shown=$2 git=$3 t=$4 extra=${5:-}
	printf '{%s,"rows":%s,"git":%s,"command":%s%s}' "$t" "$(num "$rows")" "$git" "$(js "$shown")" "$extra"
}

gitrow() { # gitrow <rows> <command shown> <timing fields>
	printf '{%s,"rows":%s,"command":%s}' "$3" "$(num "$1")" "$(js "$2")"
}

sql() { "$A" --lake "$L" --log-level error query sql "$1" -o csv 2>/dev/null | tail -1; }

# The machine, without its name or address.
measured_at=$(date -u +%FT%TZ)
load_start=$(loadavg)
if [[ $(uname) == Darwin ]]; then
	kind=${KIND:-mac}
	cpus=$(sysctl -n hw.ncpu)
	mem_gb=$(( $(sysctl -n hw.memsize) / 1073741824 ))
	os="macOS $(sw_vers -productVersion)"
	label=${LABEL:-"$(sysctl -n machdep.cpu.brand_string), ${mem_gb} GB"}
	timecmd=(/usr/bin/time -lp)
else
	kind=${KIND:-server}
	cpus=$(nproc)
	mem_gb=$(awk '/MemTotal/ {printf "%.1f", $2 / 1048576}' /proc/meminfo)
	os="$(. /etc/os-release && echo "$PRETTY_NAME"), Linux $(uname -r)"
	gb=$(awk -v m="$mem_gb" 'BEGIN { printf "%d", (m == int(m)) ? m : int(m) + 1 }')
	if [[ $kind == linux ]]; then label=${LABEL:-"Linux box, ${cpus} CPUs, ${gb} GB"}
	else label=${LABEL:-"Cloud server, ${cpus} vCPU, ${gb} GB"}; fi
	timecmd=(/usr/bin/time -f 'real %e\nuser %U\nsys %S\nrss_kb %M')
fi
git_version=$(git --version | awk '{print $3}')
ahto_commit=$("$A" --version | awk '{print $NF}')
if [[ $SOURCE == https://* ]]; then remote=${SOURCE#https://}; else remote="a local bare mirror of golang/go"; fi
crawl=("$A" --lake "$L" --log-level error crawl --commit "$PIN" --baseline none "$SOURCE")
crawl_shown="ahto crawl --commit $P --baseline none $( [[ $SOURCE == https://* ]] && echo "$SOURCE" || echo '<mirror>')"

# The first crawl: one run, wall time, CPU seconds, peak RSS, the Parquet, lake and mirror on
# disk, and samples of its CPU, memory and disk over time (sample_tree, every 2 s).
crawl_first=null
repos_cost=""
if [[ $CRAWL == 1 || ( $CRAWL == auto && ! -e $L/LAKE ) ]]; then
	if [[ -e $L && ! -e $L/LAKE && -n $(ls -A "$L") ]]; then
		say "LAKE is a non-empty directory that is not a lake; not deleting it"; exit 1
	fi
	rm -rf "$L"
	say "crawl_first"
	tf=$(mktemp) sf=$(mktemp)
	"${timecmd[@]}" "${crawl[@]}" >/dev/null 2>"$tf" &
	cpid=$!
	sample_tree "$cpid" "$L" "$sf" &
	spid=$!
	rc=0
	wait "$cpid" || rc=$?
	kill "$spid" 2>/dev/null || true
	wait "$spid" 2>/dev/null || true
	if (( rc != 0 )); then say "crawl_first: exit $rc"; cat "$tf" >&2; rm -f "$tf" "$sf" "$sf".state*; exit "$rc"; fi
	real=$(awk '$1 == "real" {print $2}' "$tf" | tail -1)
	cpu_user=$(awk '$1 == "user" {print $2}' "$tf" | tail -1)
	cpu_sys=$(awk '$1 == "sys" {print $2}' "$tf" | tail -1)
	rss=$(awk '/maximum resident set size/ {print $1} $1 == "rss_kb" {print $2 * 1024}' "$tf" | tail -1)
	samples=$(samples_json "$sf" "$cpus")
	rm -f "$tf" "$sf" "$sf".state*
	printf '%s\n' "$SOURCE" >"$L/.speed-source"
	parquet=$(find "$L" -name '*.parquet' -print0 | perl -0ne 'chomp; $s += -s $_; END { print $s + 0 }')
	lake_bytes=$(du_bytes "$L")
	mirror_bytes=$(du_bytes "$L/git")
	commits=$(sql "select count(*) from commits")
	crawl_first=$(row "$commits" "$crawl_shown" null \
		"$(printf '"median_s":%s,"min_s":%s,"max_s":%s,"runs_s":[%s]' "$real" "$real" "$real" "$real")" \
		",\"parquet_bytes\":$parquet,\"peak_rss_bytes\":$rss,\"cpu_user_s\":$(num "$cpu_user"),\"cpu_sys_s\":$(num "$cpu_sys"),\"lake_bytes\":$(num "$lake_bytes"),\"mirror_bytes\":$(num "$mirror_bytes"),\"samples\":$samples,\"remote\":$(js "$remote")")
	repos_cost="\"repos_cost\":{\"golang/go\":{\"bytes_on_disk\":$parquet,\"peak_rss_bytes\":$rss}},"
fi

M=$(find "$L/git" -maxdepth 1 -name '*.git' | head -1)
[[ -n $M ]] || { say "no mirror under the lake"; exit 1; }
nrepos=$(sql "select count(*) from repositories where removed_run is null")
[[ $nrepos == 1 ]] || { say "the lake holds $nrepos repositories; the speed rows need exactly one"; exit 1; }
commits=$(sql "select count(*) from commits")
files=$(git -C "$M" ls-tree -r "$PIN" | wc -l | tr -d ' ')
AUTHOR=${AUTHOR:-$(sql "select author_email from commits group by 1 order by count(*) desc, 1 limit 1")}

shared_row=""
if [[ ${ROWS:-all} == all ]]; then
	say "floor"
	floor=$(row 1 'ahto query sql "SELECT 1"' null "$(timing "$A" --lake "$L" --log-level error query sql "SELECT 1")")

	say "calls_by_package"
	q_calls="select import_path, count(*) as calls from calls where import_path is not null group by 1 order by 2 desc limit 5"
	calls_by_package=$(row "$(sql "select count(*) from calls")" "ahto query sql \"$q_calls\"" null \
		"$(timing "$A" --lake "$L" --log-level error query sql "$q_calls")")

	say "commits_authors_merges"
	q_cam="select count(*) as commits, count(distinct author_email) as authors, count(*) filter (where parent_count > 1) as merges from commits"
	IFS=, read -r _ cam_authors cam_merges <<<"$(sql "$q_cam")"
	commits_authors_merges=$(row "$commits" "ahto query sql \"$q_cam\"" null \
		"$(timing "$A" --lake "$L" --log-level error query sql "$q_cam")" \
		",\"authors\":$(num "$cam_authors"),\"merges\":$(num "$cam_merges")")

	say "crawl_again"
	crawl_again=$(row "" "$crawl_shown" null "$(timing "${crawl[@]}")" ",\"remote\":$(js "$remote")")

	say "history_file"
	hist=("$A" --lake "$L" --log-level error history --at "$PIN" src/runtime/proc.go)
	hist_rows=$("${hist[@]}" -o jsonl 2>/dev/null | wc -l | tr -d ' ')
	ghist=(git -C "$M" log --no-renames --first-parent --format=%H "$PIN" -- src/runtime/proc.go)
	gfollow=(git -C "$M" log --follow --format=%H "$PIN" -- src/runtime/proc.go)
	history_file=$(row "$hist_rows" "ahto history --at $P src/runtime/proc.go" \
		"$(gitrow "$("${ghist[@]}" | wc -l | tr -d ' ')" "git log --no-renames --first-parent --format=%H $P -- src/runtime/proc.go" "$(timing "${ghist[@]}")")" \
		"$(timing "${hist[@]}")" \
		",\"git_follow\":$(gitrow "$("${gfollow[@]}" | wc -l | tr -d ' ')" "git log --follow --format=%H $P -- src/runtime/proc.go" "$(timing "${gfollow[@]}")")")

	say "author_commits"
	q_author="SELECT commit_oid, author_ts, message FROM commits WHERE author_email = '$AUTHOR' ORDER BY author_ts DESC"
	gauthor=(git -C "$M" log "--author=$AUTHOR" "--format=%H %at %s" "$PIN")
	author_commits=$(row "$(sql "select count(*) from commits where author_email = '$AUTHOR'")" \
		"ahto query sql \"SELECT commit_oid, author_ts, message FROM commits WHERE author_email = '<author>' ORDER BY author_ts DESC\"" \
		"$(gitrow "$("${gauthor[@]}" | wc -l | tr -d ' ')" "git log --author=<author> --format='%H %at %s' $P" "$(timing "${gauthor[@]}")")" \
		"$(timing "$A" --lake "$L" --log-level error query sql "$q_author")")

	# The questions of the site's Wins table, each as ahto answers it and as git and a
	# shell pipeline answer it. F is a busy file, D a busy directory, T0 a year before
	# the pinned commit.
	D=src/net/http
	T0=$(( $(git -C "$M" show -s --format=%ct "$PIN") - 365 * 86400 ))
	lines() { "$@" 2>/dev/null | wc -l | tr -d ' '; }
	fn() { "$A" --lake "$L" --log-level error function call "$@"; }

	say "owners_12m"
	q_owners="SELECT author_name, count(*) AS commits FROM path_changes WHERE path = '$F' AND author_ts >= $T0 GROUP BY 1 ORDER BY 2 DESC, 1 LIMIT 5"
	g_owners="git -C '$M' log --since=@$T0 --format=%an $PIN -- $F | sort | uniq -c | sort -rn | head -5"
	owners_12m=$(row "$(lines "$A" --lake "$L" --log-level error query sql "$q_owners" -o jsonl)" \
		"ahto query sql \"SELECT author_name, count(*) AS commits FROM path_changes WHERE path = '$F' AND author_ts >= <a year before $P> GROUP BY 1 ORDER BY 2 DESC, 1 LIMIT 5\"" \
		"$(gitrow "$(lines bash -c "$g_owners")" "git log --since=<a year before $P> --format=%an $P -- $F | sort | uniq -c | sort -rn | head -5" "$(timing bash -c "$g_owners")")" \
		"$(timing "$A" --lake "$L" --log-level error query sql "$q_owners")")

	say "co_change"
	g_co="git -C '$M' log --format=%H $PIN -- $F | git -C '$M' log --no-walk --stdin --format= --name-only | sort | uniq -c | sort -rn | grep -v \" $F\$\" | head -10"
	co_change=$(row "$(lines fn co_changes "path=$F" limit=10 -o jsonl)" "ahto function call co_changes path=$F limit=10" \
		"$(gitrow "$(lines bash -c "$g_co")" "git log --format=%H $P -- $F | git log --no-walk --stdin --format= --name-only | sort | uniq -c | sort -rn | grep -v \" $F\$\" | head -10" "$(timing bash -c "$g_co")")" \
		"$(timing "$A" --lake "$L" --log-level error function call co_changes "path=$F" limit=10)")

	say "explain_symbol"
	explain_symbol=$(row "$(lines fn explain_symbol name=ServeMux.Handle -o jsonl)" "ahto function call explain_symbol name=ServeMux.Handle" null \
		"$(timing "$A" --lake "$L" --log-level error function call explain_symbol name=ServeMux.Handle)")

	say "hot_spots"
	g_hot="git -C '$M' log --first-parent --format= --name-only $PIN | sort | uniq -c | sort -rn | head -10"
	hot_spots=$(row "$(lines fn hot_files limit=10 -o jsonl)" "ahto function call hot_files limit=10" \
		"$(gitrow "$(lines bash -c "$g_hot")" "git log --first-parent --format= --name-only $P | sort | uniq -c | sort -rn | head -10" "$(timing bash -c "$g_hot")")" \
		"$(timing "$A" --lake "$L" --log-level error function call hot_files limit=10)")

	# lone_maintainer (atlas/rfc/0010, 2026-12-08): the files of the tree that changed at least 3 times
	# on the main line, all by one author. git has no such command: one log with the author of each
	# commit and its files, a count of distinct authors per file in awk, and the tree's file list to
	# drop the files that are gone. ahto also leaves out files whose role is generated or vendor,
	# which git cannot see; the counts can differ by those files, and by .mailmap, which ahto applies.
	say "lone_maintainer"
	g_lone="awk 'NR == FNR { t[\$0]; next } /^\\037/ { a = \$0; next } NF { if (!((\$0, a) in s)) { s[\$0, a]; na[\$0]++ } c[\$0]++ } END { for (f in c) if ((f in t) && c[f] >= 3 && na[f] == 1) print f }' <(git -C '$M' ls-tree -r --name-only $PIN) <(git -C '$M' log --first-parent --no-renames --format=%x1f%ae --name-only $PIN) | grep -Ev '^vendor/|/vendor/' | sort"
	lone_maintainer=$(row "$(lines fn lone_maintainer limit=10000 -o jsonl)" "ahto function call lone_maintainer limit=10000" \
		"$(gitrow "$(lines bash -c "$g_lone")" "git log --first-parent --no-renames --format=%x1f%ae --name-only $P | awk <files with at least 3 commits, all by one author, still in the tree>" "$(timing bash -c "$g_lone")")" \
		"$(timing "$A" --lake "$L" --log-level error function call lone_maintainer limit=10000)")

	say "dir_reviewers"
	q_rev="SELECT trim(regexp_replace(l, '^Reviewed-by:\\s*|\\s*<.*$', '', 'g')) AS reviewer, count(*) AS reviews
	FROM (SELECT unnest(string_split(message, chr(10))) AS l FROM commits
	      WHERE commit_oid IN (SELECT commit_oid FROM path_changes WHERE starts_with(path, '$D/')))
	WHERE starts_with(l, 'Reviewed-by:') GROUP BY 1 ORDER BY 2 DESC, 1 LIMIT 5"
	g_rev="git -C '$M' log --format=%B $PIN -- $D | grep '^Reviewed-by:' | sed 's/ <.*//' | sort | uniq -c | sort -rn | head -5"
	dir_reviewers=$(row "$(lines "$A" --lake "$L" --log-level error query sql "$q_rev" -o jsonl)" \
		"ahto query sql \"<Reviewed-by: lines of the commits under $D/, counted>\"" \
		"$(gitrow "$(lines bash -c "$g_rev")" "git log --format=%B $P -- $D | grep '^Reviewed-by:' | sed 's/ <.*//' | sort | uniq -c | sort -rn | head -5" "$(timing bash -c "$g_rev")")" \
		"$(timing "$A" --lake "$L" --log-level error query sql "$q_rev")")

	say "security_fixes"
	g_sec="git -C '$M' log -i -E --grep='CVE-[0-9]{4}-[0-9]+' --format=%H $PIN"
	security_fixes=$(row "$(fn security_fix_commits limit=1000 -o csv 2>/dev/null | awk -F, 'NR == 1 { for (i = 1; i <= NF; i++) if ($i == "commit_oid") c = i; next } c { print $c }' | sort -u | wc -l | tr -d ' ')" \
		"ahto function call security_fix_commits limit=1000" \
		"$(gitrow "$(lines bash -c "$g_sec")" "git log -i -E --grep='CVE-[0-9]{4}-[0-9]+' --format=%H $P" "$(timing bash -c "$g_sec")")" \
		"$(timing "$A" --lake "$L" --log-level error function call security_fix_commits limit=1000)")

	# files --at: the plain form is answered from the lake's listing cache once a
	# listing has been printed; --log-level is a form the cache path leaves to cli, which
	# lists the tree every time (it writes the cache but never reads it).
	say "files_at"
	gls=(git -C "$M" ls-tree -r "$PIN")
	gls_t=$(timing "${gls[@]}")
	gitls=$(gitrow "$files" "git ls-tree -r $P" "$gls_t")
	files_at_cold=$(row "$("$A" --lake "$L" --log-level error files --at "$PIN" -o jsonl 2>/dev/null | wc -l | tr -d ' ')" \
		"ahto --log-level error files --at $P" "$gitls" \
		"$(timing "$A" --lake "$L" --log-level error files --at "$PIN")")
	"$A" --lake "$L" files --at "$PIN" >/dev/null 2>&1 # fills the cache
	files_at_cached=$(row "$("$A" --lake "$L" files --at "$PIN" -o jsonl 2>/dev/null | wc -l | tr -d ' ')" \
		"ahto files --at $P" "$gitls" "$(timing "$A" --lake "$L" files --at "$PIN")")

	# Several repositories (atlas/rfc/0031, 2026-12-01): the authors who wrote in both
	# golang/go and golang/example. ahto reads the two lakes as one (settings `locations:`)
	# in one SQL; git needs a log in each repository and a join of the two lists. The second
	# lake is LAKE2 (default <LAKE>.example), crawled at PIN2 when it is missing (CRAWL=0
	# leaves the row out).
	L2=${LAKE2:-$L.example}
	SOURCE2=${SOURCE2:-https://github.com/golang/example}
	PIN2=${PIN2:-7f05d217867b2af52b0a28c6d1c91df97e1b5b39}
	if [[ $CRAWL == 1 || ( $CRAWL != 0 && ! -e $L2/LAKE ) ]]; then
		if [[ -e $L2 && ! -e $L2/LAKE && -n $(ls -A "$L2") ]]; then
			say "LAKE2 is a non-empty directory that is not a lake; not deleting it"; exit 1
		fi
		rm -rf "$L2"
		say "crawl the second lake"
		"$A" --lake "$L2" --log-level error crawl --commit "$PIN2" --baseline none "$SOURCE2" >/dev/null
	fi
	if [[ -e $L2/LAKE ]]; then
		say "shared_authors"
		M2=$(find "$L2/git" -maxdepth 1 -name '*.git' | head -1)
		cfg=$(mktemp)
		printf 'lake:\n  dir: %s\n  locations:\n    - dir: %s\n      repos: [github.com/golang/example]\n' "$L" "$L2" >"$cfg"
		q_shared="SELECT count(*) AS shared_authors FROM (
	  SELECT author_email FROM commits_of((SELECT repo_id FROM repositories WHERE identity_key <> 'github.com/golang/example'))
	  INTERSECT
	  SELECT author_email FROM commits_of((SELECT repo_id FROM repositories WHERE identity_key = 'github.com/golang/example')))"
		ahto_shared=("$A" --config "$cfg" --log-level error query sql "$q_shared")
		g_shared="comm -12 <(git -C '$M' log --format=%ae $PIN | sort -u) <(git -C '$M2' log --format=%ae $PIN2 | sort -u) | wc -l"
		shared_n=$("${ahto_shared[@]}" -o csv 2>/dev/null | tail -1)
		git_n=$(bash -c "$g_shared" | tr -d ' ')
		[[ $shared_n == "$git_n" ]] || say "shared_authors: ahto says $shared_n, git says $git_n"
		shared_row=$(row "$shared_n" "ahto query sql \"<the authors of the pinned golang/go and golang/example, in both>\" (two lakes)" \
			"$(gitrow "$git_n" "comm -12 <(git log --format=%ae $P | sort -u) <(git -C <example> log --format=%ae ${PIN2:0:8} | sort -u)" "$(timing bash -c "$g_shared")")" \
			"$(timing "${ahto_shared[@]}")")
		shared_row="\"shared_authors\":$shared_row,"
	fi

else # ROWS=tools: only the tool rows below (a quick check, not a document to publish)
	floor=null
	calls_by_package=null
	commits_authors_merges=null
	crawl_again=null
	history_file=null
	author_commits=null
	owners_12m=null
	co_change=null
	explain_symbol=null
	hot_spots=null
	lone_maintainer=null
	dir_reviewers=null
	security_fixes=null
	files_at_cached=null
	files_at_cold=null
fi

# The tool calls of an agent (atlas/studies/0031, "G26 follow-up: source_search"): the REST
# routes behind source_get_file and source_search, on a gateway of this script's own (a free
# loopback port, stopped at the end). Each timing is a fresh curl process against it, so the
# client start-up is in every number, as in the rows above. The first GetFile of a fresh
# gateway is the cold row (one run); the others are the median of RUNS runs after one priming
# call. The query texts are never printed: the shown commands name them <symbol>, <phrase>
# and <author>.
stop_server() {
	[[ -n $srv ]] || return 0
	kill "$srv" 2>/dev/null || true
	wait "$srv" 2>/dev/null || true
	srv=""
}
start_server() {
	stop_server
	local port i
	port=$(perl -MIO::Socket::INET -e '$s = IO::Socket::INET->new(Listen => 1, LocalAddr => "127.0.0.1", LocalPort => 0) or die; print $s->sockport')
	"$A" --lake "$L" --log-level error serve --listen "127.0.0.1:$port" --no-ui --otlp-listen off >/dev/null 2>&1 &
	srv=$!
	base=http://127.0.0.1:$port
	for ((i = 0; i < 120; i++)); do
		curl -fs -o /dev/null "$base/v1/source/repositories" 2>/dev/null && return 0
		kill -0 "$srv" 2>/dev/null || break
		sleep 0.5
	done
	say "the gateway did not start"; exit 1
}
# qa <name=value>... sets QA to the --data-urlencode arguments of a GET; rest prints the answer,
# rest_t the timing fields of a fresh curl and rest_status the HTTP status.
qa() { QA=(); local x; for x in "$@"; do QA+=(--data-urlencode "$x"); done; }
rest() { local p=$1; shift; qa "$@"; curl -s -G "$base$p" "${QA[@]}"; }
rest_t() { local p=$1; shift; qa "$@"; timing curl -s -o /dev/null -G "$base$p" "${QA[@]}"; }
rest_status() { local p=$1; shift; qa "$@"; curl -s -o /dev/null -w '%{http_code}' -G "$base$p" "${QA[@]}"; }

SEARCH_SYMBOL=${SEARCH_SYMBOL:-ListenAndServeTLS}
SEARCH_PHRASE=${SEARCH_PHRASE:-func main}
SEARCH_AUTHOR=${SEARCH_AUTHOR:-$(sql "select author_name from commits where author_email = '$AUTHOR' limit 1")}
GF_LAST=100 # the lines read from F
gf=(commit="$PIN" path="$F" content=true start_line=1 end_line="$GF_LAST")
gf_lines() { rest /v1/source/file "${gf[@]}" | perl -MJSON::PP -e 'my $d = decode_json(join "", <STDIN>); exit 1 unless defined $d->{text}; my @l = split /\n/, $d->{text}; print scalar @l' || { say "get_file: the answer holds no text"; exit 1; }; }
gf_git=$(gitrow "$GF_LAST" "git show $P:$F | head -$GF_LAST" "$(timing bash -c "git -C '$M' show '$PIN:$F' | head -$GF_LAST")")

say "get_file_cold"
start_server
get_file_cold=$(row "$GF_LAST" "source_get_file src/runtime/proc.go lines 1-$GF_LAST (the first call of a fresh gateway)" "$gf_git" \
	"$(RUNS=1 rest_t /v1/source/file "${gf[@]}")")
say "get_file_warm"
get_file_warm=$(row "$(gf_lines)" "source_get_file src/runtime/proc.go lines 1-$GF_LAST" "$gf_git" "$(rest_t /v1/source/file "${gf[@]}")")

# A start_line past the end of the file is refused; the row times the refusal (http_status).
say "get_file_past_end"
pe=(commit="$PIN" path="$F" content=true start_line=10000000)
get_file_past_end=$(row 0 "source_get_file src/runtime/proc.go start_line past the end" null "$(rest_t /v1/source/file "${pe[@]}")" \
	",\"http_status\":$(rest_status /v1/source/file "${pe[@]}")")

# source_search over every kind, 3 hits of each (the method of the study).
search_row() { # search_row <text> <shown> prints the row
	local q=(text="$1" limit=3)
	local n
	n=$(rest /v1/source/search "${q[@]}" | perl -MJSON::PP -e 'my $d = decode_json(join "", <STDIN>); exit 1 unless $d->{groups}; my $n = 0; $n += @{$_->{hits} // []} for @{$d->{groups}}; print $n') || { say "search: the answer holds no groups"; exit 1; }
	row "$n" "source_search $2 limit=3 (every kind)" null "$(rest_t /v1/source/search "${q[@]}")"
}
say "search_symbol"
search_symbol=$(search_row "$SEARCH_SYMBOL" "<symbol>")
say "search_phrase"
search_phrase=$(search_row "$SEARCH_PHRASE" "<phrase>")
say "search_author"
search_author=$(search_row "$SEARCH_AUTHOR" "<author>")
stop_server

say "load average $load_start at the start, $(loadavg) at the end"
cat <<EOF
{"schema":"ahto.speed/v1",
"machine":{"kind":$(js "$kind"),"label":$(js "$label"),"os":$(js "$os"),"cpus":$cpus,"memory_gb":$mem_gb},
"measured_at":$(js "$measured_at"),
"ahto":{"commit":$(js "$ahto_commit")},
"git_version":$(js "$git_version"),
"repo":{"name":"golang/go","commit":$(js "$PIN"),"commits":$(num "$commits"),"files":$(num "$files")},
"runs":$RUNS,
"load_avg":$load_start,
$repos_cost
"rows":{
"calls_by_package":$calls_by_package,
"commits_authors_merges":$commits_authors_merges,
"crawl_again":$crawl_again,
"crawl_first":$crawl_first,
"history_file":$history_file,
"author_commits":$author_commits,
"owners_12m":$owners_12m,
"co_change":$co_change,
"explain_symbol":$explain_symbol,
"hot_spots":$hot_spots,
"lone_maintainer":$lone_maintainer,
"dir_reviewers":$dir_reviewers,
"security_fixes":$security_fixes,
"files_at_cached":$files_at_cached,
"files_at_cold":$files_at_cold,
$shared_row"get_file_cold":$get_file_cold,
"get_file_warm":$get_file_warm,
"get_file_past_end":$get_file_past_end,
"search_symbol":$search_symbol,
"search_phrase":$search_phrase,
"search_author":$search_author,
"floor":$floor}}
EOF

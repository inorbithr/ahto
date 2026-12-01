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
#   KIND    mac or server (default mac on macOS, server elsewhere); LABEL overrides the
#           machine label
#
# The JSON holds no host name, address, path or email.
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
: "${LAKE:?set LAKE to a scratch lake directory}"
A=${AHTO:-$root/dist/ahto}
SOURCE=${SOURCE:-$(cat "$LAKE/.speed-source" 2>/dev/null || echo https://github.com/golang/go)}
PIN=${PIN:-4f55df07b9744679e23218b5b277f6de9cb4bed7}
RUNS=${RUNS:-5}
CRAWL=${CRAWL:-auto}
P=${PIN:0:8} # the commit as the shown commands write it
export GIT_CONFIG_GLOBAL=/dev/null
L=$LAKE

say() { printf 'speed: %s\n' "$*" >&2; }
js() { perl -e 'my $s = shift; $s =~ s/(["\\])/\\$1/g; $s =~ s/\n/\\n/g; $s =~ s/\t/\\t/g; print "\"$s\""' "$1"; }
num() { if [[ -n ${1:-} ]]; then printf '%s' "$1"; else printf null; fi; }
loadavg() {
	if [[ $(uname) == Darwin ]]; then sysctl -n vm.loadavg | tr -d '{}' | awk '{print $1}'
	else awk '{print $1}' /proc/loadavg; fi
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
	label=${LABEL:-"Cloud server, ${cpus} vCPU, $(awk -v m="$mem_gb" 'BEGIN { printf "%d", (m == int(m)) ? m : int(m) + 1 }') GB"}
	timecmd=(/usr/bin/time -f 'real %e\nrss_kb %M')
fi
git_version=$(git --version | awk '{print $3}')
ahto_commit=$("$A" --version | awk '{print $NF}')
if [[ $SOURCE == https://* ]]; then remote=${SOURCE#https://}; else remote="a local bare mirror of golang/go"; fi
crawl=("$A" --lake "$L" --log-level error crawl --commit "$PIN" --baseline none "$SOURCE")
crawl_shown="ahto crawl --commit $P --baseline none $( [[ $SOURCE == https://* ]] && echo "$SOURCE" || echo '<mirror>')"

# The first crawl: one run, wall time, peak RSS and the Parquet on disk.
crawl_first=null
repos_cost=""
if [[ $CRAWL == 1 || ( $CRAWL == auto && ! -e $L/LAKE ) ]]; then
	if [[ -e $L && ! -e $L/LAKE && -n $(ls -A "$L") ]]; then
		say "LAKE is a non-empty directory that is not a lake; not deleting it"; exit 1
	fi
	rm -rf "$L"
	say "crawl_first"
	tf=$(mktemp)
	"${timecmd[@]}" "${crawl[@]}" >/dev/null 2>"$tf"
	real=$(awk '$1 == "real" {print $2}' "$tf" | tail -1)
	rss=$(awk '/maximum resident set size/ {print $1} $1 == "rss_kb" {print $2 * 1024}' "$tf" | tail -1)
	rm -f "$tf"
	printf '%s\n' "$SOURCE" >"$L/.speed-source"
	parquet=$(find "$L" -name '*.parquet' -print0 | perl -0ne 'chomp; $s += -s $_; END { print $s + 0 }')
	commits=$(sql "select count(*) from commits")
	crawl_first=$(row "$commits" "$crawl_shown" null \
		"$(printf '"median_s":%s,"min_s":%s,"max_s":%s,"runs_s":[%s]' "$real" "$real" "$real" "$real")" \
		",\"parquet_bytes\":$parquet,\"peak_rss_bytes\":$rss,\"remote\":$(js "$remote")")
	repos_cost="\"repos_cost\":{\"golang/go\":{\"bytes_on_disk\":$parquet,\"peak_rss_bytes\":$rss}},"
fi

M=$(find "$L/git" -maxdepth 1 -name '*.git' | head -1)
[[ -n $M ]] || { say "no mirror under the lake"; exit 1; }
nrepos=$(sql "select count(*) from repositories where removed_run is null")
[[ $nrepos == 1 ]] || { say "the lake holds $nrepos repositories; the speed rows need exactly one"; exit 1; }
commits=$(sql "select count(*) from commits")
files=$(git -C "$M" ls-tree -r "$PIN" | wc -l | tr -d ' ')
AUTHOR=${AUTHOR:-$(sql "select author_email from commits group by 1 order by count(*) desc, 1 limit 1")}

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
F=src/runtime/proc.go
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

say "hot_spots"
g_hot="git -C '$M' log --first-parent --format= --name-only $PIN | sort | uniq -c | sort -rn | head -10"
hot_spots=$(row "$(lines fn hot_files limit=10 -o jsonl)" "ahto function call hot_files limit=10" \
	"$(gitrow "$(lines bash -c "$g_hot")" "git log --first-parent --format= --name-only $P | sort | uniq -c | sort -rn | head -10" "$(timing bash -c "$g_hot")")" \
	"$(timing "$A" --lake "$L" --log-level error function call hot_files limit=10)")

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
shared_row=""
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
	trap 'rm -f "$cfg"' EXIT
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
"hot_spots":$hot_spots,
"dir_reviewers":$dir_reviewers,
"security_fixes":$security_fixes,
"files_at_cached":$files_at_cached,
"files_at_cold":$files_at_cold,
$shared_row"floor":$floor}}
EOF

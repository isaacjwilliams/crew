#!/usr/bin/env bash
# crew-guard write guard allow/block table, plus the permission config it relies on.
. "$(dirname "$0")/lib.sh"

SB=$(new_sandbox guard)
isolate_home "$SB/home"
# crew's source, for the checks that the agents' prompts agree with it.
# shellcheck disable=SC2034  # read inside check strings
SRC=$(cat "$REPO_DIR"/cmd/crew/*.go)
L=$SB/ledger; make_home "$L"
G=$L/bin/crew-guard
M=$SB/main; W=$SB/wt
git init -q "$M" && git -C "$M" commit -q --allow-empty -m init && git -C "$M" worktree add -q -b agent/x "$W" 2>/dev/null

# w EXPECT ROLE CWD PATH [CLAUDE_PROJECT_DIR]
w() {
  local exp=$1 role=$2 dir=$3 p=$4 pd=${5:-} json out rc got
  json=$(jq -n --arg p "$p" --arg d "$dir" '{cwd:$d,tool_input:{file_path:$p}}')
  out=$(printf '%s' "$json" | CLAUDE_PROJECT_DIR=$pd CREW_HOME=$L "$G" "$role" 2>&1); rc=$?
  case $rc in 0) got=allow ;; 2) got=block ;; *) got="exit $rc" ;; esac
  check "$role [$exp, got $got]: $p (cwd $dir)${out:+ → $out}" "[[ $got == $exp ]]"
}

# --- exit 0 allows an edit; exit 2 blocks one, and the reason goes to stderr
# Contract: guard/G1
json=$(jq -n --arg p "$W/src/a.ts" --arg d "$W" '{cwd:$d,tool_input:{file_path:$p}}')
out=$(printf '%s' "$json" | CLAUDE_PROJECT_DIR='' CREW_HOME=$L "$G" worker 2>"$SB/stderr"); rc=$?
check "an allowed edit exits 0 and says nothing (rc=$rc)" '[[ $rc == 0 && -z $out && ! -s $SB/stderr ]]'
json=$(jq -n --arg p "$M/src/a.ts" --arg d "$W" '{cwd:$d,tool_input:{file_path:$p}}')
out=$(printf '%s' "$json" | CLAUDE_PROJECT_DIR='' CREW_HOME=$L "$G" worker 2>"$SB/stderr"); rc=$?
check "a blocked edit exits 2, with its reason on stderr and nothing on stdout (rc=$rc)" '[[ $rc == 2 && -z $out && -s $SB/stderr ]]'

# --- a relative path is taken from the hook's cwd
# Contract: guard/G4
w allow worker "$W" "src/rel.ts"

# --- a worker edits only inside the worktree its session started in, even once it has cd'd elsewhere
# Contract: guard/G14
w allow worker "$W" "$W/src/a.ts"
w block worker "$W" "$M/src/a.ts"
w block worker "$W" "$W/../main/x"
w allow worker "$L" "$W/src/a.ts" "$W"          # session cd'd into the ledger; project dir is the worktree

# --- a worker started outside a worktree edits nothing outside the home and the scratch directories
# Contract: guard/G15
w block worker "$M" "$M/a"                      # worker accidentally started in the main checkout

# --- the lead and the gardener edit nothing outside the home and the scratch directories
# Contract: guard/G16
w block lead "$M" "$M/a"
w block gardener "$W" "$W/a"

# --- only the lead edits a project's memory; the others suggest with crew remember
# Contract: guard/G9
w block worker "$W" "$L/projects/p/memory.md"
w block gardener "$W" "$L/projects/p/memory.md"
w allow lead "$M" "$L/projects/p/memory.md"

# --- no agent edits a project's MCP servers, which every lead starts without asking; the user does
# Contract: guard/G10
for role in worker gardener lead; do
  w block $role "$M" "$L/projects/p/mcp.json"
  w block $role "$M" "$L/projects/p/mcp.local.json"
done
w allow lead "$M" "$L/projects/p/tasks/mcp.json"   # only the project's own file, not one of that name in a task folder

# --- the names the guard keeps from agents match whatever their case
# Contract: guard/G12
w block worker "$W" "$L/projects/p/Memory.md"
w block worker "$W" "$L/projects/p/MCP.json"

# --- no agent edits records or the ledger's format: only crew commands write them
# Contract: guard/G11
for role in worker gardener lead; do
  w block $role "$M" "$L/projects/p/tasks/001-x.records.jsonl"
  w block $role "$M" "$L/projects/p/ledger-format"
done
out=$(jq -n --arg p "$L/projects/p/tasks/001-x.records.jsonl" --arg d "$M" '{cwd:$d,tool_input:{file_path:$p}}' | CREW_HOME=$L "$G" worker 2>&1 >/dev/null)
check "the guard names, on stderr, the crew commands that write a task's records" '[[ $out == *"crew to-learn TASK"*"crew learned TASK ITEM"*"crew conclude TASK"* ]]'

# --- a path is judged by where it leads
# Contract: guard/G6
ln -s "$L/bin" "$W/into-home"; ln -s "$L/projects" "$SB/ledger-link"
w block worker "$W" "$W/into-home/crew"
w allow lead "$M" "$SB/ledger-link/p/tasks/001-x.md"
w block worker "$W" "into-home/../bin/crew"       # relative: the .. applies where the link leads, the home's bin/
w allow lead "$SB" "ledger-link/../projects/p/tasks/001-x.md"

# --- a path that can't be worked out is blocked
# Contract: guard/G7
ln -s loop "$W/loop"
w block worker "$W" "$W/loop/a.ts"

# --- hook input that isn't JSON is blocked
# Contract: guard/G3
printf '{not json' | CREW_HOME=$L "$G" lead >/dev/null 2>&1; rc=$?
check "hook input that isn't JSON blocks (rc=$rc)" "[[ $rc == 2 ]]"

# --- every role may write in each scratch directory the guard lists
# Contract: guard/G13
for role in lead worker gardener; do
  for d in "$SB/tmpdir" /tmp "$HOME/.claude/jobs" "$HOME/.claude/plans" "$SB/job"; do
    TMPDIR=$SB/tmpdir CLAUDE_JOB_DIR=$SB/job w allow $role "$W" "$d/notes.md"
  done
done

# --- in the crew home, only the state paths (the ledger) take edits, for every role
# Contract: guard/G8
w allow gardener "$W" "$L/projects/p/proposals/x.md"
for r in lead worker gardener; do
  d=$W; [[ $r == worker ]] || d=$M
  w allow $r "$d" "$L/projects/p/tasks/1.md"
  w allow $r "$d" "$L/reports/x.md"
  for f in bin/crew agents/lead.md config/defaults.env lead/.claude/settings.json; do w block $r "$d" "$L/$f"; done
done

tracked=$(git -C "$REPO_DIR" ls-files -- projects reports config/crew.env host)
check "VERSION holds a semantic version" 'grep -qxE "[0-9]+\.[0-9]+\.[0-9]+" "$REPO_DIR/VERSION"'
check "the repo tracks no state: nothing under projects/ but .gitkeep, no reports/, config/crew.env or host (got: ${tracked//$'\n'/ })" '[[ $tracked == projects/.gitkeep ]]'
# run.sh's default list, suites=(…), and the workflow's matrix, suite: […], each on one line.
run_suites=$(sed -n 's/.*suites=(\([^)]*\)).*/\1/p' "$REPO_DIR/tests/run.sh" | xargs)
ci_suites=$(sed -n 's/^ *suite: \[\(.*\)\]$/\1/p' "$REPO_DIR/.github/workflows/test.yml" | tr , ' ' | xargs)
check "CI runs the suites tests/run.sh runs (run.sh: $run_suites; CI: $ci_suites)" '[[ $ci_suites == "$run_suites" ]]'

# --- the contract suite prints crew contract's list to the log, pass or fail: run on a copy of this
#     checkout as it is, then with an obligation nobody tags
copy=$(new_sandbox contract-suite)
git -C "$REPO_DIR" ls-files -z -co --exclude-standard \
  | tar -C "$REPO_DIR" --null --ignore-failed-read -T - -cf - 2>/dev/null | tar -C "$copy" -xf -
git -C "$copy" init -q
out=$("$copy/tests/contract.sh" 2>&1); rc=$?
check "the contract suite passing prints each obligation with its tests (rc=$rc)" \
  '[[ $rc == 0 && $out == *$'\''\nguard/G1 '\''* && $out == *" obligations have a test."* ]]'
printf -- '- **G99** An obligation nobody tests.\n' >>"$copy/contract/guard/README.md"
out=$("$copy/tests/contract.sh" 2>&1); rc=$?
check "the contract suite failing prints the list too (rc=$rc)" \
  '[[ $rc != 0 && $out == *$'\''\nguard/G1 '\''* && $out == *$'\''guard/G99 An obligation nobody tests.\n  no test'\''* ]]'

# --- the release reuses the test run a push to main started on the tagged commit
# (.github/main-checks.sh). A gh of its own answers each `gh run list` with the
# next list of runs, and `gh api` with the run's attempts and their jobs:
# tests/stubs/gh serves a fixed PR, and has no runs that change.
R=$SB/release; mkdir -p "$R/bin"
cat >"$R/bin/gh" <<'EOF'
#!/usr/bin/env bash
# `api .../attempts/N/jobs` gets $ANSWERS/jobs-N.json, and any other `api` call
# the run, $ANSWERS/run.json. Any other call gets $ANSWERS/N.json, where it's the
# Nth call. All go through the filter that follows --jq.
args="$*"; printf '%s\n' "${args//$'\n'/ }" >>"$ANSWERS/calls"
answer=$ANSWERS/$(wc -l <"$ANSWERS/calls").json
if [[ $1 == api ]]; then
  answer=$ANSWERS/run.json
  [[ $2 =~ /attempts/([0-9]+)/jobs$ ]] && answer=$ANSWERS/jobs-${BASH_REMATCH[1]}.json
fi
while [[ $1 != --jq ]]; do shift; done
jq -r "$2" "$answer"
EOF
chmod +x "$R/bin/gh"
test_run() {  # STATUS CONCLUSION ID: a test run from a push to main, as gh run list gives it
  jq -nc --arg s "$1" --arg c "$2" --argjson id "$3" \
    '{databaseId: $id, status: $s, conclusion: $c, url: "https://github.com/o/r/actions/runs/\($id)"}'
}
gh_answers() {  # one argument for each call: the runs it lists
  rm -rf "$R/answers"; mkdir "$R/answers"; local i=0 a
  for a in "$@"; do i=$((i + 1)); jq -s . <<<"$a" >"$R/answers/$i.json"; done
  : >"$R/answers/calls"
}
job() {  # NAME CONCLUSION RUNNER_ID: a job of a run, as GitHub's REST API gives it
  jq -nc --arg n "$1" --arg c "$2" --argjson r "$3" \
    '{name: $n, conclusion: $c, runner_id: $r}'
}
# Jobs of a run in which Linux passed and neither macOS job got a runner.
linux_jobs() {  # [PREFIX]: the five Linux jobs, passed
  local suite
  for suite in lint contract guard crew-e2e host; do job "${1:-}linux ($suite)" success 1000001653; done
}
no_runner_mac() { job "${1:-}macos (1)" cancelled 0; job "${1:-}macos (2)" cancelled 0; }  # [PREFIX]
gh_attempt() {  # JOB...: after gh_answers, the run's next attempt, with these jobs
  local n=1
  while [[ -e $R/answers/jobs-$n.json ]]; do n=$((n + 1)); done
  jq -s '{jobs: .}' <<<"$*" >"$R/answers/jobs-$n.json"
  echo "{\"run_attempt\": $n}" >"$R/answers/run.json"
}
release_script() {  # SCRIPT ARG...: runs a script of .github/ against that gh; sets rc and said (what it printed)
  said=$(ANSWERS=$R/answers PATH=$R/bin:$PATH GITHUB_REPOSITORY=o/r "$REPO_DIR/.github/$1" "${@:2}" 2>&1); rc=$?
}
main_checks() {  # sets rc, said and output (what it wrote to $GITHUB_OUTPUT)
  : >"$R/output"
  POLL_SECONDS=0 GITHUB_OUTPUT=$R/output release_script main-checks.sh abc123
  output=$(cat "$R/output")
}
gh_answers "$(test_run completed success 7)"; main_checks
check "the release reuses main's test run on the commit when it passed (rc=$rc, output=$output)" '[[ $rc == 0 && $output == passed=true ]]'
check "it asks for the test runs a push to main started on the tagged commit (asked: $(cat "$R/answers/calls"))" \
  'grep -q -- "run list --repo o/r --workflow test.yml --branch main --event push --commit abc123 " "$R/answers/calls"'
gh_answers "$(test_run queued '' 7)" "$(test_run in_progress '' 7)" "$(test_run completed success 7)"; main_checks
check "it waits for main's test run to finish, then reuses it (rc=$rc, output=$output, calls=$(wc -l <"$R/answers/calls"))" \
  '[[ $rc == 0 && $output == passed=true && $(wc -l <"$R/answers/calls") == 3 && $said == *"Waiting for https://github.com/o/r/actions/runs/7"* ]]'
gh_answers "$(test_run in_progress '' 7)" "$(test_run completed failure 7)"; gh_attempt "$(linux_jobs)" "$(no_runner_mac)"; main_checks
check "the release reuses main's test run when only its macOS jobs didn't pass, having got no runner (rc=$rc, output=$output): $said" \
  '[[ $rc == 0 && $output == passed=true && $said == *"::warning::A macOS job never got a runner"* ]]'
check "it asks for the jobs of that run (asked: $(cat "$R/answers/calls"))" \
  'grep -q "^api repos/o/r/actions/runs/7/attempts/1/jobs " "$R/answers/calls"'
# fails_main_run WHEN JOB...: main's test run failed, with these jobs.
fails_main_run() {
  local when=$1; shift
  gh_answers "$(test_run completed failure 7)"; gh_attempt "$@"; main_checks
  check "it fails, naming main's test run, when $when (rc=$rc, output=$output): $said" \
    '[[ $rc == 1 && -z $output && $said == *"::error::"*"https://github.com/o/r/actions/runs/7"* ]]'
}
fails_main_run "a macOS job ran and failed" "$(linux_jobs)" "$(job 'macos (1)' success 1000001660)" "$(job 'macos (2)' failure 1000001661)"
fails_main_run "a macOS job was cancelled after it got a runner" "$(linux_jobs)" "$(job 'macos (1)' success 1000001660)" "$(job 'macos (2)' cancelled 1000001661)"
fails_main_run "a Linux job failed" "$(linux_jobs)" "$(job 'linux (lint)' failure 1000001654)" "$(no_runner_mac)"
fails_main_run "a Linux job got no runner" "$(linux_jobs)" "$(job 'linux (lint)' cancelled 0)" "$(no_runner_mac)"
fails_main_run "it has no jobs"
gh_answers ""; main_checks
check "the suites run when main has no test run on the commit (rc=$rc, output=$output)" '[[ $rc == 0 && $output == passed=false ]]'
gh_answers "$(test_run completed cancelled 7)"; main_checks
check "the suites run when main's test runs on the commit were all cancelled (rc=$rc, output=$output)" '[[ $rc == 0 && $output == passed=false ]]'
gh_answers "$(test_run completed success 7) $(test_run completed cancelled 8)"; main_checks
check "a cancelled run doesn't hide main's test run that passed (rc=$rc, output=$output)" '[[ $rc == 0 && $output == passed=true ]]'

# When the release runs the suites itself, it judges its own run's jobs
# (.github/suites-passed.sh): test.yml's, named "test / …", among its others.
# own_run EXPECTED_RC WHAT JOB...
own_run() {
  local expected=$1 what=$2; shift 2
  gh_answers; gh_attempt "$(job main-checks success 1000001650)" "$(job release '' 1000001651)" "$@"
  release_script suites-passed.sh 9 "test / "
  check "the release's own suites $what (rc=$rc): $said" "[[ \$rc == $expected ]]"
}
passed=$(linux_jobs "test / ")
mac_1_passed=$(job 'test / macos (1)' success 1000001660) mac_1_failed=$(job 'test / macos (1)' failure 1000001660)
mac_2_passed=$(job 'test / macos (2)' success 1000001661)
mac_1_no_runner=$(job 'test / macos (1)' cancelled 0) mac_2_no_runner=$(job 'test / macos (2)' cancelled 0)
own_run 0 "pass when every job passed" "$passed" "$mac_1_passed" "$mac_2_passed"
own_run 0 "pass when only the macOS jobs didn't, having got no runner" "$passed" "$(no_runner_mac "test / ")"
own_run 0 "pass when one macOS job passed and the other got no runner" "$passed" "$mac_1_passed" "$mac_2_no_runner"
own_run 1 "fail when one macOS job failed and the other got no runner" "$passed" "$mac_1_failed" "$mac_2_no_runner"
own_run 1 "fail when a Linux job failed" "$passed" "$(job 'test / linux (lint)' failure 1000001654)" "$(no_runner_mac "test / ")"
own_run 1 "fail when a Linux job got no runner" "$passed" "$(job 'test / linux (lint)' cancelled 0)" "$(no_runner_mac "test / ")"
own_run 1 "fail when the run lists none of test.yml's jobs"
# own_reruns EXPECTED_RC WHAT MAC_JOB...: an attempt for each result of the first
# macOS job, in order, beside the other jobs, which passed.
own_reruns() {
  local expected=$1 what=$2 mac; shift 2
  gh_answers; for mac; do gh_attempt "$passed" "$mac" "$mac_2_passed"; done
  release_script suites-passed.sh 9 "test / "
  check "the release's own suites $what (rc=$rc): $said" "[[ \$rc == $expected ]]"
}
own_reruns 1 "fail when a macOS job failed and its rerun got no runner" "$mac_1_failed" "$mac_1_no_runner"
own_reruns 0 "pass when a macOS job passed on a rerun after failing, whatever a later rerun got" "$mac_1_failed" "$mac_1_passed" "$mac_1_no_runner"
own_reruns 0 "pass when a macOS job got no runner on any attempt" "$mac_1_no_runner" "$mac_1_no_runner"
check "the workflows start the Mac jobs' names with \"test / macos\", as suites-passed.sh expects: release.yml's job test calls test.yml, whose Mac job is macos" \
  'grep -A3 -x "  test:" "$REPO_DIR/.github/workflows/release.yml" | grep -q "uses: ./.github/workflows/test.yml" && grep -qx "  macos:" "$REPO_DIR/.github/workflows/test.yml"'

# --- the guard takes one argument, the role; any other argument, or none, blocks
# Contract: guard/G2
printf '{}' | CREW_HOME=$L "$G" bash >/dev/null 2>&1; rc=$?
check "unknown role blocks (rc=$rc)" "[[ $rc == 2 ]]"
printf '{}' | CREW_HOME=$L "$G" >/dev/null 2>&1; rc=$?
check "no role blocks (rc=$rc)" "[[ $rc == 2 ]]"

# --- every hook in the agent files passes a role the guard accepts, and none hooks Bash
# Contract: guard/G18
roles=$(grep -ho 'crew-guard" [a-z]*' "$REPO_DIR"/agents/*.md | awk '{print $2}' | sort -u | tr '\n' ' ')
check "agent hooks use guard roles ($roles)" "[[ '$roles' == 'gardener lead worker ' ]]"
check "no agent hooks Bash" "! grep -q 'matcher: \"Bash\"' $REPO_DIR/agents/*.md"
# role_of AGENT: the role the guard knows an agent by.
role_of() { case $1 in lead|goal-lead) echo lead ;; implementer) echo worker ;; gardener|misses) echo gardener ;; *) echo "(no role known for $1)" ;; esac; }
# Each agent with file tools (a tools: line naming Write or Edit, or none, which grants them all) has
# exactly this hooks block, with its own role: the guard runs before Edit, Write and NotebookEdit, and
# nothing else is hooked. A new such agent fails until role_of knows it.
for f in "$REPO_DIR"/agents/*.md; do
  a=$(basename "$f" .md)
  fm=$(awk 'NR > 1 && /^---$/ {exit} {print}' "$f")
  tools=$(grep '^tools:' <<<"$fm")
  [[ -z $tools || $tools == *Write* || $tools == *Edit* ]] || continue
  r=$(role_of "$a")
  # shellcheck disable=SC2034  # read inside the check string
  want="hooks:
  PreToolUse:
    - matcher: \"Edit|Write|NotebookEdit\"
      hooks:
        - type: command
          command: '\"\${CREW_HOME:-\$HOME/crew}/bin/crew-guard\" $r'"
  got=$(awk '/^hooks:/ {h = 1} h && /^[^ ]/ && !/^hooks:/ {h = 0} h' <<<"$fm")
  check "$a's frontmatter hooks Edit, Write and NotebookEdit to crew-guard as $r, and nothing else" "[[ \$got == \"\$want\" ]]"
done

# --- the lead and workers inherit every tool, MCP servers included, so their settings carry the guard
#     too: settings hooks also fire for the subagents they spawn, which their frontmatter hooks don't cover.
A=$REPO_DIR/agents; C=$REPO_DIR/config; LS=$REPO_DIR/lead/.claude/settings.json
# What each step of a task tells its worker.
P=$REPO_DIR/cmd/crew/prompts
# section HEADING FILE: the lines of one section, from its heading to the next heading of any level.
section() { awk -v h="$1" '/^#+ / {w = ($0 == h)} w' "$2"; }
# s EXPECT ROLE PATH: run the settings file's hook command the way Claude Code would, from the worktree
s() {
  local exp=$1 role=$2 p=$3 cmd json rc got f
  f=$C/worker-settings.json; [[ $role == lead ]] && f=$LS
  cmd=$(jq -r '.hooks.PreToolUse[] | select(.matcher == "Edit|Write|NotebookEdit") | .hooks[0].command' "$f")
  json=$(jq -n --arg p "$p" --arg d "$W" '{cwd:$d,tool_input:{file_path:$p}}')
  printf '%s' "$json" | CLAUDE_PROJECT_DIR=$W CREW_HOME=$L bash -c "$cmd" >/dev/null 2>&1; rc=$?
  case $rc in 0) got=allow ;; 2) got=block ;; *) got="exit $rc" ;; esac
  check "${f#"$REPO_DIR"/} hook [$exp, got $got]: $p" "[[ $got == $exp ]]"
}
# Contract: guard/G18
s allow worker "$W/src/a.ts"
s block worker "$M/src/a.ts"
s allow lead "$L/projects/p/tasks/001-x.md"
s block lead "$W/src/a.ts"

# --- the lead, goal leads and workers see every tool, and spawn no crew agent
for a in lead implementer goal-lead; do
  r=$(role_of "$a")
  check "$a has no tools allowlist (it would hide the repo's MCP servers)" "! grep -q '^tools:' $A/$a.md"
  check "$a disallows EnterWorktree and ExitWorktree" "grep '^disallowedTools:' $A/$a.md | grep -q 'EnterWorktree, ExitWorktree'"
  sf=$C/worker-settings.json; [[ $r == lead ]] && sf=$LS
  for g in lead implementer gardener misses goal-lead; do
    check "${sf#"$REPO_DIR"/} denies Agent($g)" "jq -e >/dev/null '.permissions.deny | index(\"Agent($g)\")' $sf"
  done
done
for a in implementer goal-lead; do
  check "$a disallows AskUserQuestion and scheduled wakeups (nobody watches a background session)" "grep '^disallowedTools:' $A/$a.md | grep -q 'AskUserQuestion.*ScheduleWakeup'"
done

# --- no Claude Code sandbox (on Linux it blocks localhost, which test suites need); lead and workers in auto mode
for f in "$LS" "$C"/*-settings.json; do
  check "${f#"$REPO_DIR"/}: no sandbox" "jq -e >/dev/null '.sandbox == null' $f"
done
for f in "$LS" "$C/worker-settings.json"; do
  check "${f#"$REPO_DIR"/} commits the agent's ledger edits after each Edit, Write or Bash call" "jq -e >/dev/null '.hooks.PostToolUse[] | select(.matcher == \"Edit|Write|NotebookEdit|Bash\") | .hooks[0].command == \"\\\"\${CREW_HOME:-\$HOME/crew}/bin/crew\\\" commit --hook\"' $f"
done
for f in "$LS" "$C/worker-settings.json" "$C/gardener-settings.json"; do
  # Bash(git -C * show *) would also approve git -C . -c core.pager=<script> show.
  check "${f#"$REPO_DIR"/}: no allow rule has a * before the subcommand, where it would let any option through" \
    "jq -e >/dev/null '[.permissions.allow[] | select(test(\"^Bash\\\\(.*\\\\* [^)]\"))] == []' $f"
done
# --- project memory loads at every session start for the agents crew starts
for f in "$LS" "$C/worker-settings.json" "$C/gardener-settings.json"; do
  check "${f#"$REPO_DIR"/} loads project memory when a session starts, resumes or compacts (no matcher)" \
    "jq -e >/dev/null '.hooks.SessionStart | length == 1 and (.[0] | has(\"matcher\") | not) and .[0].hooks[0].command == \"\\\"\${CREW_HOME:-\$HOME/crew}/bin/crew\\\" memory --hook\"' $f"
done
GARDENER_CREW='["Bash(crew remember *)","Bash(crew show memory-suggestions)","Bash(crew show memory-suggestions *)","Bash(crew show task *)"]'
check "the gardener may suggest project memory, and read the suggestions and the task files with crew show" \
  "jq -e >/dev/null --argjson g '$GARDENER_CREW' '.permissions.allow | contains(\$g)' $C/gardener-settings.json"
# --- the misses agent: the gardener's powers, its own job
MS=$A/misses.md
check "misses.md names the six places a miss is fixed" \
  "grep -q \"The repo's AGENTS.md\" $MS && grep -q 'A lint rule' $MS && grep -q '~/.claude/CLAUDE.md' $MS && grep -q \"Crew's review rubric\" $MS && grep -q \"Crew's worker instructions\" $MS && grep -q \"Crew's brief review instructions\" $MS"
check "misses.md sorts each comment, and overruling a call crew could have made is a miss" \
  "grep -q 'Sort each comment: a miss, or not' $MS && grep -q 'a question, or praise' $MS && grep -q 'a change of mind' $MS && grep -q \"the user's decisions settled, or that a gate of a brief they approved measures\" $MS && grep -q 'the user overruling a call crew could have made itself' $MS && grep -q 'a call only the user can make' $MS"
check "misses.md keeps the rubric generic: a project's miss goes to its AGENTS.md" \
  "grep -q 'it never names a framework, a language or a project' $MS && grep -q \"goes to the repo's AGENTS.md, never to the rubric\" $MS"
check "misses.md writes at most three proposals, source misses, citing every comment" \
  "grep -q 'at most three proposals' $MS && grep -q '\`source\` is \`misses\`' $MS && grep -q 'cites every comment the proposal covers' $MS"
check "misses.md marks a taste-file or rubric proposal as the user's to make, as lead.md and LEDGER.md expect" \
  "grep -qF 'Target: <file>. A change for you to make, not a task in this project.' $MS && grep -qF 'Target: <file>. A change for you to make, not a task in this project.' $REPO_DIR/LEDGER.md && grep -qF 'Proposal section starts \`Target: <file>.\`' $A/lead.md"
GD=$REPO_DIR/cmd/crew/cmd_gardener.go
check "crew gardener asks its agents from one call site, which takes the agent's role" \
  "[[ \$(grep -c 'c.answer(' $GD) == 1 ]] && grep -q 'question{role: role,' $GD"
check "the gardener's unit, its plist and crew help name the misses agent too" \
  "grep -q '^Description=.*misses agent' $REPO_DIR/systemd/crew-gardener.service && grep -q 'misses agent' $REPO_DIR/launchd/crew-gardener.plist && grep -A3 'usage: *\`crew gardener \[' $REPO_DIR/cmd/crew/cmd_gardener.go | grep -q 'misses agent'"
check "lead.md names the misses agent among the proposals' writers" "grep -q 'the misses agent (\`misses\`' $A/lead.md"
check "a session in the home's lead/ runs as the lead" "jq -e >/dev/null '.agent == \"lead\"' $LS"
check "the lead's settings leave the permission mode to LEAD_PERMISSION_MODE" "jq -e >/dev/null '.permissions.defaultMode == null' $LS"
check "a goal lead gets the lead's settings without their agent" "grep -qF 'lead/.claude/settings.json' <<<\"\$SRC\" && grep -qF 'lead.del(\"agent\")' <<<\"\$SRC\""
# A background session has nobody to answer a network prompt.
for f in worker gardener; do
  check "$f: network left open" "jq -e >/dev/null '.permissions.allow | index(\"WebFetch(domain:*)\")' $C/$f-settings.json"
done
check "lead and workers default to auto mode" \
  "grep -qx 'LEAD_PERMISSION_MODE=\"auto\"' $C/defaults.env && grep -qx 'WORKER_PERMISSION_MODE=\"auto\"' $C/defaults.env"
# --- the worker's GitHub allowances, as Claude Code applies its settings' rules
# worker_denies COMMAND: does a deny rule match the command? A * stands for any text, and one that ends the rule
# after a space, as its only *, also matches the command with no arguments. In auto mode only a deny rule stops a
# command: an allow rule missing stops nothing.
worker_denies() {
  jq -e --arg c "$1" 'any(.permissions.deny[] | select(startswith("Bash(")) | .[5:-1];
    . as $rule | ($rule | gsub("(?<ch>[^A-Za-z0-9 *])"; "\\\(.ch)") | gsub("[*]"; ".*")) as $re
    | ($c | test("^" + $re + "$")) or (($rule | test("^[^*]* [*]$")) and $c == $rule[:-2]))' "$C/worker-settings.json" >/dev/null
}
while IFS= read -r cmd; do
  check "a worker is refused: $cmd" 'worker_denies "$cmd"'
done <<'EOF'
gh pr create --draft --base main --title "Fix rounding" --body-file /tmp/body.md
gh pr create
gh pr new --fill
gh pr edit 42 --base main
gh pr ready
gh pr ready https://github.com/o/r/pull/42
gh pr comment 42 --body "Fixed."
gh pr merge 42 --squash
gh pr close 42
gh pr review 42 --approve
gh run rerun 123
gh run rerun --failed 123
gh run rerun 123 --failed
gh run cancel 123
gh run delete 123
crew reply 007-fix 99 "Fixed."
crew review-summary 007-fix /tmp/summary.md
crew hand-over 007-fix
git push --force
git push -f origin HEAD
git push --force-with-lease
git push --force-with-lease=agent/x:abc123 origin agent/x
EOF
while IFS= read -r cmd; do
  check "no rule refuses a worker: $cmd" '! worker_denies "$cmd"'
done <<'EOF'
git push
git push -u origin HEAD
crew force-push 007-fix 0123456789abcdef0123456789abcdef01234567
gh pr view 42 --json state
gh pr diff 42
gh pr checks 42
gh pr list --state merged --limit 20
gh run view 123 --log-failed
crew react 007-fix rocket 99
crew evidence 007-fix /tmp/crew-evidence/p/007-fix/page.png
EOF
check "the implementer pushes with the commands its settings allow" \
  "grep -q '.git push -u origin HEAD., then .git push.' $A/implementer.md && grep -q '.git push -u origin HEAD. the first time and .git push. after that' $P/shared/pushing.md && jq -e >/dev/null '.permissions.allow | index(\"Bash(git push -u origin HEAD)\") and index(\"Bash(git push)\")' $C/worker-settings.json"
check "the implementer stops when this machine no longer runs the crew" "grep -q 'this machine no longer runs the crew (.crew runs on <machine>.), stop there' $A/implementer.md"
check "the implementer force-pushes on its own, naming where origin has the branch, through the crew command that pushes only its branch" \
  "grep -q 'crew force-push <task> <sha>., where .<sha>. is where origin had the branch before (.git rev-parse origin/<branch>.)' $A/implementer.md && grep -q 'Run it as a command on its own, with no' $A/implementer.md && grep -qF 'addCommand(\"force-push\"' <<<\"\$SRC\""
check "implementer prompt spells out the GitHub allowances" "grep -q '^## On GitHub, you may do exactly this' $REPO_DIR/agents/implementer.md"
check "no worker's instructions name a CI service but GitHub Actions: for any other, the project says how" \
  "! grep -rqiE 'semaphore|circleci|buildkite|jenkins|travis|gitlab|teamcity|drone' $A/implementer.md $P $C/worker-settings.json && grep -q 'For any other CI, read its logs the way the project.s AGENTS.md or memory says' $P/fixing-ci.md"
check "the implementer never rewrites, rebases or merges into its branch but in a step for that" \
  "grep -q '^- Stay on your branch. Add commits. Never rewrite the branch, rebase it or merge its base into it, unless that.s your step.' $A/implementer.md"
check "the implementer reacts only 🚀, only with crew react, and before it starts on a comment" \
  "grep -q '^3\\. \\*\\*React 🚀 to a comment you.re starting on\\*\\*: .crew react., as your step says. Never react with .gh.' $A/implementer.md && grep -q 'before you start on it, react 🚀 with .crew react {{TASK}} rocket <id>.' $P/answering.md && ! grep -rq 'crew react.* eyes' $A/implementer.md $P"
check "the implementer publishes only its own task's evidence with crew evidence, which its settings allow, and nothing else in that repo" \
  "grep -q '^4\\. \\*\\*Publish evidence files for your own task to the project.s evidence repo\\*\\*: .crew evidence <task> <file>.....*Nothing else in that repo: never clone it or push to it yourself\\.' $A/implementer.md && jq -e >/dev/null '.permissions.allow | index(\"Bash(crew *)\")' $C/worker-settings.json"
check "the implementer's GitHub list has as many items as its heading says" \
  "grep -qx '\\*\\*These four things, and nothing else:\\*\\*' $A/implementer.md && [[ \$(section '## On GitHub, you may do exactly this' $A/implementer.md | grep -c '^[0-9]\\. \\*\\*') == 4 ]]"
check "screenshots are published with crew evidence when the project has an evidence repo, and go in the PR body under the repo's own PR conventions" \
  "grep -q 'Screenshots, and other files a reviewer should open, never go on your branch' $P/gathering-evidence.md && grep -q 'When .crew config EVIDENCE_REPO. is set, publish them with .crew evidence {{TASK}} <file>.... and put each Markdown line it prints in the evidence it shows, as it is' $P/gathering-evidence.md && grep -q 'When it has a Markdown line for a screenshot or another file, put that line, or what the file shows, in the body too' $P/shared/pr-text-repo.md"
check "a worker that can't run a gate's check tries what the project documents, then asks, and nothing lets it decide a check is the user's" \
  "grep -q 'When you can.t, try the ways the project.s AGENTS.md, docs and memory give.*If none works, never return it as not run: return a question instead. The check becomes the user.s only when they say so' $P/gathering-evidence.md && grep -q '^- a check a gate asks for that you can.t run, once you.ve tried the ways the project.s AGENTS.md, docs and memory give: say what you tried and what stopped each' $P/implementing.md && ! grep -rEiq 'only (the user|a person|you) can check|check only (the user|you) can' $A/implementer.md $P $C/../templates/task.md $C/../templates/pr-body.md"
check "a lead records a user check at intake and the user's later call with crew user-check, and a goal lead leaves an unreachable gate to the user" \
  "grep -q '^- a gate only the user can check: making it a user check (.crew user-check.) takes the user.s agreement' $A/goal-lead.md && grep -q 'A gate only the user can check, such as a live smoke test or a look at production, is a user check: record it with .crew user-check <task> <n>' $A/lead.md && grep -q 'If they do, record it in their words with .crew user-check <task> <n> .<their words>..; never record one on your own call' $A/lead.md && grep -q 'A question about a gate whose check the worker can.t run is always the user.s: leave it for them the same way, and never answer it by making the gate a user check' $A/goal-lead.md"
check "the PR body's template opens with the objective, then Risk, which opens with the tier and its look, and How to revert, and has no Evidence, which crew adds" \
  "[[ \$(sed '/^<!--/,/-->\$/d' $C/../templates/pr-body.md | grep -m1 .) == '<The objective, in a sentence.>' ]] && awk '/^## / {h[++n]=\$0} END {exit !(h[1]==\"## Risk\" && h[2]==\"## How to revert\" && h[3]==\"## Notes for reviewers\" && n==3)}' $C/../templates/pr-body.md && [[ \$(awk '/^## Risk\$/ {r=1; next} r && NF {print; exit}' $C/../templates/pr-body.md) == '<Low | Medium | High> risk: <the look>.' ]]"
check "no agent puts a task in pr-open with crew set, and no worker hands over" \
  "! grep -rqiE 'status pr-open|back to .?pr-open' $A/ $P && ! grep -rq 'crew hand-over' $A/implementer.md $P"
check "a worker finds the proposals it wrote by their source, closes one once a round's changes did all its work, or logs on it what's left" \
  "s=\$(section '## Close your proposals' $P/answering.md) && grep -qF \"grep -l '^source: worker:{{TASK}}\$' <proposals directory>/*.md\" <<<\"\$s\" && grep -q 'Only an .open. or .deferred. one is yours to close' <<<\"\$s\" && grep -qF 'crew set <proposal-file> status accepted' <<<\"\$s\" && grep -qF 'crew log <proposal-file> \"Part done in {{TASK}} (#<pr>, <short sha>); left: …\"' <<<\"\$s\""
check "LEDGER.md lets the worker that wrote a proposal set it accepted, from open or deferred" \
  "grep -q '^| .accepted. | .* | .crew promote., the worker that wrote it once a review round does its work (only from .open. or .deferred.), or the lead via .crew set. |\$' $REPO_DIR/LEDGER.md"
check "under crew's PR conventions, a worker writes its evidence knowing it's published on the PR" \
  "grep -q 'what you return is published: crew writes it into the PR.s body, as its Evidence list.*never mention the ledger, task files, agents or crew' $P/gathering-evidence.md"
# --- risk tiers: the lead sets one at intake; a high-risk worker runs a security review
check "the lead sets the risk tier at intake, with the rule for each tier in a line" \
  "grep -q 'Set it with .crew set <task> risk low|medium|high.' $A/lead.md && grep -q '^   - \\*\\*high\\*\\* when the change will touch one of the project.s sensitive paths (.crew config SENSITIVE_PATHS --project <p>.)' $A/lead.md && grep -q '^   - \\*\\*medium\\*\\* when it adds or changes structure' $A/lead.md && grep -q '^   - \\*\\*low\\*\\* when it adds none' $A/lead.md"
check "the lead answers crew's question about a refused hand-over, and rewrites criteria that aren't items itself" \
  "grep -q '^One of them is a refused hand-over\\..*Acceptance criteria that aren.t .- . items are yours to fix, since only the lead changes the brief' $A/lead.md && grep -qF 'crew refused to hand the task over, and won' <<<\"\$SRC\""
# --- spikes: a throwaway try that ends in a report, not a PR
check "a spike commits locally and never pushes, runs none of a build's checks, and writes a report beside the conclusion it returns" \
  "grep -q 'only locally: never push' $P/trying.md && grep -q 'Tests, the observer, a PR, automated review and .## Evidence. are for builds, so skip them' $P/trying.md && grep -q 'a .## Report. section in your task file' $P/trying.md && grep -q '^- .conclusion.: the spike.s answer to its question, in a line' $P/trying.md"
check "the lead lists what's still to learn and opens a spike for each approach, then puts the spikes' conclusions side by side" \
  "awk '/^3\\. \\*\\*Investigate\\*\\*/ && !i {i=NR} /^4\\. \\*\\*Find out what.s still to learn\\.\\*\\*/ && !l {l=NR} /^5\\. \\*\\*Set the objective\\*\\*/ && !p {p=NR} END {exit !(i && l && p && i < l && l < p)}' $A/lead.md && grep -q 'crew new \"<what it tries>\" --kind spike --informs <draft> --answers <item>' $A/lead.md && grep -q 'crew to-learn <draft> \"<question>\"' $A/lead.md && grep -q 'settle the item with their conclusions side by side, .crew learned <draft> <item>' $A/lead.md && grep -q 'It needs the user.s go-ahead like any task, but no brief review' $A/lead.md"
check "the goal lead opens and readies spikes without parking, and hears when one reports" \
  "grep -q '^- \\*\\*Spikes\\*\\* (step 4) are yours to open and mark ready without parking' $A/goal-lead.md && grep -q '^- \\*\\*A spike reported\\*\\*' $A/goal-lead.md && grep -q '^- \\*\\*Run the brief review\\*\\* (step 8)' $A/goal-lead.md && grep -q '^8\\. \\*\\*Finish the brief\\*\\*.*start a brief review' $A/lead.md"
check "leads start a brief review with the task file's path alone, which crew costs reads to charge the review to its task" \
  "grep -q 'Spawn the .brief-reviewer. subagent with the task file.s path and nothing else' $A/lead.md && grep -q 'spawning .brief-reviewer. with the task file.s path and nothing else' $A/goal-lead.md && grep -qF '/projects/([^/\\s]+)/tasks/([^/\\s]+)\\.md' <<<\"\$SRC\""
check "crew tells the goal lead a spike reported in the words its workflow names" \
  "grep -qF '\"%s reported: %s\", t.ID(), conclusion' <<<\"\$SRC\""
# --- fixes: a defect live in production, proved by a failing test and traced to its cause
check "a fix's worker commits a failing test that reproduces the defect before the fix, which takes the place of pinning the defective behaviour" \
  "grep -q 'Commit a test that reproduces the defect and fails on the code as it is, before the fix commit' $P/implementing.md && grep -q 'The failing test takes the place of pinning the defective behaviour, and it still comes before the fix commit' $P/implementing.md"
# The checks a fix's missed_by can name, as lead.md lists them: "`brief-review`, `tests`, … or `user-review`".
missed_by() { sed -n 's/^var missedBy = \[\]string{\(.*\)}$/\1/p' <<<"$SRC" | sed -e 's/"\([a-z-]*\)"/`\1`/g' -e 's/, \([^,]*\)$/ or \1/'; }
check "the lead makes a fix only of a defect live in production, and anything else a refine or a build" \
  "grep -q 'A \\*\\*fix\\*\\* (.--kind fix.) is only for a defect live in production: released or deployed, and affecting users now' $A/lead.md && grep -q 'A defect in unreleased work, a bug found in review, or polish is a \\*\\*refine\\*\\*' $A/lead.md"
check "the lead traces a fix to the task that introduced it and names the check that missed it, from crew's list" \
  "grep -q 'Set .fixes. to the merged task whose change introduced it: find the commit with .git log -S' $A/lead.md && grep -q 'set .unknown. and say why under Context' $A/lead.md && [[ -n \$(missed_by) ]] && grep -qF \"Set \\\`missed_by\\\` to the check that should have caught it, from why it didn't: \$(missed_by).\" $A/lead.md"
# --- stacks: crew restack's note and crew hand-over's refusal point at sections the implementer must have
check "a fresh worker's prompt for review rounds and the implementer's exception for it both have it read the brief's bounds" \
  "grep -qF 'Goal, Acceptance criteria, Out of scope and Decisions: you judge the rounds against them' <<<\"\$SRC\" && grep -qF 'and the Goal, Acceptance criteria, Out of scope and Decisions it judges them against' $A/implementer.md"
check "lead restacks with crew restack and never edits base or depends_on to force a dispatch" \
  "grep -q 'run .crew restack <task>.' $A/lead.md && grep -q 'Never clear .depends_on. or edit .base. to get a dispatch through' $A/lead.md"
# --- conversations are disposable: intake is written to the ledger as it happens, and agents trust it over a summary
check "lead opens the draft task before investigating" \
  "awk '/crew new \"<title>\" --branch/ && !d {d=NR} /^[0-9]+\\. \\*\\*Investigate\\*\\*/ {i=NR} END {exit !(d && i && d < i)}' $A/lead.md"
for f in lead implementer; do
  check "$f rereads the task file after a compaction" "grep -q 'compacted' $A/$f.md && grep -qi 'reread' $A/$f.md"
done
check "a worker returns a question and a lead settles it with crew answer, and nobody writes or ticks one in the task file" \
  "grep -q 'Return a .question., in place of a result' $A/implementer.md && grep -q 'Never write or tick a question in the task file' $A/implementer.md &&
   grep -q 'settle the question with .crew answer <task> <id> ' $A/lead.md &&
   grep -q 'Never write or tick an item under Still to learn or Open questions by hand' $A/lead.md && ! grep -q 'unchecked item (.- \[ \]\|tick the question\|tick the item' $A/*.md"
check "collaborators' comments wait for the user: the lead asks before anyone acts on one" \
  "grep -q 'never acted on without the user' $A/lead.md"
check "the lead runs crew tick for status, and has no prompt of its own at a session's start" \
  "grep -q 'run .crew tick. and then .crew status.' $A/lead.md && ! grep -q '^initialPrompt:' $A/lead.md"
check "the lead learns of a new crew from the note crew's SessionStart hook prints" \
  "grep -q 'that no project is registered' $A/lead.md && grep -qF 'no project is registered, so this is a new crew' <<<\"\$SRC\""
check "the lead knows other lead sessions may run beside it, rereads a task file before acting on it, and doesn't pick up drafts on its own" \
  "grep -q 'several lead sessions at once' $A/lead.md && grep -q 'Reread a task file right before you change it or act on it' $A/lead.md && grep -q 'pick up a draft on your own' $A/lead.md && ! grep -q 'single point of contact' $A/lead.md"
check "the tick service stops only crew when a run ends, so the workers it resumed keep running" \
  "grep -qx 'KillMode=process' $REPO_DIR/systemd/crew-tick.service"
check "the implementer takes the user's taste from their CLAUDE.md, not a copy of its own" \
  "grep -q '~/.claude/CLAUDE.md. with their taste' $A/implementer.md && ! grep -q '^## Engineering standards' $A/implementer.md"
check "the implementer follows crew's process where the user's file gives an order against it" \
  "grep -q 'Where a file of the user.s own.*follow this prompt' $A/implementer.md"
check "the worker checks a PR body's claims before it returns them" \
  "grep -q 'Check every factual claim in them against the code or the data' $P/opening-pr.md && grep -q 'check every claim you change against the code or the data' $P/shared/pr-body.md"
check "brief-reviewer reads the code at the task's base in the project's repo, found with crew config, through git -C" \
  "grep -q 'as it is on .origin/<base>.' $A/brief-reviewer.md && grep -q 'crew config REPO --project <project>' $A/brief-reviewer.md && grep -q 'git -C <repo> show origin/<base>:<path>' $A/brief-reviewer.md && grep -q 'git -C <repo> grep' $A/brief-reviewer.md && grep -q 'git -C <repo> fetch' $A/brief-reviewer.md && jq -e >/dev/null '.permissions.allow | index(\"Bash(crew *)\")' $LS"
check "brief-reviewer reads the project's AGENTS.md at the task's base, since it doesn't load" "grep -q 'Start with the project.s AGENTS.md or CLAUDE.md at that ref' $A/brief-reviewer.md"
check "the lead reads code in its crew checkout, after the project's AGENTS.md, which doesn't load for it" \
  "grep -q 'Run .crew checkout <p>. and read the project.s AGENTS.md' $A/lead.md && grep -q 'not for you: read it in your checkout' $A/lead.md"
check "the lead names the project in every crew new, and asks when more than one fits" "grep -q 'Name the project in every .crew new.' $A/lead.md && grep -q 'more than one fits, ask' $A/lead.md"
check "the lead's hard rules keep it off its reading copy too" "grep -q 'That covers the user.s checkout, which is theirs, and your reading copy' $A/lead.md"
check "goal leads read code in their working directory, a checkout, not through crew checkout" "grep -q 'Read code in your working directory.' $A/goal-lead.md"
check "no lead sends a worker a message with SendMessage: a note goes with crew followup" \
  "grep -q 'Never wait for a worker, poll one, or send one a message with SendMessage' $A/lead.md && grep -q '^- \\*\\*A note\\*\\* steers the worker: .crew followup <task> --note' $A/lead.md"
check "the lead sends a worker back after hand-over with crew send-back, which records a round, and keeps crew followup for the rest" \
  "grep -q '^\\*\\*Sending a worker back through you.\\*\\*.*Pass each on with .crew send-back <task> \"<their words>\".*don.t also record a send-back with .crew decide.*What isn.t the user.s feedback on the PR goes with .crew followup <task> --note' $A/lead.md && grep -q 'run .crew send-back <task> \"<their point>\". in place of .crew tick.' $A/lead.md && grep -q '^- the worker acts on it: run .crew send-back <task> \"<what to do>\".;' $A/lead.md"
# --- a brief sets the objective and the gates that measure it; the design is the worker's
check "the template's brief has a Size and a Plan, and no Structure or Constraints, as a Go test checks against crew ready's rules" \
  "T=$C/../templates/task.md && grep -qx '## Size' \$T && ! grep -qx '## Structure' \$T && ! grep -qx '## Constraints and conventions' \$T && grep -qx '## Plan' \$T && grep -q '^func TestTemplateHasTheBriefSections' $C/../cmd/crew/kinds_test.go"
check "the lead shows the objective and its gates first, and its briefs say nothing about how" \
  "grep -q 'Lead with the objective and the gates: they.re what the user approves' $A/lead.md && section '### The brief standard' $A/lead.md | grep -q '^- Nothing about how: no structure, plan steps, names for new code' && ! grep -qi 'prescribe structure\\|Give structure its own line\\|alternative that lost' $A/lead.md $A/goal-lead.md $REPO_DIR/templates/task.md"
check "crew's refusal of a brief with a plan names the SETUP.md section whose prompt rewrites one, which holds it" \
  "grep -qF 'Rewriting briefs that still have a plan\\\" says, then run crew ready' <<<\"\$SRC\" && section '### Rewriting briefs that still have a plan' $REPO_DIR/SETUP.md | grep -q '^> 1\\. Find them: every task in every project that is draft or ready, isn.t a spike'"
check "the goal lead sets each item's objective, gates and size itself" "grep -q 'Steps 5 to 7 are yours.\\*\\* Set the objective, its gates and the size to the brief standard' $A/goal-lead.md"
check "the lead quotes the user's own words in the Goal" \
  "grep -q 'own description of the problem, quoted' $A/lead.md"
check "findings a worker declines before its PR opens reach the user with its reasons" \
  "grep -q '^- .declined.: the findings you didn.t fix' $P/addressing-observer.md && grep -q '^- .declined.: the findings you didn.t fix' $P/addressing-security.md && grep -q 'pass on the findings its worker declined on their merits before the PR opened, from the casual observer and the security review' $A/lead.md"
check "a finding the user decides is recorded by crew, from what the worker the lead sends it to returns; no agent writes the decision into the text" \
  "grep -q 'A comment that decides a finding of automated review that you didn.t fix is recorded on it too' $P/answering.md && grep -q '^When the user decides a finding the worker didn.t fix.*send the worker back with it.*crew send-back <task> .The user decided automated review <N>.s finding <k> (<its title>): <their decision>' $A/lead.md && ! grep -rqi 'decided by the user' $A $P $REPO_DIR/.claude/skills $REPO_DIR/templates $REPO_DIR/LEDGER.md"
check "workers own the design within the brief's bounds, and judge every finding on its merits, never on what the brief chose" \
  "grep -q '^- Stay in scope: meet the brief.s objective without crossing a bound. The bounds are the brief.s gates (its Acceptance criteria) and its Out of scope, and the project.s rules: AGENTS.md and the user.s CLAUDE.md\\. How to meet the objective is yours to design' $A/implementer.md && grep -q '^- Judge every review finding on its merits, one about the design too.*That the brief or your first plan chose otherwise is never a reason' $A/implementer.md && grep -q '^   - If it.s right but its fix would cross a bound.*don.t change the code: return a question' $P/addressing-observer.md && grep -q 'If the fix would cross a bound, don.t change the code: leave it for the user' $P/addressing-review.md && grep -q '.left for the user: its fix would cross <the bound>.' $REPO_DIR/LEDGER.md && ! grep -rqi 'brief settled\|settled by the brief\|plan no longer fits' $A $P $REPO_DIR/templates $REPO_DIR/LEDGER.md $REPO_DIR/SETUP.md $REPO_DIR/ARCHITECTURE.md"
check "a brief's gates never ask for a new test, and the worker takes its tests from the testing rules, not the gates" \
  "grep -q 'It never asks for a new test: no kind of test' $A/lead.md && grep -q 'A check that asks for a new test .*is a Raise' $A/brief-reviewer.md && grep -q 'Your acceptance criteria say what to prove, not which tests to keep' $P/shared/test-rules.md && grep -q 'with tests for the behaviour you add or change, written to the test rules below' $P/implementing.md && grep -q 'needn.t be a test the suite keeps' $P/gathering-evidence.md && ! grep -rqi 'check in the project.s tests\|tests and docs the gates call for\|tests that cover the behaviour in the acceptance criteria' $A $P"
check "the lead states gates as rules, not expressions" \
  "grep -q 'State each as the rule it checks' $A/lead.md"
check "the lead flags the cost of stacking on an unreviewed PR" \
  "grep -q 'Stacking on an unreviewed PR' $A/lead.md"
# --- brief review: an independent, read-only reader of the brief, run by the lead before the user approves
check "brief-reviewer is read-only (a tools allowlist without Edit, Write or NotebookEdit)" \
  "grep -qx 'tools: Read, Glob, Grep, Bash' $A/brief-reviewer.md"
check "the lead starts brief-reviewer on a finished brief with only its path, then shows the summary without waiting" \
  "awk '/Spawn the .brief-reviewer. subagent with the task file.s path and nothing else/ && !r {r=NR} /Straight away, show the user a compact summary/ && !s {s=NR} END {exit !(r && s && r < s)}' $A/lead.md"
check "brief-reviewer always runs in the background, and the lead dispatches only once its review is settled" \
  "grep -qx 'background: true' $A/brief-reviewer.md && grep -q 'Dispatch only on a go-ahead, after the brief review' $A/lead.md && grep -q 'say you.ll dispatch once it.s in' $A/lead.md"
check "the lead runs the brief review on every brief but a spike's, low risk included" \
  "grep -q 'Even then, run the brief review, whatever the risk tier' $A/lead.md && ! grep -q 'run the brief review unless' $A/lead.md"
check "brief review findings reach the user" "grep -q 'tell the user each finding the reviewer marked Raise' $A/lead.md"
check "worker-settings.json denies Agent(brief-reviewer) (brief review belongs to the lead)" \
  "jq -e >/dev/null '.permissions.deny | index(\"Agent(brief-reviewer)\")' $C/worker-settings.json"

# --- automated review: the pr-review skill, which reaches workers through --add-dir <home>, and its read-only reviewer
SK=$REPO_DIR/.claude/skills/pr-review
check "the pr-review skill is where --add-dir <home> loads it, and names its rubric by its own folder" \
  "[[ -f $SK/SKILL.md && -f $SK/rubric.md ]] && grep -q '\"--add-dir\", c.Home' <<<\"\$SRC\" && grep -qF '\${CLAUDE_SKILL_DIR}/rubric.md' $SK/SKILL.md && ! grep -q '~/.claude/skills' $SK/*.md"
check "workers can run pr-review through the Skill tool" "grep -qx 'name: pr-review' $SK/SKILL.md && ! grep -q '^disable-model-invocation' $SK/SKILL.md"
check "pr-review reviews and never fixes: no step commits, pushes or posts" "! grep -qE 'git (commit|push)|gh pr (comment|edit|ready)|crew (reply|review-summary)' $SK/SKILL.md"
check "the shipped rubric is generic: it names no framework" "! grep -qiE 'rails|django|laravel|react|active ?record|active storage|action text' $SK/rubric.md"
check "the worker's test rule and the rubric's \"Judging tests\" both defer to the project's own testing guide" \
  "grep -q \"Where the project's own testing guide or AGENTS.md says more or says otherwise, it wins\" $P/shared/test-rules.md && grep -qx '## Judging tests' $SK/rubric.md && grep -q 'The project.s own testing guide and its .AGENTS.md. (or .CLAUDE.md.) win wherever' $SK/rubric.md && grep -q 'a test they ask for is never a finding against this rule' $SK/rubric.md"
check "the worker's test rule keeps its points: one owner, narrowest layer, only what a layer adds, no framework tests, production path, doubles, incidental copy" \
  "grep -q 'one primary behaviour owner and one clear reason to fail' $P/shared/test-rules.md && grep -q 'narrowest layer that exercises the component' $P/shared/test-rules.md && grep -q 'never a stub of the behaviour under regression' $P/shared/test-rules.md && grep -q 'not its internal call sequence' $P/shared/test-rules.md && grep -q 'incidental exact copy' $P/shared/test-rules.md && grep -q 'higher layer checks only what its own component adds' $P/shared/test-rules.md && grep -q 'Test a component.s rules in its own tests' $P/shared/test-rules.md && grep -q 'Don.t test a framework.s or library.s own behaviour' $P/shared/test-rules.md"
check "the rubric's test judgement keeps its points: owner, layer, only what a layer adds, lower rules in their own tests, no framework tests, repeated matrix, vacuous shapes, doubles, no manufactured findings" \
  "grep -q 'name the example that owns it and its layer' $SK/rubric.md && grep -q 'Is the same matrix of cases repeated at several layers' $SK/rubric.md && grep -q 'a stub on an object the code never loads' $SK/rubric.md && grep -q 'an \"unchanged\" assertion on a value the test' $SK/rubric.md && grep -q 'rather than its internal call sequence' $SK/rubric.md && grep -q \"Don't manufacture findings\" $SK/rubric.md && grep -q 'higher layer checks only what its own component adds' $SK/rubric.md && grep -q 'report a changed rule of a' $SK/rubric.md && grep -q 'that has no test in that component.s own tests' $SK/rubric.md && grep -q 'Report a test that checks a lower component.s rules from a higher layer' $SK/rubric.md && grep -q 'Report any test of a framework.s or library.s own behaviour' $SK/rubric.md"
check "each reviewer reads the project's testing guide and its linked guides before judging tests, and the record names them" \
  "grep -q 'Before you judge the tests, read the project.s testing guide' $SK/rubric.md && grep -q 'Read each guide it links that applies' $SK/rubric.md && grep -q 'or says that the project has none' $SK/rubric.md && grep -qF '**Testing guides read:**' $SK/rubric.md && grep -qF '**Testing guides read — Claude reviewer:**' $SK/SKILL.md && grep -qF '**Testing guides read — Codex:**' $SK/SKILL.md"
check "the rubric asks for a test that sets the order itself, and a narrower timing window doesn't answer it" \
  "grep -q 'test that sets the order itself' $SK/rubric.md && grep -q \"again doesn't answer the finding\" $SK/rubric.md"
check "the rubric asks about a mechanism built by hand: the built-in's name, and a finding when it fits, no reason is given or the reason fails" \
  "grep -q 'Mechanisms built by hand where the framework' $SK/rubric.md && grep -q 'Name the built-in. It.s a finding when the built-in fits' $SK/rubric.md && grep -q 'change doesn.t say why it built its own, or gives a reason that doesn.t hold' $SK/rubric.md"
check "reviewer is read-only (a tools allowlist without Edit, Write or NotebookEdit)" "grep -qx 'tools: Read, Glob, Grep, Bash' $A/reviewer.md"
check "reviewer leaves commit messages, which are stated intent, until it has derived intent" \
  "grep -q 'Commit messages are stated intent' $A/reviewer.md && grep -q 'log --format=%H <range>' $A/reviewer.md && ! grep -q 'diff and log' $A/reviewer.md"
check "a small fix is made in the PR wherever the code is; a large one is left for the user when it's a fix later in the PR's own lines, and proposed when the change didn't cause it" \
  "grep -q 'A fix is \*\*small\*\* when it keeps the PR within .crew config MAX_PR_LINES.*changes no sensitive file the PR doesn.t already change.*crosses no bound' $P/addressing-review.md && grep -q '^- \*\*fix later\*\*: a small fix, make it in the PR.*A large one in lines this PR changed, don.t change the code: leave it for the user.*A large one outside those lines, propose it' $P/addressing-review.md && grep -q '^- \*\*nitpick\*\*: fix it when its fix is small, or when it.s in lines this PR changed and crosses no bound' $P/addressing-review.md && grep -q '^- \*\*pre-existing\*\*.*Fix it in the PR when its fix is small.*Propose it when its fix is large' $P/addressing-review.md && grep -q 'The exception is a finding of automated review: when its fix is small it.s fixed in the PR' $A/implementer.md"
check "the summary says fix-later and nitpick fixes weren't reviewed again, ahead of a plain clean ending" \
  "grep -q 'improvements made after it haven.t been reviewed again' $C/../templates/review-comment.md && awk '/^     - clean, with fix-later or nitpick fixes committed for it:/ && !f {f=NR} /^     - clean: / && !c {c=NR} END {exit !(f && c && f < c)}' $C/../templates/review-comment.md"
for f in $A/lead.md $A/goal-lead.md $A/implementer.md; do
  check "$(basename "$f") records each decision with crew decide, saying whose call it was" \
    "grep -q '^- Record each decision.* with .crew decide <task> user|lead.*.user. when it records the user.s own words or answer' $f && grep -q 'A line typed under Decisions is no decision crew counts' $f"
done
check "LEDGER.md says a line typed under Decisions isn't a decision" \
  "grep -q 'A line typed under Decisions is no decision of yours' $REPO_DIR/LEDGER.md"
check "pr-review takes only the decisions crew user-decisions prints as the user's, and never sorts them into hard constraints" \
  "grep -q 'every line .crew user-decisions <task>. prints, and no other' $SK/SKILL.md && grep -q '^Write .None recorded.. The user.s decisions all go under stated intent' $SK/SKILL.md"
check "pr-review turns the PR body's and commit messages' headings into #### ones, so stated intent stays the last section" \
  "grep -q 'Turn each .#. or .##. heading in them into a .####.' $SK/SKILL.md"
check "a review whose reviewer failed is marked in the record, and the summary has a truthful line for it" \
  "grep -q 'Reviewers: Claude reviewer and Codex (failed: <what happened>)' $SK/SKILL.md && grep -q 'None could finish, so this PR hasn.t had an automated review' $C/../templates/review-comment.md && ! grep -q 'None found anything to fix' $C/../templates/review-comment.md"
check "workers can't run codex themselves, only through crew codex, which runs it read-only" \
  "jq -e >/dev/null '.permissions.deny | index(\"Bash(codex *)\")' $C/worker-settings.json && [[ \$(grep -l 'exec.Command(\"codex\"' $REPO_DIR/cmd/crew/*.go) == $REPO_DIR/cmd/crew/cmd_codex.go ]]"
check "pr-review records each reviewer run's cost as crew prints it, a run that failed or stalled included, and never works one out itself" \
  "grep -q 'crew review-cost <agent id>' $SK/SKILL.md && grep -q 'the line .crew codex. wrote to .<out prefix>.cost.' $SK/SKILL.md && grep -q 'Never work out a cost yourself' $SK/SKILL.md && grep -q '^  - Round <n>, Codex: <its cost in that round>' $SK/SKILL.md && grep -q 'a run that failed or stalled included' $SK/SKILL.md"
check "pr-review is one flow over the reviewers it launched: CODEX_REVIEW only decides whether Codex is launched, and Codex runs only through crew codex" \
  "[[ \$(grep -c CODEX_REVIEW $SK/SKILL.md) == 1 ]] && grep -q '^## 4. Launch the reviewers' $SK/SKILL.md && grep -q 'crew codex <review root> <briefing dir>/codex-prompt-0.md' $SK/SKILL.md && grep -q 'crew codex <review root> <briefing dir>/codex-prompt-<n>.md' $SK/SKILL.md && ! grep -rq 'crew codex reply' $SK $A $REPO_DIR/cmd && ! grep -qE '(^|[^-])codex (exec|resume)' $SK/SKILL.md"
check "pr-review has the session start every crew codex as a lone command, so the Bash(crew *) rule approves it without the classifier" \
  "grep -q 'Make that the whole command: no .cd. (every path is absolute), variables, redirects, heredocs' $SK/SKILL.md && grep -q 'Write the prompt with the Write tool' $SK/SKILL.md && grep -q 'then, as in step 4, run in the background and alone' $SK/SKILL.md"
check "Codex, like the Claude reviewer, leaves commit messages until it has derived intent" \
  "grep -q '^> them until you have written your derived intent' $SK/SKILL.md && grep -qF 'git --no-optional-locks log --format=%H <range>' $SK/SKILL.md"
check "rounds run only between two reviewers that reported, up to AUTO_REVIEW_REBUTTALS (2 by default), and both reviewers start fresh in each" \
  "grep -q 'Skip this step unless both reviewers reported' $SK/SKILL.md && grep -q 'crew config AUTO_REVIEW_REBUTTALS --project' $SK/SKILL.md && grep -qx 'AUTO_REVIEW_REBUTTALS=2' $C/defaults.env && grep -qx 'CODEX_REVIEW=\"no\"' $C/defaults.env && grep -q 'Both reviewers start fresh in every round, never resumed' $SK/SKILL.md"
check "the rubric asks for each finding's class and every instance of it, and its report shows both" \
  "grep -q 'Name the class of defect in a phrase' $SK/rubric.md && grep -q 'of that class in the change, not only the first one you met' $SK/rubric.md && grep -q '^   Class: <the class of defect>. Instances: ' $SK/rubric.md"
check "the rubric tags a finding pre-existing by its failure at the fork point, not by unchanged lines, and the tag is never a fifth severity" \
  "grep -q 'If the failure already happens at the fork point' $SK/rubric.md && grep -q 'Unchanged lines aren.t enough' $SK/rubric.md && grep -qF '[must fix | should fix | fix later | nitpick] [pre-existing] <title>' $SK/rubric.md && [[ \$(grep -cE '^- .(must fix|should fix|fix later|nitpick).: ' $SK/rubric.md) == 4 ]] && ! grep -qE '^- .pre-existing.: ' $SK/rubric.md"
check "only reviewers tag a finding pre-existing, all that hold it: pr-review checks the tag at the fork point and settles it on the Agreed severity line" \
  "grep -qF 'git show <fork sha>:<path>' $SK/SKILL.md && grep -q 'Never add the tag to a finding no reviewer tagged' $SK/SKILL.md && grep -q 'and every reviewer that holds the finding gave it the tag, in its report or a' $SK/SKILL.md && grep -q 'but the reviewers that hold it still disagree about the tag after the rounds: it.s' $SK/SKILL.md && grep -q '^- Agreed severity: .*| pre-existing: <severity> |' $SK/SKILL.md"
check "a rebuttal round can contest a pre-existing tag: a tag one holder gave is open to the other, and both reviewers can take or drop it" \
  "grep -q 'tag that one reviewer holding the finding gave and another didn.t is open to the one that didn.t' $SK/SKILL.md && grep -q 'keeps the finding.s .pre-existing. tag as it stands' $SK/SKILL.md && grep -q 'add .pre-existing. to give it the tag, or .not pre-existing. to drop it' $SK/SKILL.md"
check "the worker fixes every instance of a finding's class that the change brings in, and the rubric has an old instance reported on its own" \
  "grep -q 'fix every instance of the finding.s class that fails because of this change' $P/addressing-review.md && grep -q 'already failed the same way at the fork point.*handle it as the pre-existing bullet says' $P/addressing-review.md && grep -q 'report them as two findings, and tag only the old one' $SK/rubric.md"
check "only a code change closes a must fix: one that only a deploy step or the docs could close is left for the user with its cost" \
  "grep -q 'Only a code change that removes the failure fixes a must fix' $P/addressing-review.md && grep -q 'with the cost as its .why.: what fails, for whom, and for how long' $P/addressing-review.md"
check "the summary lists pre-existing findings in a section of their own after Left for later, and gives a deploy window's cost" \
  "awk '/^\*\*Left for later\*\*/ {l=NR} /^\*\*Already on <base branch>\*\*/ {a=NR} /^\*\*Left for you\*\*/ {y=NR} END {exit !(l && a && y && l < a && a < y)}' $C/../templates/review-comment.md && grep -q 'deploy window' $C/../templates/review-comment.md"
check "LEDGER.md has the pre-existing agreed severity, the proposal's bound and the cost of a must fix left for the user" \
  "grep -q 'pre-existing: <severity>' $REPO_DIR/LEDGER.md && grep -q 'proposal <file name>: its fix would <why it.s large>' $REPO_DIR/LEDGER.md && grep -q 'left for the user: <the cost>.: a must fix that only a deploy step' $REPO_DIR/LEDGER.md"
check "the reviewers' prompts name the commits this review reads, not the whole change" \
  "grep -q '^> Review .<from sha>..HEAD. in' $SK/SKILL.md && grep -q '^  > Rebuttal round <n> on .<from sha>..HEAD. in' $SK/SKILL.md && ! grep -q 'Review .<fork sha>..HEAD.' $SK/SKILL.md"
check "the record's Range line says where the range starts and always names the fork point" \
  "grep -qF -- '- Range: \`<from sha>..<HEAD sha>\`, <count> commits on \`<branch>\` since <\`<base branch>\` | review <N>> (fork point \`<fork sha>\`)' $SK/SKILL.md && ! grep -q 'fork point from the PR.s base' $SK/SKILL.md && grep -q 'the fork point (.fork point <sha>.)' $REPO_DIR/LEDGER.md"
check "the skill, rubric and reviewer name a later review's two scopes, and which each step uses" \
  "grep -q '^- \*\*the change\*\*, .<fork sha>..HEAD.' $SK/SKILL.md && grep -q '^- \*\*the new commits\*\*, .<from sha>..HEAD.' $SK/SKILL.md && grep -q '^- \*\*Reading\*\*: the reviewers read the new commits' $SK/SKILL.md && grep -q '^- \*\*Deriving intent\*\*: from the new commits' $SK/SKILL.md && grep -q '^- \*\*Comparing with stated intent\*\*: whether the new commits serve the stated intent of the change' $SK/SKILL.md && grep -q '^- \*\*The .pre-existing. tag\*\* (steps 5 and 7): against the fork point' $SK/SKILL.md && grep -q '^- \*\*the change\*\*: ' $SK/rubric.md && grep -q '^- \*\*the new commits\*\*: what you review' $SK/rubric.md && grep -q 'is not a divergence' $SK/rubric.md && grep -q 'A defect from an earlier commit of the change is the change.s own' $SK/rubric.md && grep -q 'the change, everything the PR does, and the new commits' $A/reviewer.md"
check "the briefing keeps exactly its four headings: the earlier reviews are a file of their own" \
  "[[ \$(grep -o '^### .## [^\`]*.\$' $SK/SKILL.md | tr '\n' '|') == '### \`## Scope\`|### \`## How to verify\`|### \`## Hard constraints\`|### \`## Stated intent\`|' ]] && grep -q 'write .earlier-reviews.md. beside the briefing' $SK/SKILL.md && grep -q 'They go in a file of their own, not in the' $SK/SKILL.md"
# crew's Go code follows two of the skill's rules too. Each sum changes with any edit to its rule: when one fails,
# see whether the function it names needs the change, then put the new sum here. statedIntent differs on purpose in
# two ways: it takes the PR's text from crew's records, not from GitHub, and it demotes headings in every part.
check "the skill's range rule is unchanged since nextReviewRange (cmd/crew/driver_review_range.go) was last checked against it" \
  "[[ \$(sed -n '/^- ..Find the last reviewed head/,/nothing new to read/p' $SK/SKILL.md | cksum) == '612844460 1145' ]]"
check "the skill's stated-intent rule is unchanged since statedIntent (cmd/crew/driver_briefing.go) was last checked against it" \
  "[[ \$(sed -n '/^### .## Stated intent/,/delete the sentence/p' $SK/SKILL.md | cksum) == '948590375 1559' ]]"
# cmd/crew/driver_briefing.go writes the briefing in a raw string, each heading on a line of its own.
BRIEFING=$REPO_DIR/cmd/crew/driver_briefing.go
check "crew's own briefing has the skill's headings, in its order" \
  "[[ \$(grep '^## ' $BRIEFING) == \$(sed -n 's/^### .\(## [^\`]*\).\$/\1/p' $SK/SKILL.md) ]]"
check "crew's own briefing starts with the skill's first line" \
  "grep -q 'return .Code review\$' $BRIEFING && grep -q '^.Code review.\. Then exactly these four' $SK/SKILL.md"
check "crew's own briefing has the parts of the skill's stated intent, in its order" \
  "[[ \$(grep -o '\"### [^\\\\]*' $BRIEFING | tr -d '\"') == \$(sed -n 's/^- .\(### [^\`]*\).:.*/\1/p' $SK/SKILL.md) ]]"
check "the reviewer stops at the briefing's stated intent" \
  "grep -q 'its sections up to .## Stated intent.\. Stop there' $A/reviewer.md"
# The awk reads the first fenced block after "**The earlier reviews.**": its only "- " lines are Range, Finding,
# Agreed severity, Outcome and a withdrawn finding's Round reply.
check "the earlier-reviews file quotes only each finding's heading, Finding, agreed severity, outcome and the user's decision, and a withdrawn one's withdrawing reply, from the second review on" \
  "awk '/^\*\*The earlier reviews\.\*\*/ {e=1} e && /^\`\`\`/ {f++; next} e && f == 1 && /^- / && !/^- (Range|Finding|Agreed severity|Outcome|The user decided|Round <n>, <reviewer>):/ {bad=1} e && f == 1 && /^- Finding:/ {n++} e && f == 1 && /^- Agreed severity:/ {n++} e && f == 1 && /^- Outcome:/ {n++} END {exit !(f >= 2 && !bad && n == 3)}' $SK/SKILL.md && grep -q 'Nothing else goes in: no Verdict lines' $SK/SKILL.md && grep -q 'go in only for a finding whose agreed severity is .withdrawn.: quote, verbatim, the round reply in' $SK/SKILL.md && grep -q 'no other round replies' $SK/SKILL.md && grep -q 'For the PR.s first review there is no file' $SK/SKILL.md"
check "both reviewers read the earlier reviews only after writing their findings" \
  "grep -q 'add this paragraph to both reviewers. prompts, Codex.s and the Claude' $SK/SKILL.md && grep -q '^> Earlier reviews of this PR are in .<earlier reviews path>.. Don.t read it until you have written your findings' $SK/SKILL.md && grep -qx '## Earlier reviews' $SK/rubric.md && grep -q 'Don.t read it until you have' $SK/rubric.md && grep -q '^6\. If your prompt names earlier reviews, only now read them' $A/reviewer.md"
check "a reviewer marks each finding new or a repeat of the latest earlier finding, and drops a repeat of a settled finding without new evidence" \
  "grep -qF 'Earlier: <new | repeat of review <N> #<k>>' $SK/rubric.md && grep -q 'When more than one earlier review raised it, name the latest' $SK/rubric.md && grep -q '^A repeat names the latest earlier finding of the same defect' $SK/SKILL.md && grep -q 'Drop a repeat of a finding that an earlier review settled any way but .fixed in' $SK/rubric.md && grep -q 'is still there in the code, raise it as a finding' $SK/rubric.md"
check "each finding in the record has an Earlier line after Raised by, and only a reviewer marks a repeat" \
  "awk '/^- Raised by: / {r=NR} /^- Earlier: <new [|] repeat of review <N> #<k>>/ {e=NR} END {exit !(r && e == r + 1)}' $SK/SKILL.md && grep -q 'a repeat only ever comes from a reviewer' $SK/SKILL.md && grep -q 'only a reviewer marks a repeat; the worker may reject the mark, never add one' $REPO_DIR/LEDGER.md"
check "a finding whose verdict flips between reviews is recorded as flipped, ahead of split and pre-existing" \
  "grep -q '^- Agreed severity: .*| flipped: <severity>, was <earlier> in review <N> |' $SK/SKILL.md && grep -q 'agreed severity .withdrawn., or outcome' $SK/SKILL.md && ! grep -q 'agreed severity .withdrawn. or .disputed.' $SK/SKILL.md && grep -q '.flipped:. comes first on' $SK/SKILL.md && grep -q 'flipped: <severity>, was <earlier> in review N' $REPO_DIR/LEDGER.md"
check "the worker leaves a flipped finding, and a repeat of one already left for the user, with the user until they decide it" \
  "grep -q '^These stay with the user until they.ve decided them, so don.t change the code for them' $P/addressing-review.md && grep -q '^- a repeat, whose mark you keep, of a finding an earlier review left for the user' $P/addressing-review.md && grep -q '^- a finding whose .flipped. label you keep' $P/addressing-review.md && grep -q 'user.s decisions or review comments in the briefing ask for it' $SK/rubric.md"
check "the summary says what each review read, and never that every review reads the whole PR" \
  "! grep -q 'Each review reads the whole PR' $C/../templates/review-comment.md && grep -q 'Each read only the commits since the last finished review' $C/../templates/review-comment.md && ! grep -rq 'since the review before' $C/../templates $A $SK $REPO_DIR/SETUP.md && grep -q '<What they read, from the list above.>' $C/../templates/review-comment.md && grep -q 'reviews disagreed about it' $C/../templates/review-comment.md && grep -q 'Each finding is listed by its outcome. One whose outcome is .withdrawn in round <n>.' $C/../templates/review-comment.md && ! grep -q 'each of the whole PR' $REPO_DIR/SETUP.md"
check "a worker that changes existing code its tests don't cover, refactors included, first commits tests that pin it, or returns why it didn't" \
  "grep -q 'When your plan changes existing code, a refactor included, and the existing tests don.t already cover what it touches, your first commit adds tests that pass on the code as it is' $P/implementing.md && grep -q 'Otherwise, skip the pin and return why as .no_pin.' $P/implementing.md"
check "a worker simplifies only its own change with /simplify, and runs its review agents on Sonnet" \
  "grep -q '/simplify the changes in <fork>..HEAD., where .<fork>. is what .git merge-base origin/{{BASE}} HEAD. prints' $P/exhaling.md && grep -q 'touches lines your branch didn.t change, or crosses a bound' $P/exhaling.md && grep -q 'start each one with .model: .sonnet.' $P/exhaling.md"
check "the lead turns pre_pr_review off by the automated-review rule, never for a high-risk task, and names it in its intake summary" \
  "grep -q 'Its pre-PR passes\\.\\*\\* Turn off the simplify pass over the diff and the casual observer (.crew set <task> pre_pr_review no.) in the same case as automated review' $A/lead.md && grep 'Its pre-PR passes' $A/lead.md | grep -q 'Never turn it off for a high-risk task' && grep -q 'whether its automated review and its pre-PR passes are off' $A/lead.md"
check "the lead passes on the worker's diagnosis of a review that didn't settle, checked against the record" \
  "grep -q 'with the worker.s diagnosis under \"Why review didn.t settle\".*Check the diagnosis against the review record before you pass it on' $A/lead.md && grep -qF \"Why review didn't settle\" <<<\"\$SRC\""
check "the summary ends an unconverged pass with the proposed pieces when it proposes a split, otherwise with the unreviewed fixes, never with the limit running out" \
  "! grep -q 'The limit ran out' $C/../templates/review-comment.md && grep -q 'Review didn.t settle' $C/../templates/review-comment.md && grep -q 'pass proposes a split, add \"Proposed instead:\"' $C/../templates/review-comment.md && grep -q '\"The latest fixes haven.t been reviewed again.\"' $C/../templates/review-comment.md && grep -q 'never \"tasks\"' $C/../templates/review-comment.md && awk '/^     - no reviewer reported in any review:/ {a=NR} /^     - no reviewer reported in it:/ {l=NR} END {exit !(a && l && a < l)}' $C/../templates/review-comment.md"
check "the goal lead answers a split question, and both leads split a task the one way, in lead.md's Splitting a task: crew split puts the pieces where the task was, a stacked task on the last piece, which crew tick restacks and retargets, a task that needed it on every piece" \
  "grep -q '^- \\*\\*A split question\\.\\*\\*.*.crew answer <task> <id> --split \"' $A/goal-lead.md && grep -q '^- \\*\\*A chosen split\\.\\*\\*.*Split the task as .Splitting a task. in .lead.md. says, recording it with .crew split.' $A/goal-lead.md && grep -q 'A split question, a worker proposing smaller pieces' $A/lead.md && S=\$(section '## Splitting a task' $A/lead.md) && grep -q 'A task stacked on it is stacked on the last piece: once that branch is on origin, .crew tick. restacks it if it needs to, and retargets its open PR' <<<\"\$S\" && ! grep -q 'crew followup <child>' <<<\"\$S\" && ! grep -q 'gh pr edit --base' $A/lead.md && grep -q 'A task that needed it needs every piece in its place, with its other waits kept' <<<\"\$S\" && grep -q 'A go-ahead on it waits for every piece' <<<\"\$S\" && grep -q 'When a task is stacked on the one you split, make the pieces one stack instead, each on the one before' <<<\"\$S\" && ! grep -q 'the task was dispatched, so its pieces' <<<\"\$S\""
check "lead.md's Splitting a task follows Stacked tasks, and covers a task not yet dispatched as well as a dispatched one" \
  "awk '/^## Stacked tasks\$/ {s=NR} /^## Splitting a task\$/ {p=NR} END {exit !(s && p > s)}' $A/lead.md && S=\$(section '## Splitting a task' $A/lead.md) && grep -q 'or after dispatch, when its worker.s split proposal is taken' <<<\"\$S\" && grep -q 'A task not yet dispatched becomes the first piece: narrow its brief to match' <<<\"\$S\" && grep -q 'A dispatched task.s brief is its worker.s agreement, so it stays as it is and every piece is new' <<<\"\$S\" && grep -q 'Abandon a dispatched task\\*\\* last: settle crew.s question with .crew answer <task> <id>.*crew set <task> status abandoned.' <<<\"\$S\""
check "Splitting a task links each piece by depends_on or by stacking, then records the split with crew split, which gives the pieces what the task needed, so nothing is re-pointed by hand" \
  "S=\$(section '## Splitting a task' $A/lead.md) && grep -q 'Either it waits for that one to merge (\`crew set <piece> depends_on <that piece>\`), or it.s stacked on it (\`--on <that piece>\` when you open it), when the user doesn.t want to wait' <<<\"\$S\" && grep -q 'A piece that builds on none of the others gets no link to them. If the task was stacked, open the first piece .--on. its parent' <<<\"\$S\" && grep -q '^3\\. \\*\\*Record the split\\*\\*: .crew split <task> <piece> <piece>….' <<<\"\$S\" && grep -q 'so you re-point nothing by hand' <<<\"\$S\" && grep -q 'Each piece needs what the task needed, its stack parent included' <<<\"\$S\" && ! grep -q 'stack it (see .Stacked tasks.)' $A/lead.md"
check "nothing points at the old Replacing a task bullet" "! grep -q 'Replacing a task' $A/*.md $REPO_DIR/*.md"
check "only lead.md's Splitting a task says how to record a split, and no agent re-points what waits on a split task by hand" \
  "[[ \$(cat $A/*.md | grep -c 'crew split <task>') == 1 && \$(section '## Splitting a task' $A/lead.md | grep -c 'crew split <task>') == 1 ]] && ! grep -qi 'crew set <child> base' $A/*.md"
check "a brief's Size holds the lead's estimate in the form the brief standard and intake step 7 give" \
  "section '### The brief standard' $A/lead.md | grep -qF '**Size**: \`About <n> lines: <areas>\`' && grep -q '^7\\. \\*\\*Right-size it.*Write it under the brief.s Size as .About <n> lines: <areas>.' $A/lead.md"
check "intake step 7 splits a plan past MAX_PR_LINES or holding two concerns, as Splitting a task says, and no agent keeps another measure of too big" \
  "awk '/^7\\. \\*\\*Right-size it/ && /crew config MAX_PR_LINES --project <p>/ && /two concerns that would be reviewed for different things/ && /Splitting a task. says how/ {ok=1} END {exit !ok}' $A/lead.md && ! grep -q 'few hundred lines' $A/*.md && grep -q '^3\\. .*An item too big for one PR becomes a few tasks, as .Splitting a task. in .lead.md. says' $A/goal-lead.md"
check "the brief reviewer asks the Size question, and raises a brief past MAX_PR_LINES or holding two concerns with a proposed split" \
  "grep -q '^   - \\*\\*Size\\.\\*\\*.*crew config MAX_PR_LINES --project <project>.*Does it hold one concern, or two that would be reviewed for different things.*holding two concerns, is a Raise' $A/brief-reviewer.md && grep -q 'For a Size finding, the remedy is a proposed split: the pieces in order, the objective each meets, and which piece it builds on' $A/brief-reviewer.md"
check "the brief reviewer judges the objective and the gates, and never proposes a design" \
  "(for q in 'The objective' 'What each gate measures' 'A wrong result that passes' 'Reachable gates' 'Facts and traps'; do grep -q \"^   - \\*\\*\$q\\.\\*\\*\" $A/brief-reviewer.md || exit 1; done) && grep -q 'the remedy is a sharper measure of the objective' $A/brief-reviewer.md && grep -q 'a line for Out of scope when the user.s words rule that way out' $A/brief-reviewer.md && grep -q 'Raise means.*the objective or a gate goes against the project.s memory or the rules in CLAUDE.md or AGENTS.md' $A/brief-reviewer.md && grep -q '^- \\*\\*The design\\.\\*\\* Never propose a structure' $A/brief-reviewer.md"
check "the lead settles brief-review findings in the brief, never with a gate on the method, and the goal lead follows it" \
  "section '## Intake: turning a request into a brief' $A/lead.md | grep -q '^   - When the review arrives, settle each finding: change the objective, a gate, Context, Out of scope or Size (splitting the task, when it.s too big), or keep the brief and know why. A finding never adds a gate on the method' && grep -q 'Settle each finding yourself, as step 8 says' $A/goal-lead.md"
check "nothing describes the brief reviewer as a review of the brief's structure" \
  "! grep -q \"review of a finished brief's structure\\|structural questions\\|structural problems\\|adds no new structure\" $A/brief-reviewer.md $A/lead.md $A/goal-lead.md $REPO_DIR/ARCHITECTURE.md $REPO_DIR/SETUP.md $REPO_DIR/README.md"
check "the goal lead settles a Size finding by splitting, or by a re-estimate it logs with evidence, and parks when unsure" \
  "grep -q '^  - Settle a Size finding by splitting the task, as .Splitting a task. in .lead.md. says, unless the code the objective touches shows it.s one concern under .MAX_PR_LINES.: then correct the brief.s .Size:. line and log that evidence under .Brief review:.\\. When you can.t tell, park it (see .Park what isn.t yours to decide.)' $A/goal-lead.md"
# The rule for splits is stated word for word in these three files (the rubric wraps its lines, and its first
# word is capitalised): fold newlines to spaces, then look for the rule's start and its closing sentence.
RULE='state that more than one of them owns, an answer worked out in more than one of them, a protocol between them (a hold and release, a rule about which starts first, an event that passes on another piece'
check "the rule for splits, with both halves, reads the same in the lead's intake, the brief reviewer and the review rubric, and the goal lead follows the lead's" \
  "(for f in $A/lead.md $A/brief-reviewer.md $REPO_DIR/.claude/skills/pr-review/rubric.md; do [[ \$(tr '\\n' ' ' <\$f | tr -s ' ') == *'plit a unit that does two jobs; a split is wrong when its pieces need, to work, $RULE'*'or links that run both ways. Pieces that need any of these are one job'* ]] || exit 1; done) && grep -q 'The rule for splits in step 6' $A/goal-lead.md"
check "the brief reviewer raises an earlier attempt's design, a line that keeps the problem in place, and gates that together leave one kind of design" \
  "(for q in 'A design carried from an earlier attempt' 'What stays as it was' 'The gates together'; do grep -q \"^   - \\*\\*\$q\\.\\*\\*.*is a Raise\" $A/brief-reviewer.md || exit 1; done) && grep -q 'Raise means.*holds an earlier attempt.s design.*keeps part of the problem in place, the gates together leave only one kind of design' $A/brief-reviewer.md"
check "a split piece's objective comes from the user's problem, and the old branch's design reaches its brief only as fact" \
  "S=\$(section '## Splitting a task' $A/lead.md) && grep -q 'restated from their words under the task.s Goal' <<<\"\$S\" && grep -q 'Put one in a piece.s brief only as a fact in Context. It goes in the objective, a gate or Out of scope only if the user.s own words decided it. When you can.t tell whose a call was, it isn.t theirs' <<<\"\$S\""
check "the lead says what the gates cost before it recommends one, shows the design in its summary, and keeps it out of the task file" \
  "grep -q '^   - \\*\\*Say what the gates cost\\.\\*\\* Before you recommend a gate.*from the need the user stated.*it never goes into the task file' $A/lead.md && grep -q '^   - Straight away, show the user a compact summary.*the simplest design that passes them all' $A/lead.md"
check "a worker's split proposal describes each piece by what a person gets, and names the commits and paths it carries over" \
  "grep -q '^  - .gives.: what a person gets from it, described as the task.s Goal would' $P/proposing-split.md && grep -q '^    - .gives.: what a person gets from it' $P/answering.md && grep -q '^  - .takes.: the paths it carries over' $P/proposing-split.md"
check "the goal lead writes the simplest design passing the gates to its goal file, not the task file, and the lead passes it on with the PR" \
  "grep -qF '<task>: simplest design passing the gates: ' $A/goal-lead.md && grep -q 'Keep the design out of the task file' $A/goal-lead.md && grep -q 'take the loosest one under which the item would still be met' $A/goal-lead.md && grep -q 'pass on as well the newest .simplest design passing the gates. line for it in its goal file.s Log' $A/lead.md"
check "workers may spawn reviewer" "jq -e >/dev/null '.permissions.deny | index(\"Agent(reviewer)\") | not' $C/worker-settings.json"

# --- the goal lead follows the lead's intake by reading those sections of the installed lead.md
for h in "## Intake: turning a request into a brief" "### The brief standard" "## Stacked tasks" "## Splitting a task"; do
  check "goal-lead reads lead.md's \"${h#\#* }\", which still exists" "grep -qxF '$h' $A/lead.md && grep -qF '\"${h#\#* }\"' $A/goal-lead.md"
done
check "goal-lead parks a question with crew ask, and hands one on to the user with crew hand-on, which logs the line lead.md expects" \
  "grep -q 'ask each question with .crew ask <task> \"<question>\".' $A/goal-lead.md && grep -q 'hand it on with .crew hand-on <task> <id> \"<why>\".: crew logs .For the user: <why>.' $A/goal-lead.md && grep -q 'Log says \"For the user\"' $A/lead.md && grep -qF 't.Log(\"For the user: \" + why)' $REPO_DIR/cmd/crew/cmd_question.go"
check "goal leads may read the installed lead.md without a prompt" "jq -e >/dev/null '.permissions.allow | index(\"Read(~/.claude/agents/lead.md)\")' $LS"
check "goal-lead never dispatches; crew tick does" "grep -q 'Never .crew dispatch.: .crew tick. dispatches your ready tasks' $A/goal-lead.md"

# --- project memory: every agent but the casual observer knows how to suggest to it, and none restates the rule crew prints with it
check "the rule for weighing project memory is written once, in crew, and in no agent profile" \
  "grep -q '^const memoryRule = ' <<<\"\$SRC\" && ! grep -qi 'auto memory' $A/*.md"
for f in implementer:'--source worker:<task>' gardener:'--source gardener' goal-lead:'crew remember "<fact>" --why "<reason>"`' lead:'--source user'; do
  a=${f%%:*} src=${f#*:}
  check "$a suggests project memory with crew remember ($src), and checks the suggestions first" \
    "grep -qF -- '$src' $A/$a.md && grep -q 'crew remember' $A/$a.md && grep -q 'crew show memory-suggestions' $A/$a.md"
done
check "the brief reviewer reads the project's memory, which isn't loaded for a subagent" "grep -q 'crew memory --project <project>' $A/brief-reviewer.md"
check "the casual observer knows nothing of project memory" "! grep -qi 'memory' $A/casual-observer.md"
check "the lead copies an approved suggestion into memory.md unchanged and settles each with crew keep or crew decline" \
  "grep -q 'copy the suggestion.s text after its ID into .memory.md. unchanged' $A/lead.md && grep -q 'crew keep <id>' $A/lead.md && grep -q 'crew decline <id> --why' $A/lead.md"

summary guard

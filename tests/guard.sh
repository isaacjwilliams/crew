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
# --- tripwires: the worker's GitHub allowances match its prompt
for r in 'gh pr merge *' 'gh pr close *' 'gh pr review *' 'gh run cancel *' 'gh run delete *' 'git push --force *' 'git push -f *' 'git push --force-with-lease*'; do
  check "worker denies $r" "jq -e >/dev/null --arg r 'Bash($r)' '.permissions.deny | index(\$r)' $C/worker-settings.json"
done
for r in 'git push -u origin HEAD' 'gh pr create *' 'gh pr edit *' 'gh pr ready *' 'gh run view *' 'gh run rerun --failed *' 'gh run watch *'; do
  check "worker allows $r" "jq -e >/dev/null --arg r 'Bash($r)' '.permissions.allow | index(\$r)' $C/worker-settings.json"
done
check "the implementer pushes after every commit, with the push commands its settings allow" \
  "grep -q 'Push after every commit, .git push -u origin HEAD. the first time and .git push. after that' $A/implementer.md && jq -e >/dev/null '.permissions.allow | index(\"Bash(git push -u origin HEAD)\") and index(\"Bash(git push)\")' $C/worker-settings.json"
check "the implementer stops when this machine no longer runs the crew" "grep -q 'this machine no longer runs the crew (.crew runs on <machine>.), stop there' $A/implementer.md"
check "the implementer force-pushes on its own, with an explicit lease, through the crew command that pushes only its branch" \
  "grep -q 'record where origin has it: .git rev-parse origin/<branch>.' $A/implementer.md && grep -qF 'crew force-push <task> <recorded sha>' $A/implementer.md && grep -q 'Run it as a command on its own, with no' $A/implementer.md && grep -qF 'addCommand(\"force-push\"' <<<\"\$SRC\""
check "the restack note's push uses the crew command the implementer is told to use" \
  "grep -qF '\"crew force-push \" + r.task + \" \" + r.lease' <<<\"\$SRC\" && grep -q 'Push with the .crew force-push …. command the note gives' $A/implementer.md"
check "implementer prompt spells out the GitHub allowances" "grep -q '^## On GitHub, you may do exactly this' $REPO_DIR/agents/implementer.md"
check "implementer answers every kind of review comment with crew reply, posts one automated-review summary a pass with crew review-summary, one CI comment a red build with crew ci-summary, and no other comments" \
  "grep -q 'reply to the review comments on it with .crew reply.: inline threads, conversation comments and review summaries' $A/implementer.md && grep -q '.crew review-summary <task> <file>., one summary comment for each pass of automated review' $A/implementer.md && grep -q 'Post one comment for each red build with .crew ci-summary <task> <sha> <file>.' $A/implementer.md && grep -q 'posting any comment that isn.t a .crew reply., the .crew review-summary. or a .crew ci-summary.;' $A/implementer.md"
check "implementer reads CI logs, reruns only failed jobs once and watches them with the gh run commands its settings allow, and never cancels a run" \
  "grep -q 'read the logs with .gh run view., rerun a run.s failed jobs once with .gh run rerun --failed <run>. and watch it with .gh run watch.' $A/implementer.md && grep -q 'Never rerun a whole run, and never cancel one' $A/implementer.md && grep -q '.gh run rerun --failed <run>. and then .gh run watch <run> --exit-status.' $A/implementer.md"
check "implementer names no CI service but GitHub Actions: for any other, the project says how" \
  "! grep -qiE 'semaphore|circleci|buildkite|jenkins|travis|gitlab|teamcity|drone' $A/implementer.md $C/worker-settings.json && grep -q 'For any other CI, read its logs the way the project.s AGENTS.md or memory says' $A/implementer.md"
check "a red build comes to the implementer as a round's CI line, which it handles before the comments, with the shipped template" \
  "awk '/^## Workflow: review rounds/ {w=1} w && /^4\\. If a round has a .CI failed on <sha>: <checks>. line/ && !c {c=NR} w && /^5\\. Address every comment/ && !a {a=NR} END {exit !(c && a && c < a)}' $A/implementer.md && grep -q 'fill in .templates/ci-comment.md.' $A/implementer.md && [[ -f $C/../templates/ci-comment.md ]] && grep -qF '\"- [ ] %s%s: %s\\n\\n\", ciFailedOn' <<<\"\$SRC\" && grep -qF 'const ciFailedOn = \"CI failed on \"' <<<\"\$SRC\""
check "red CI the worker says its branch didn't cause is its ci-summary --not-the-branch, in lead.md as in the implementer's prompt" \
  "grep -qF 'rounds whose red CI the worker said its branch didn'\''t cause (\`crew ci-summary --not-the-branch\`) don'\''t count' $A/lead.md && grep -qF 'crew ci-summary --not-the-branch <task> <sha> <file>' $A/implementer.md"
check "a conflict with the base comes to the implementer as a round's line, which it handles first by merging the base in and pushing without force, then ticks" \
  "awk '/^## Workflow: review rounds/ {w=1} w && /^3\\. Fetch and fast-forward/ && /If a round has a .Conflicts with <base> at <sha>. line/ && !m {m=NR} w && /^4\\. If a round has a .CI failed on/ && !c {c=NR} END {exit !(m && c && m < c)}' $A/implementer.md && grep -q '^   - .git fetch origin., then .git merge origin/<base>.' $A/implementer.md && grep -q '^   - Run the checks, commit the merge, and push it with plain .git push., never a force-push.' $A/implementer.md && grep -q '^   - Tick the line. It needs no PR comment' $A/implementer.md && grep -qF '\"- [ ] %s%s at %s\\n\\n\", conflictsWith' <<<\"\$SRC\" && grep -qF 'conflictsWith = \"Conflicts with \"' <<<\"\$SRC\""
check "implementer's ground rule turns on the hand-over: rebase a conflict before it; after it, rebase only for a restack, and merge only when the task isn't stacked" \
  "grep -q '^- Stay on your branch. Until you first hand your PR over (first-run step 10), rebase it onto its base when it conflicts, then force-push it with a lease.*Once you.ve handed it over, never rewrite it: rebase only for a restack (below). If your task isn.t stacked, resolve a conflict by merging the base in.*A stacked task.s conflicts wait for its restack.' $A/implementer.md"
check "implementer reacts to review comments only with crew react, never with gh" \
  "grep -q 'react to them with .crew react. as .Workflow: review rounds. says. Never reply or react with .gh. directly' $A/implementer.md && grep -q 'adding any reaction but a .crew react.;' $A/implementer.md"
check "on a review round, the implementer reacts 👀 to every item before reading them, and 🚀 before changing code for one" \
  "awk '/^## Workflow: review rounds/ {w=1} w && /^1\\. .*crew react <task> eyes/ && !e {e=NR} w && /^2\\. Read the rounds/ && !r {r=NR} w && /^5\\. Address every comment/ && !a {a=NR} w && /make the change: .*before you start on it, react 🚀 with .crew react <task> rocket <id>./ && !k {k=NR} w && /^6\\. Run checks, commit/ && !c {c=NR} END {exit !(e && e < r && r < a && a < k && k < c)}' $A/implementer.md && grep -q 'react 🚀 to the comment behind each .Automated review requested (comment <id>). line, run a new pass' $A/implementer.md"
check "after automated review, the implementer carries on at the review-round step that runs the pass, not an earlier one" \
  "n=\$(sed -n 's/.*or step \\([0-9]*\\) of \"Workflow: review rounds\".*/\\1/p' $A/implementer.md) && [[ -n \$n ]] && awk -v n=\"\$n\" '/^## Workflow: review rounds/ {w=1} w && index(\$0, n \". \") == 1 {print; exit}' $A/implementer.md | grep -q 'run a new pass of .Workflow: automated review.'"
check "first run opens every PR as a draft, and only step 10 marks it ready, after a successful crew hand-over" \
  "awk '/^## Workflow: first run/ {w=1} w && /^7\\. / {o=1} w && /^8\\. / {o=0} o && /gh pr create/ {n++; if (!/gh pr create --draft/) bad=1} END {exit !(n && !bad)}' $A/implementer.md && ! grep 'gh pr ready' $A/implementer.md | grep -v '^5\\. \\*\\*Post your PR' | grep -qv '^    - Once it succeeds, if .pr_mode. is .ready.' && awk '/^10\\. \\*\\*Hand over\\*\\*: .crew hand-over <task>./ {h=NR} h && /^    - Once it succeeds, if .pr_mode. is .ready. and the PR is still a draft.*mark it ready: .gh pr ready <url>.. Only this first hand-over marks the PR ready: later ones.*leave it as it is/ && !r {r=NR} END {exit !(h && r && h < r)}' $A/implementer.md"
check "On GitHub item 5 lets a worker mark its PR ready only after crew hand-over has succeeded" \
  "grep -q '^5\\. \\*\\*Post your PR.s automated-review summary, and mark it ready after its first hand-over\\*\\*: .*.gh pr ready <url>. on your own PR only after .crew hand-over. has succeeded' $A/implementer.md"
check "On GitHub item 7 lets a worker publish its own task's evidence with crew evidence, which its settings allow, and nothing else in that repo" \
  "grep -q '^7\\. \\*\\*Publish evidence files for your own task to the project.s evidence repo\\*\\*: .crew evidence <task> <file>.....*Nothing else in that repo: never clone it or push to it yourself\\.' $A/implementer.md && jq -e >/dev/null '.permissions.allow | index(\"Bash(crew *)\")' $C/worker-settings.json"
check "the implementer's GitHub list has as many items as its heading says" \
  "grep -qx '\\*\\*These seven things, and nothing else:\\*\\*' $A/implementer.md && [[ \$(section '## On GitHub, you may do exactly this' $A/implementer.md | grep -c '^[0-9]\\. \\*\\*') == 7 ]]"
check "the implementer publishes screenshots with crew evidence when the project has an evidence repo, and its evidence keeps the lines it printed" \
  "grep -q 'Screenshots, and other files a reviewer should open, never go on your branch.*When .crew config EVIDENCE_REPO. is set, publish them with .crew evidence <task> <file>.... and put each Markdown line it prints in the evidence it shows, as it is: an image.s line shows it on the PR' $A/implementer.md"
check "the implementer records evidence for each acceptance criterion before it opens the PR, a user check's included" \
  "awk '/^## Workflow: first run/ {w=1} w && /^6\\. \\*\\*Record the evidence, then push\\*\\*/ && !e {e=NR} w && /^7\\. \\*\\*Open the PR\\*\\*/ && !o {o=NR} END {exit !(e && o && e < o)}' $A/implementer.md && grep -q 'Only a user check is left to the user: a criterion recorded with .crew user-check.' $A/implementer.md && grep -qx '## Evidence' $C/../templates/task.md"
check "a worker that can't run a gate's check tries what the project documents, then asks, and nothing lets it decide a check is the user's" \
  "grep -q 'When you can.t, try the ways the project.s AGENTS.md, docs and memory give.*If none works, never record it as not run instead: ask.*.crew hand-over. refuses evidence recorded as not run for any other criterion' $A/implementer.md && grep -q '^- a check a gate asks for that you can.t run, once you.ve tried the ways the project.s AGENTS.md, docs and memory give: write what you tried and what stopped each' $A/implementer.md && ! grep -Eiq 'only (the user|a person|you) can (check|make)|check only (the user|you) can' $A/implementer.md $C/../templates/task.md $C/../templates/pr-body.md"
check "a lead records a user check at intake and the user's later call with crew user-check, and a goal lead leaves an unreachable gate to the user" \
  "grep -q '^- a gate only the user can check: making it a user check (.crew user-check.) takes the user.s agreement' $A/goal-lead.md && grep -q 'A gate only the user can check, such as a live smoke test or a look at production, is a user check: record it with .crew user-check <task> <n>' $A/lead.md && grep -q 'If they do, record it in their words with .crew user-check <task> <n> .<their words>..; never record one on your own call' $A/lead.md && grep -q 'A question about a gate whose check the worker can.t run is always the user.s: leave it for them the same way, and never answer it by making the gate a user check' $A/goal-lead.md"
check "under crew's PR conventions, the implementer fills in the PR body from its template, which opens with the objective, then Risk and How to revert, and has no Changes, and no Evidence, which crew adds" \
  "grep -q '^   - anything but .repo. (.crew. is the default): the PR body is .templates/pr-body.md.*it opens with the objective' $A/implementer.md && [[ \$(sed '/^<!--/,/-->\$/d' $C/../templates/pr-body.md | grep -m1 .) == '<The objective, in a sentence.>' ]] && awk '/^## / {h[++n]=\$0} END {exit !(h[1]==\"## Risk\" && h[2]==\"## How to revert\" && h[3]==\"## Notes for reviewers\" && n==3)}' $C/../templates/pr-body.md && ! grep -q 'Changes.*: short bullets' $A/implementer.md && ! grep -q '^## Changes' $C/../templates/pr-body.md"
check "under the repo's own PR conventions, the implementer writes the title and body the way the repo's PRs are, learnt from the repo, reports its checks there, addresses nothing to the user, and isn't told its evidence is published" \
  "grep -q 'The PR.s title and body follow the project.s PR conventions, which .crew config PR_CONVENTIONS --task <task>. names' $A/implementer.md && grep -q '^   - .repo.: .*write its title and body the way the repo.s own PRs are written. Learn how from the repo itself: its PR template.*its contributing docs, its AGENTS.md, and its recent merged PRs.*Report the checks you ran where those PRs report theirs.*Address nothing to the user: no risk tier, and no look it asks for. The hand-over writes your body to the PR as you recorded it, with only crew.s attribution line added at the top' $A/implementer.md && grep -q '^   Under crew.s PR conventions (.crew config PR_CONVENTIONS --task <task>. says anything but .repo.: .crew. is the default), what you record is published' $A/implementer.md && grep -qx 'PR_CONVENTIONS=\"crew\"' $C/defaults.env"
# Step n of "Workflow: review rounds": its numbered line and any indented lines under it.
review_round_step() { section "## Workflow: review rounds" "$A/implementer.md" | awk -v n="$1. " '/^[0-9]+\. / {on = index($0, n) == 1} on'; }
check "no prompt puts a task in pr-open with crew set: the first run, a review round, a restack and the lead's set-backs all hand over" \
  "! grep -rqiE 'status pr-open|back to .?pr-open' $A/ && grep -q '^10\\. \\*\\*Hand over\\*\\*: .crew hand-over <task>.' $A/implementer.md && review_round_step 10 | grep -q 'Hand over again: .crew hand-over <task>.' && awk '/^## Workflow: restack/ {w=1} w && /^6\\. / {print; exit}' $A/implementer.md | grep -q 'hand over again: .crew hand-over <task>.' && [[ \$(awk '/^## PR feedback/ {w=1; next} w && /^## / {exit} w' $A/lead.md | grep -o 'hand the task back with .crew hand-over <task>.' | wc -l) == 2 ]]"
check "a review round finds the proposals its worker wrote by their source, closes one once the rounds did all its work, or logs on it what's left, in the step before the hand-over" \
  "s=\$(review_round_step 9) && grep -qF \"grep -l '^source: worker:<task>\$' <proposals directory>/*.md\" <<<\"\$s\" && grep -q 'Only an .open. or .deferred. one is yours to close' <<<\"\$s\" && grep -qF 'crew set <proposal-file> task <task>' <<<\"\$s\" && grep -qF 'crew set <proposal-file> status accepted' <<<\"\$s\" && grep -qF 'crew log <proposal-file> \"Done in <task> (#<pr>, <short sha>)\"' <<<\"\$s\" && grep -qF 'crew log <proposal-file> \"Part done in <task> (#<pr>, <short sha>); left: …\"' <<<\"\$s\" && review_round_step 10 | grep -q 'Hand over again: .crew hand-over <task>.'"
check "LEDGER.md lets the worker that wrote a proposal set it accepted, from open or deferred" \
  "grep -q '^| .accepted. | .* | .crew promote., the worker that wrote it once a review round does its work (only from .open. or .deferred.), or the lead via .crew set. |\$' $REPO_DIR/LEDGER.md"
check "every pass of automated review reruns all the evidence after its fixes, before it pushes" \
  "awk '/^## Workflow: automated review/ {w=1} w && /If you committed fixes, rerun the evidence for every criterion/ && !e {e=NR} w && /Then run the checks and push/ && !p {p=NR} END {exit !(e && p && e <= p)}' $A/implementer.md"
check "evidence is recorded through crew, naming the commit it ran on, crew hand-over reads only the records, and, under crew's PR conventions, the worker writes it knowing hand-over publishes it on the PR" \
  "grep -q 'record the command and its output, trimmed to what shows the result: .crew record-evidence <task> <n> --on <sha> --ran \"<what ran and what it showed>\".' $A/implementer.md && grep -q 'Record it with .--not-run. in place of .--ran.' $A/implementer.md && grep -q '.crew hand-over. reads only the records: anything typed under .## Evidence. is for people, and decides nothing' $A/implementer.md && grep -q 'what you record is published: each hand-over writes it into your PR body, as its Evidence list, which the user.s collaborators read as well as the user. So write it as you would on the PR: never mention the ledger, task files, agents or crew' $A/implementer.md"
# --- risk tiers: the lead sets one at intake; a high-risk worker runs a security review
check "the lead sets the risk tier at intake, with the rule for each tier in a line" \
  "grep -q 'Set it with .crew set <task> risk low|medium|high.' $A/lead.md && grep -q '^   - \\*\\*high\\*\\* when the change will touch one of the project.s sensitive paths (.crew config SENSITIVE_PATHS --project <p>.)' $A/lead.md && grep -q '^   - \\*\\*medium\\*\\* when it adds or changes structure' $A/lead.md && grep -q '^   - \\*\\*low\\*\\* when it adds none' $A/lead.md"
check "a high-risk worker runs /security-review in step 5, after the observer, and records it through crew" \
  "awk '/^## Workflow: first run/ {w=1} w && /^5\\. \\*\\*Pre-PR review\\*\\*/ && !p {p=NR} w && /Don.t run the observer a second time/ && !o {o=NR} w && /^   \\*\\*Security review\\*\\*, when the task.s .risk. is .high./ && !r {r=NR} w && /^6\\. / && !e {e=NR} END {exit !(p && o && r && e && p < o && o < r && r < e)}' $A/implementer.md && grep -q 'run ./security-review. and act on its findings.*record it: .crew record-security-review <task> \"<what it found, and what you did about each finding>\".\\. If a hand-over raises the tier' $A/implementer.md"
check "a worker whose evidence or hand-over is refused before crew migrate leaves migrating to the user and stops" \
  "grep -q 'If .crew record-evidence., .crew record-security-review. or .crew hand-over. refuses because the ledger isn.t migrated, naming .crew migrate., don.t run it: migrating is the user.s step after upgrading crew. .crew log. where you stopped, and end your turn' $A/implementer.md"
check "a tier raised after the hand-over sends the worker back for a security review: the lead relays it, and a review round's hand-over needs it" \
  "grep -q 'A .pr-open. row that says .not yet: no security review yet.*crew followup <task> --note.*and hand over again with crew hand-over' $A/lead.md && review_round_step 10 | grep -q 'Hand over again: .crew hand-over <task>. checks the round.s commits as it did the first run.s. When it refuses, do what first-run step 10 says'"
check "the lead hands a task back with crew hand-over, and fixes only the refusals that are its own" \
  "grep -q '^.crew hand-over. is the only way into .pr-open.*Evidence, a security review and an automated review are the worker.s to add.*Acceptance criteria that aren.t .- . items are yours to fix.*When a worker asks you about them in its first run, rewrite them and answer it: it hands over itself' $A/lead.md"
check "a task that turns high risk updates its PR body's Risk section only if the body has one" \
  "grep -q 'record the PR body again with its Risk section updated, if it has one (step 7)' $A/implementer.md && grep -q 'crew followup <task> --note .*record the PR body again with its Risk section updated, if it has one, run a pass' $A/lead.md"
check "under the repo's own PR conventions, published screenshots go in the PR body the worker writes" \
  "grep -q 'Under the repo.s PR conventions, the evidence isn.t on the PR: put each line, or what each file shows, in your PR body too' $A/implementer.md"
check "the PR body's Risk section opens with the tier and its look" \
  "grep -q 'Its Risk section opens with the task.s tier and the look it asks for' $A/implementer.md && [[ \$(awk '/^## Risk\$/ {r=1; next} r && NF {print; exit}' $C/../templates/pr-body.md) == '<Low | Medium | High> risk: <the look>.' ]]"
# --- spikes: a throwaway try that ends in a report, not a PR
spike_workflow() { awk '/^## Workflow: spike/ {on=1; next} on && /^## / {exit} on' "$A/implementer.md"; }
check "a spike leaves first run after step 3 for Workflow: spike" \
  "awk '/^## Workflow: first run/ {w=1} w && /^3\\. / && !t {t=NR} w && /If your task is a spike .*follow .Workflow: spike. from here instead of the steps below/ && !s {s=NR} w && /^4\\. / && !f {f=NR} END {exit !(t && s && f && t < s && s < f)}' $A/implementer.md"
check "Workflow: spike commits locally and never pushes, writes a report with no Answer: line, records its conclusion with crew conclude, and hands over" \
  "spike_workflow | grep -q 'only locally: never push' && spike_workflow | grep -q 'a .## Report. section in your task file' && ! spike_workflow | grep -q 'Answer:' && spike_workflow | grep -q '^3\\. \\*\\*Record your conclusion\\*\\*.*.crew conclude <task> \"<the conclusion, in a line>\".' && spike_workflow | grep -q '^4\\. \\*\\*Hand over\\*\\*, last: .crew hand-over <task>.' && ! spike_workflow | grep -q '^5\\. '"
check "Workflow: spike opens no PR and runs no observer, automated review or evidence" \
  "! spike_workflow | grep -qE 'gh pr create|git push -u|casual-observer|/pr-review|crew review-summary' && spike_workflow | grep -q 'Tests, the observer, a PR, automated review and .## Evidence. are for builds, so skip them'"
check "the lead lists what's still to learn and opens a spike for each approach, then puts the spikes' conclusions side by side" \
  "awk '/^3\\. \\*\\*Investigate\\*\\*/ && !i {i=NR} /^4\\. \\*\\*Find out what.s still to learn\\.\\*\\*/ && !l {l=NR} /^5\\. \\*\\*Set the objective\\*\\*/ && !p {p=NR} END {exit !(i && l && p && i < l && l < p)}' $A/lead.md && grep -q 'crew new \"<what it tries>\" --kind spike --informs <draft> --answers <item>' $A/lead.md && grep -q 'crew to-learn <draft> \"<question>\"' $A/lead.md && grep -q 'settle the item with their conclusions side by side, .crew learned <draft> <item>' $A/lead.md && grep -q 'It needs the user.s go-ahead like any task, but no brief review' $A/lead.md"
check "the goal lead opens and readies spikes without parking, and hears when one reports" \
  "grep -q '^- \\*\\*Spikes\\*\\* (step 4) are yours to open and mark ready without parking' $A/goal-lead.md && grep -q '^- \\*\\*A spike reported\\*\\*' $A/goal-lead.md && grep -q '^- \\*\\*Run the brief review\\*\\* (step 8)' $A/goal-lead.md && grep -q '^8\\. \\*\\*Finish the brief\\*\\*.*start a brief review' $A/lead.md"
check "leads start a brief review with the task file's path alone, which crew costs reads to charge the review to its task" \
  "grep -q 'Spawn the .brief-reviewer. subagent with the task file.s path and nothing else' $A/lead.md && grep -q 'spawning .brief-reviewer. with the task file.s path and nothing else' $A/goal-lead.md && grep -qF '/projects/([^/\\s]+)/tasks/([^/\\s]+)\\.md' <<<\"\$SRC\""
check "crew tells the goal lead a spike reported in the words its workflow names" \
  "grep -qF '\"%s reported: %s\", t.ID(), conclusion' <<<\"\$SRC\""
# --- fixes: a defect live in production, proved by a failing test and traced to its cause
check "a fix's worker commits a failing test that reproduces the defect before the fix, in step 4, and its evidence shows both runs" \
  "awk '/^## Workflow: first run/ {w=1} w && /^4\\. / && !f {f=NR} w && /^   If your task is a fix .*prove the defect before you fix it/ && !x {x=NR} w && /^5\\. / && !p {p=NR} END {exit !(f && x && p && f < x && x < p)}' $A/implementer.md && grep -q 'Commit a test that reproduces the defect and fails on the code as it is, before the fix commit' $A/implementer.md && grep -q 'shows both runs: the test failing before the fix, and passing after' $A/implementer.md"
check "a fix's failing test takes the place of pinning the defective behaviour, and pins of what must stay may come first" \
  "grep -q 'If you also pin behaviour that must stay the same, those passing tests may come first: the failing test takes the place of pinning the defective behaviour, and it still comes before the fix commit' $A/implementer.md"
# The checks a fix's missed_by can name, as lead.md lists them: "`brief-review`, `tests`, … or `user-review`".
missed_by() { sed -n 's/^var missedBy = \[\]string{\(.*\)}$/\1/p' <<<"$SRC" | sed -e 's/"\([a-z-]*\)"/`\1`/g' -e 's/, \([^,]*\)$/ or \1/'; }
check "the lead makes a fix only of a defect live in production, and anything else a refine or a build" \
  "grep -q 'A \\*\\*fix\\*\\* (.--kind fix.) is only for a defect live in production: released or deployed, and affecting users now' $A/lead.md && grep -q 'A defect in unreleased work, a bug found in review, or polish is a \\*\\*refine\\*\\*' $A/lead.md"
check "the lead traces a fix to the task that introduced it and names the check that missed it, from crew's list" \
  "grep -q 'Set .fixes. to the merged task whose change introduced it: find the commit with .git log -S' $A/lead.md && grep -q 'set .unknown. and say why under Context' $A/lead.md && [[ -n \$(missed_by) ]] && grep -qF \"Set \\\`missed_by\\\` to the check that should have caught it, from why it didn't: \$(missed_by).\" $A/lead.md"
# --- stacks: crew restack's note and the dispatch prompt point at sections the implementer must have
check "implementer may change its PR's base only when a restack, crew check-base or crew hand-over says so" \
  "grep -q 'its base branch when a restack, .crew check-base. or .crew hand-over. tells you to' $A/implementer.md"
check "implementer has the sections crew's stack prompts name" \
  "grep -q '^## Workflow: restack' $A/implementer.md && grep -q '^## Stacked tasks' $A/implementer.md && grep -q 'follow your restack workflow' <<<\"\$SRC\" && grep -q 'Stacked tasks.. in your instructions' <<<\"\$SRC\""
check "before its first hand-over, a stacked worker runs the rebase crew hand-over gives it and goes back to its first run" \
  "section '## Stacked tasks' $A/implementer.md | grep -q 'Before your first hand-over, .crew check-base. gives them when you check your base (first-run step 4), and .crew hand-over. does too' && awk '/^## Workflow: restack/ {w=1} w && /^6\\. / {print; exit}' $A/implementer.md | grep -q 'Before your first hand-over, go back to your first run here' && ! grep -qiE 'restack comes only after a hand-over|once (its|the) PR is open' $A/implementer.md $A/lead.md && grep -qF 'your branch has to move before its first hand-over (%s): %s' <<<\"\$SRC\""
check "a first run checks its base with crew check-base before the exhale, the pre-PR review, the evidence and each automated review" \
  "grep -q '^   Once they pass, \\*\\*check your base\\*\\*: .crew check-base <task>.*check before the exhale, before the pre-PR review (step 5), before you record the evidence (step 6), and before each automated review' $A/implementer.md && grep -q '^5\\. \\*\\*Pre-PR review\\*\\* (if .crew config PRE_PR_REVIEW --task <task>. says .yes.): check your base (step 4), then spawn' $A/implementer.md && grep -q '^6\\. \\*\\*Record the evidence, then push\\*\\* anything not pushed yet. Check your base (step 4) first.' $A/implementer.md && grep -q '^   Before your first hand-over, check your base before each review (first-run step 4)' $A/implementer.md && grep -qF 'addCommand(\"check-base\",' <<<\"\$SRC\" && grep -qF 'nothing to move: carry on' <<<\"\$SRC\""
check "a restack session's prompt opens the way the implementer's exception for it to reading the whole task file names it" \
  "grep -qF '\"You are restacking task %s in project %s: ' <<<\"\$SRC\" && grep -q 'A restack session, whose first message starts \"You are restacking task\", goes straight to \"Workflow: restack\"' $A/implementer.md"
check "a fresh worker's prompt for review rounds opens the way the implementer's exception for it to reading the whole task file names it" \
  "grep -qF '\"You are picking up review rounds on task %s in project %s, ' <<<\"\$SRC\" && grep -q 'A session picking up review rounds, whose first message starts \"You are picking up review rounds\", goes straight to \"Workflow: review rounds\"' $A/implementer.md"
check "a fresh worker's prompt for review rounds and the implementer's exception for it both have it read the brief's bounds" \
  "grep -qF 'Goal, Acceptance criteria, Out of scope and Decisions: you judge the rounds against them' <<<\"\$SRC\" && grep -qF 'and the Goal, Acceptance criteria, Out of scope and Decisions it judges them against' $A/implementer.md"
check "implementer records the new base only after pushing the restack" \
  "awk '/^## Workflow: restack/ {w=1} w && /crew force-push/ && !p {p=NR} w && /crew set <task> base/ && !b {b=NR} END {exit !(p && b && p < b)}' $A/implementer.md"
check "a restack note's retarget comes after the push, as the implementer runs it" \
  "grep -qF 'not your base: after pushing, run \`gh pr edit --base %s\`.' <<<\"\$SRC\" && grep -q 'If the note asks you to retarget your PR (.gh pr edit --base.) or to record a new base (.crew set <task> base.), run what it gives, only after the push' $A/implementer.md"
check "lead restacks with crew restack and never edits base or depends_on to force a dispatch" \
  "grep -q 'run .crew restack <task>.' $A/lead.md && grep -q 'Never clear .depends_on. or edit .base. to get a dispatch through' $A/lead.md"
# --- conversations are disposable: intake is written to the ledger as it happens, and agents trust it over a summary
check "lead opens the draft task before investigating" \
  "awk '/crew new \"<title>\" --branch/ && !d {d=NR} /^[0-9]+\\. \\*\\*Investigate\\*\\*/ {i=NR} END {exit !(d && i && d < i)}' $A/lead.md"
for f in lead implementer; do
  check "$f rereads the task file after a compaction" "grep -q 'compacted' $A/$f.md && grep -qi 'reread' $A/$f.md"
done
check "a question is opened with crew ask and settled with crew answer, never written or ticked in the task file" \
  "grep -q 'Ask it with .crew ask <task> \"<question>\".' $A/implementer.md && grep -q 'Never write or tick a question in the task file yourself' $A/implementer.md &&
   grep -q 'settle the question with .crew answer <task> <id> ' $A/implementer.md && grep -q 'settle the question with .crew answer <task> <id> ' $A/lead.md &&
   grep -q 'Never write or tick an item under Still to learn or Open questions by hand' $A/lead.md && ! grep -q 'unchecked item (.- \[ \]\|tick the question\|tick the item' $A/*.md"
check "collaborators' comments wait for the user: the lead asks, and workers leave them alone unless told" \
  "grep -q 'never acted on without the user' $A/lead.md && grep -q 'quote a collaborator.s PR comment are for the user' $A/implementer.md"
check "the lead runs crew tick for status, and has no prompt of its own at a session's start" \
  "grep -q 'run .crew tick. and then .crew status.' $A/lead.md && ! grep -q '^initialPrompt:' $A/lead.md"
check "the lead learns of a new crew from the note crew's SessionStart hook prints" \
  "grep -q 'that no project is registered' $A/lead.md && grep -qF 'no project is registered, so this is a new crew' <<<\"\$SRC\""
check "the lead knows other lead sessions may run beside it, rereads a task file before acting on it, and doesn't pick up drafts on its own" \
  "grep -q 'several lead sessions at once' $A/lead.md && grep -q 'Reread a task file right before you change it or act on it' $A/lead.md && grep -q 'pick up a draft on your own' $A/lead.md && ! grep -q 'single point of contact' $A/lead.md"
check "the tick service stops only crew when a run ends, so the workers it resumed keep running" \
  "grep -qx 'KillMode=process' $REPO_DIR/systemd/crew-tick.service"
check "crew followup's prompt, not the worker, decides whether a review round gets replies" \
  "grep -q 'Your prompt says whether to reply' $A/implementer.md && ! grep -q REPLY_TO_THREADS $A/implementer.md && grep -q 'Reply to each GitHub comment in those rounds with' <<<\"\$SRC\""
check "the implementer takes the user's taste from their CLAUDE.md, not a copy of its own" \
  "grep -q '~/.claude/CLAUDE.md. with their taste' $A/implementer.md && ! grep -q '^## Engineering standards' $A/implementer.md"
check "the implementer follows crew's process where the user's file gives an order against it" \
  "grep -q 'Where a file of the user.s own.*follow this prompt' $A/implementer.md"
check "the implementer checks a PR body's claims before it records it" \
  "grep -q 'check every factual claim in it.*against the code or the data.*Then record it with .crew pr-body' $A/implementer.md"
check "brief-reviewer reads the code at the task's base in the project's repo, found with crew config, through git -C" \
  "grep -q 'as it is on .origin/<base>.' $A/brief-reviewer.md && grep -q 'crew config REPO --project <project>' $A/brief-reviewer.md && grep -q 'git -C <repo> show origin/<base>:<path>' $A/brief-reviewer.md && grep -q 'git -C <repo> grep' $A/brief-reviewer.md && grep -q 'git -C <repo> fetch' $A/brief-reviewer.md && jq -e >/dev/null '.permissions.allow | index(\"Bash(crew *)\")' $LS"
check "brief-reviewer reads the project's AGENTS.md at the task's base, since it doesn't load" "grep -q 'Start with the project.s AGENTS.md or CLAUDE.md at that ref' $A/brief-reviewer.md"
check "the lead reads code in its crew checkout, after the project's AGENTS.md, which doesn't load for it" \
  "grep -q 'Run .crew checkout <p>. and read the project.s AGENTS.md' $A/lead.md && grep -q 'not for you: read it in your checkout' $A/lead.md"
check "the lead names the project in every crew new, and asks when more than one fits" "grep -q 'Name the project in every .crew new.' $A/lead.md && grep -q 'more than one fits, ask' $A/lead.md"
check "the lead's hard rules keep it off its reading copy too" "grep -q 'That covers the user.s checkout, which is theirs, and your reading copy' $A/lead.md"
check "goal leads read code in their working directory, a checkout, not through crew checkout" "grep -q 'Read code in your working directory.' $A/goal-lead.md"
check "lead relays answers to a finished worker with crew followup, not SendMessage" \
  "grep -q 'Only if .crew followup. refuses' $A/lead.md"
check "the lead sends a worker back after hand-over with crew send-back, which records a round, and keeps crew followup for the rest" \
  "grep -q '^\\*\\*Sending a worker back through you.\\*\\*.*Pass each on with .crew send-back <task> \"<their words>\".*don.t also record a send-back with .crew decide.*Everything else you resume a worker with stays a .crew followup <task> --note' $A/lead.md && grep -q 'run .crew send-back <task> \"<their point>\". in place of .crew tick.' $A/lead.md && grep -q '^- the worker acts on it: run .crew send-back <task> \"<what to do>\".;' $A/lead.md"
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
check "findings a worker declines in its pre-PR review reach the user with its reasons" \
  "grep -q 'list it under \"Findings declined\" in a \"Pre-PR review\" entry in the Log, with your reason from the code' $A/implementer.md && grep -q 'pass on the \"Findings declined\" from its task.s Log.*each with the worker.s reason' $A/lead.md"
check "what automated review left for the user reaches the user" \
  "grep -q '.left for the user.' $A/implementer.md && grep -q 'each finding there whose outcome says .left for the user. and that has no .the user decided. line under it' $A/lead.md"
check "a finding the user decides is recorded through crew, by the worker the lead sends it to, which hands over again; no agent writes the decision into the text" \
  "grep -q 'crew user-decided <task> <N>.<k> \"<their decision>\"' $A/implementer.md && grep -q 'Once it.s recorded, hand over again, even when nothing in the code changed' $A/implementer.md && grep -q 'finding of automated review that you didn.t fix is recorded on it too' $A/implementer.md && grep -q '^When the user decides a finding the worker didn.t fix.*send the worker back with it.*crew send-back <task> .The user decided automated review <N>.s finding <k> (<its title>): <their decision>. Act on it, record it on the finding, and hand over again' $A/lead.md && grep -q 'crew user-decided TASK N.K' $REPO_DIR/LEDGER.md && ! grep -rqi 'decided by the user' $A $REPO_DIR/.claude/skills $REPO_DIR/templates $REPO_DIR/LEDGER.md"
check "workers own the design within the brief's bounds, and judge every finding on its merits, never on what the brief chose" \
  "grep -q '^- Stay in scope: meet the brief.s objective without crossing a bound. The bounds are the brief.s gates (its Acceptance criteria) and its Out of scope, and the project.s rules: AGENTS.md and the user.s CLAUDE.md\\. How to meet the objective is yours to design' $A/implementer.md && grep -q '^- Judge every review finding on its merits, one about the design too.*That the brief or your first plan chose otherwise is never a reason' $A/implementer.md && grep -q '^   - If it.s right but its fix would cross a bound, don.t change the code: ask' $A/implementer.md && grep -q '.left for the user: its fix would cross <the bound>.' $A/implementer.md && grep -q '.left for the user: its fix would cross <the bound>.' $REPO_DIR/LEDGER.md && ! grep -rqi 'brief settled\|settled by the brief\|plan no longer fits' $A $REPO_DIR/templates $REPO_DIR/LEDGER.md $REPO_DIR/SETUP.md $REPO_DIR/ARCHITECTURE.md"
check "a brief's gates never ask for a new test, and the worker takes its tests from the testing rules, not the gates" \
  "grep -q 'It never asks for a new test: no kind of test' $A/lead.md && grep -q 'A check that asks for a new test .*is a Raise' $A/brief-reviewer.md && grep -q 'Your acceptance criteria say what to prove, not which tests to keep' $A/implementer.md && grep -q 'with tests for the behaviour you add or change, written to the rules above' $A/implementer.md && grep -q 'needn.t be a test the suite keeps' $A/implementer.md && ! grep -rqi 'check in the project.s tests\|tests and docs the gates call for\|tests that cover the behaviour in the acceptance criteria' $A"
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
check "the implementer's test rule and the rubric's \"Judging tests\" both defer to the project's own testing guide" \
  "grep -q \"Where the project's own testing guide or AGENTS.md says more or says otherwise, it wins\" $A/implementer.md && grep -qx '## Judging tests' $SK/rubric.md && grep -q 'The project.s own testing guide and its .AGENTS.md. (or .CLAUDE.md.) win wherever' $SK/rubric.md && grep -q 'a test they ask for is never a finding against this rule' $SK/rubric.md"
check "the implementer's test rule keeps its points: one owner, narrowest layer, only what a layer adds, no framework tests, production path, doubles, incidental copy" \
  "grep -q 'one primary behaviour owner and one clear reason to fail' $A/implementer.md && grep -q 'narrowest layer that exercises the component' $A/implementer.md && grep -q 'never a stub of the behaviour under regression' $A/implementer.md && grep -q 'not its internal call sequence' $A/implementer.md && grep -q 'incidental exact copy' $A/implementer.md && grep -q 'higher layer checks only what its own component adds' $A/implementer.md && grep -q 'Test a component.s rules in its own tests' $A/implementer.md && grep -q 'Don.t test a framework.s or library.s own behaviour' $A/implementer.md"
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
check "the implementer runs pr-review after opening its PR when AUTO_REVIEWS is above 0, and stops at that many reviews" \
  "grep -q 'crew config AUTO_REVIEWS --task <task>. is above 0' $A/implementer.md && grep -q 'Run the .pr-review. skill' $A/implementer.md && grep -q 'this pass has run fewer reviews than .AUTO_REVIEWS.' $A/implementer.md && grep -qx 'AUTO_REVIEWS=3' $C/defaults.env"
check "the implementer pushes its fixes after every review, the last one included, before it posts the summary" \
  "awk '/^## Workflow: automated review/ {w=1} w && /Then run the checks and push/ && !p {p=NR} w && /post it with .crew review-summary/ && !s {s=NR} END {exit !(p && s && p < s)}' $A/implementer.md && ! grep -q 'run the checks, push, and go back' $A/implementer.md"
check "a pass is counted from the last Summary posted or Pass ended, one the user asked for runs at least one review, and only a draft is marked ready" \
  "grep -q 'A pass is the reviews recorded after the last .Summary posted. or .Pass ended. line' $A/implementer.md && grep -q 'A pass the user asked for runs at least one, even when .AUTO_REVIEWS. is 0' $A/implementer.md && grep -q 'and the PR is still a draft' $A/implementer.md"
check "a requested pass runs after the round's other comments are pushed, and the request gets no crew reply unless the project posts no summary, when the report answers it" \
  "grep -q 'Automated review requested (%s)' <<<\"\$SRC\" && awk '/^## Workflow: review rounds/ {w=1} w && /^6\\. Run checks, commit/ && !p {p=NR} w && /run a new pass of .Workflow: automated review./ && !r {r=NR} END {exit !(p && r && p < r)}' $A/implementer.md && grep -q 'Don.t .crew reply. to the comment that asked for it' $A/implementer.md && grep -q 'When the project posts no summary (.crew config REVIEW_SUMMARY --task <task>. says .no.), your report answers it (step 11), and if your prompt says to reply, so does a .crew reply. to that comment' $A/implementer.md"
check "a review is clean only when nothing was fixed for it: the fixes need a review of their own" \
  "grep -q 'clean.. when you fixed nothing at must fix or should fix for it' $A/implementer.md && ! grep -q 'left nothing at must fix or should fix to change' $A/implementer.md"
check "a small fix is made in the PR wherever the code is; a large one is left for the user when it's a fix later in the PR's own lines, and proposed when the change didn't cause it" \
  "grep -q 'A fix is \*\*small\*\* when it keeps the PR within .MAX_PR_LINES.*changes no sensitive file the PR doesn.t already change.*crosses no bound' $A/implementer.md && grep -q 'proposal <its file name>: its fix would <' $A/implementer.md && grep -q '^     - A small fix: fix it in the PR' $A/implementer.md && grep -q '^     - A large one, in lines this PR changed: .*left for the user: <the fix.s cost' $A/implementer.md && grep -q '^     - A large one, outside them: propose it' $A/implementer.md && grep -q '^   - \*\*nitpick\*\*: fix it when its fix is small, or when it.s in lines this PR changed and crosses no bound' $A/implementer.md && grep -q 'A .pre-existing: fix later. follows the pre-existing bullet instead' $A/implementer.md && grep -q 'The exception is a finding of automated review: when its fix is small it.s fixed in the PR' $A/implementer.md && grep -q 'outcome is .proposal …. was left for later, and its line says why its fix is large' $C/../templates/review-comment.md"
check "fix-later and nitpick fixes don't make a review unclean, and the summary says they weren't reviewed again, ahead of a plain clean ending" \
  "grep -q 'Fix-later and nitpick fixes don.t count: they.re improvements, not defects' $A/implementer.md && grep -q 'improvements made after it haven.t been reviewed again' $C/../templates/review-comment.md && awk '/^     - clean, with fix-later or nitpick fixes committed for it:/ && !f {f=NR} /^     - clean: / && !c {c=NR} END {exit !(f && c && f < c)}' $C/../templates/review-comment.md"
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
check "a pr-review run that records nothing isn't counted, and a second such stop blocks the worker" \
  "grep -q 'If the skill stops without recording a review, that isn.t a review and doesn.t count' $A/implementer.md && grep -q 'If it stops a second time for the same reason, you.re blocked' $A/implementer.md"
check "a worker resumed after the last outcome runs the checks and pushes before it goes on" \
  "grep -q 'no .Summary posted. or .Pass ended. needs the end of step 2 (run the checks and push), then step 3' $A/implementer.md"
check "a review whose reviewer failed is marked in the record, and the summary has a truthful line for it" \
  "grep -q 'Reviewers: Claude reviewer and Codex (failed: <what happened>)' $SK/SKILL.md && grep -q 'None could finish, so this PR hasn.t had an automated review' $C/../templates/review-comment.md && ! grep -q 'None found anything to fix' $C/../templates/review-comment.md"
check "the implementer fills the summary from the template the home ships and marks the record once it's posted, and with REVIEW_SUMMARY no posts nothing and marks the pass ended" \
  "[[ -f $C/../templates/review-comment.md ]] && grep -q 'If .crew config REVIEW_SUMMARY --task <task>. says .no., the project wants no summary on its PRs: post nothing, and add a last line, .Pass ended., under the newest review. Otherwise (.yes. is the default), fill in .templates/review-comment.md.' $A/implementer.md && grep -q 'add a last line, .Summary posted., under the newest review\.' $A/implementer.md && grep -qx 'REVIEW_SUMMARY=\"yes\"' $C/defaults.env"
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
  "grep -q 'Skip this step unless both reviewers reported' $SK/SKILL.md && grep -q 'crew config AUTO_REVIEW_REBUTTALS --project' $SK/SKILL.md && grep -qx 'AUTO_REVIEW_REBUTTALS=2' $C/defaults.env && grep -qx 'CODEX_REVIEW=\"no\"' $C/defaults.env && grep -q 'Both reviewers start fresh in every round, never resumed' $SK/SKILL.md && grep -q 'You always start a round fresh' $A/reviewer.md"
check "reviewer.md answers a rebuttal round in the shape the skill asks for" \
  "grep -qx '## Rebuttal rounds' $A/reviewer.md && grep -q 'A prompt that starts .Rebuttal round. is a different job' $A/reviewer.md && grep -q '^  > Rebuttal round <n> on' $SK/SKILL.md && grep -q 'confirm | refute | withdraw | reseverity' $A/reviewer.md"
check "the implementer acts on withdrawn and split findings, and a review where only Codex failed can be clean" \
  "grep -q '^   - \*\*withdrawn\*\*:.*.withdrawn in round <n>.' $A/implementer.md && grep -q '^   - \*\*split\*\*:.*.not a defect: <the evidence>.' $A/implementer.md && grep -q 'One where only Codex failed can be' $A/implementer.md && grep -q 'split: held at <severity>, <reviewer> refutes' $SK/SKILL.md"
check "the rubric asks for each finding's class and every instance of it, and its report shows both" \
  "grep -q 'Name the class of defect in a phrase' $SK/rubric.md && grep -q 'of that class in the change, not only the first one you met' $SK/rubric.md && grep -q '^   Class: <the class of defect>. Instances: ' $SK/rubric.md"
check "the rubric tags a finding pre-existing by its failure at the fork point, not by unchanged lines, and the tag is never a fifth severity" \
  "grep -q 'If the failure already happens at the fork point' $SK/rubric.md && grep -q 'Unchanged lines aren.t enough' $SK/rubric.md && grep -qF '[must fix | should fix | fix later | nitpick] [pre-existing] <title>' $SK/rubric.md && [[ \$(grep -cE '^- .(must fix|should fix|fix later|nitpick).: ' $SK/rubric.md) == 4 ]] && ! grep -qE '^- .pre-existing.: ' $SK/rubric.md"
check "only reviewers tag a finding pre-existing, all that hold it: pr-review checks the tag at the fork point and settles it on the Agreed severity line" \
  "grep -qF 'git show <fork sha>:<path>' $SK/SKILL.md && grep -q 'Never add the tag to a finding no reviewer tagged' $SK/SKILL.md && grep -q 'and every reviewer that holds the finding gave it the tag, in its report or a' $SK/SKILL.md && grep -q 'but the reviewers that hold it still disagree about the tag after the rounds: it.s' $SK/SKILL.md && grep -q '^- Agreed severity: .*| pre-existing: <severity> |' $SK/SKILL.md"
check "a rebuttal round can contest a pre-existing tag: a tag one holder gave is open to the other, and both reviewers can take or drop it" \
  "grep -q 'tag that one reviewer holding the finding gave and another didn.t is open to the one that didn.t' $SK/SKILL.md && grep -q 'keeps the finding.s .pre-existing. tag as it stands' $SK/SKILL.md && grep -q 'add .pre-existing. to give it the tag, or .not pre-existing. to drop it' $SK/SKILL.md && grep -q 'A confirm or a reseverity keeps the finding.s .pre-existing. tag as it stands' $A/reviewer.md && grep -qF '[, pre-existing | , not pre-existing] — <the evidence>' $A/reviewer.md"
check "the implementer fixes every instance of a finding's class that the change brings in, and old ones too when that's small, rather than skipping them" \
  "grep -q 'fix every instance of the finding.s class that fails because of this change' $A/implementer.md && grep -q 'fixed in <short sha> (<n> instances)' $A/implementer.md && ! grep -q 'Leave alone an instance' $A/implementer.md && grep -q 'already failed the same way at the fork point.*handle it as the pre-existing bullet says' $A/implementer.md && grep -q 'report them as two findings, and tag only the old one' $SK/rubric.md"
check "the implementer fixes a pre-existing finding when its fix is small, and proposes it when large" \
  "grep -q '^   - \*\*pre-existing\*\* (.pre-existing: <severity>.):.*fix it in the PR when its fix is small.*Propose it when its fix is large' $A/implementer.md"
check "a repeat reuses its earlier finding's proposal instead of writing another" \
  "grep -q 'for a repeat whose earlier finding.s outcome already names one, use that one' $A/implementer.md"
check "only a code change closes a must fix: one that only a deploy step or the docs could close is left for the user with its cost" \
  "grep -q 'Only a code change that removes the failure fixes a must fix' $A/implementer.md && grep -q 'left for the user: <the cost: what fails, for whom, and for how long>' $A/implementer.md"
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
check "the implementer leaves a flipped finding, and a repeat of one already left for the user, with the user until the user decides it" \
  "grep -q '^   - \*\*flipped\*\*:.*don.t change the code: .left for the user: verdict changed since review <N>.' $A/implementer.md && grep -q 'Two kinds of repeat go back to the user, unless the user has since decided the earlier finding' $A/implementer.md && grep -q 'It stays with the user, so don.t change the code: .left for the user: still open from review <N>.' $A/implementer.md && grep -q 'Unless the user has since decided it (above), the reviews disagree' $A/implementer.md && grep -q 'user.s decisions or review comments in the briefing ask for it' $SK/rubric.md"
check "the summary says what each review read, and never that every review reads the whole PR" \
  "! grep -q 'Each review reads the whole PR' $C/../templates/review-comment.md && grep -q 'Each read only the commits since the last finished review' $C/../templates/review-comment.md && ! grep -rq 'since the review before' $C/../templates $A $SK $REPO_DIR/SETUP.md && grep -q '<What they read, from the list above.>' $C/../templates/review-comment.md && grep -q 'reviews disagreed about it' $C/../templates/review-comment.md && grep -q 'Each finding is listed by its outcome. One whose outcome is .withdrawn in round <n>.' $C/../templates/review-comment.md && ! grep -q 'each of the whole PR' $REPO_DIR/SETUP.md"
check "a worker checks its branch's size against MAX_PR_LINES in first-run step 4, before the observer and any PR" \
  "grep -qx 'MAX_PR_LINES=1000' $C/defaults.env && awk '/^## / {w = /^## Workflow: first run/} w && /^4\\. / {f=1} w && /^5\\. / {f=0} f && /crew config MAX_PR_LINES --project <project>/ && /follow .Workflow: split proposal./ {ok=1} END {exit !ok}' $A/implementer.md"
check "a worker that changes existing code its tests don't cover, refactors included, first commits tests that pin it, before it implements, and logs the pin or why it skipped it" \
  "awk '/^## / {w = /^## Workflow: first run/} w && /^4\\. / {f=1} w && /^5\\. / {f=0} f && /first commit adds tests that pass on the code as it is/ && !p {p=NR} f && /implement in logical commits/ && !i {i=NR} END {exit !(p && i && p < i)}' $A/implementer.md && grep -q 'When your plan changes existing code, a refactor included, and the existing tests don.t already cover what it touches' $A/implementer.md && grep -q 'crew log <task> \"Pinned in <short sha>: <what it pins>\"' $A/implementer.md && grep -q 'crew log <task> \"No pin: <why>\"' $A/implementer.md"
check "a worker simplifies its diff with /simplify in first-run step 4, once the checks pass and before the size check and the observer, runs its review agents on Sonnet, and commits and logs the folds on their own" \
  "awk '/^## / {w = /^## Workflow: first run/} w && /^4\\. / {f=1} w && /^5\\. / {f=0} f && /Everything must pass/ && !c {c=NR} f && /Run .\\/simplify. with your branch.s changes as its target/ && !s {s=NR} f && /crew config MAX_PR_LINES/ && !m {m=NR} END {exit !(c && s && m && c < s && s < m)}' $A/implementer.md && grep -q '/simplify the changes in <fork>..HEAD., where .<fork>. is .git merge-base origin/<base> HEAD.' $A/implementer.md && grep -q 'touches lines your branch didn.t change, or crosses a bound' $A/implementer.md && grep -q 'commit what.s left on its own' $A/implementer.md && grep -q 'start each one with .model: .sonnet.' $A/implementer.md && grep -q 'crew log <task> \"Exhale: <raised> raised, <taken> taken. <what you kept, and what you reverted>\"' $A/implementer.md"
check "a worker runs /simplify and the casual observer only when crew config says PRE_PR_REVIEW is yes (a high-risk task's always is), while the size check and the security review run either way" \
  "grep -q '^   Then, if .crew config PRE_PR_REVIEW --task <task>. says .yes., exhale: ' $A/implementer.md && grep -q '^5\\. \\*\\*Pre-PR review\\*\\* (if .crew config PRE_PR_REVIEW --task <task>. says .yes.)' $A/implementer.md && grep -q '^   Then check the branch.s size: ' $A/implementer.md && grep -q 'Security review\\*\\*, when the task.s .risk. is .high., whatever .pre_pr_review. says' $A/implementer.md"
check "the lead turns pre_pr_review off by the automated-review rule, never for a high-risk task, and names it in its intake summary" \
  "grep -q 'Its pre-PR passes\\.\\*\\* Turn off the worker.s .\\/simplify. and casual observer (.crew set <task> pre_pr_review no.) in the same case as automated review' $A/lead.md && grep -A1 'Its pre-PR passes' $A/lead.md | grep -q 'Never turn it off for a high-risk task' && grep -q 'whether its automated review and its pre-PR passes are off' $A/lead.md"
check "the split question lives once, in Workflow: split proposal, with its three answers, and each piece names what it carries over" \
  "grep -qx '## Workflow: split proposal' $A/implementer.md && [[ \$(grep -c 'split as proposed' $A/implementer.md) == 1 ]] && awk '/^## Workflow: split proposal/ {w=1; next} /^## / {w=0} w && /^   - \\*\\*(split as proposed|review it anyway|take it as it is)\\*\\*: / {n++} END {exit n != 3}' $A/implementer.md && grep -q 'the commits (short SHAs) and paths it carries over from this branch' $A/implementer.md"
check "every pass of automated review ends: past AUTO_REVIEWS, only an answer to the worker's question runs another review" \
  "S=\$(section '## Workflow: automated review' $A/implementer.md) && grep -q 'It ends with a question, never with another review on your own' <<<\"\$S\" && [[ \$(grep -c 'go back to step 1\|run another pass' <<<\"\$S\") == 2 ]] && grep -q 'this pass has run fewer reviews than .AUTO_REVIEWS., go back to step 1' <<<\"\$S\" && grep -q '^   - \\*\\*review it anyway\\*\\*: run another pass' <<<\"\$S\""
check "a worker whose split was taken leaves the task waiting on the lead, so crew tick doesn't nudge it" \
  "grep -q '^   - \\*\\*split as proposed\\*\\*: .*ask .crew ask <task> \"Split as proposed: open the pieces as tasks and abandon this one.\"., set the status to .needs-input., and end your turn' $A/implementer.md"
check "a pass that didn't converge offers a split only on a branch past MAX_PR_LINES or holding two concerns, and otherwise asks review it anyway, take it as it is or take the way out; a split proposal ends the pass without marking the PR ready" \
  "S=\$(section '## Workflow: automated review' $A/implementer.md) && grep -q 'If the branch has something to split, because it.s past .MAX_PR_LINES. (measured as in first-run step 4; 0 sets no limit) or holds two concerns that would be reviewed for different things, follow .Workflow: split proposal. instead of step 4' <<<\"\$S\" && [[ \$(grep -c '^   - \\*\\*\\(review it anyway\\|take it as it is\\)\\*\\*: ' <<<\"\$S\") == 2 ]] && grep -q '^   - \\*\\*take the way out\\*\\*, ' <<<\"\$S\" && section '## Workflow: split proposal' $A/implementer.md | grep 'At the end of a pass, end it' | grep -q 'Don.t mark the PR ready'"
check "a goal lead puts its diagnosis of a pass that didn't converge on a Diagnosis: Log line, which the lead passes on with the PR" \
  "grep -q 'crew log <task> \"Diagnosis: ' $A/goal-lead.md && grep -q 'Pass on any .Diagnosis:. line in its Log too' $A/lead.md"
check "a goal lead tells a worker to take the way out only on a question that isn't a split, which has no such answer" \
  "grep -q 'When it isn.t a split question, you may also answer by telling the worker to take the way out' $A/goal-lead.md"
check "the summary ends an unconverged pass with the proposed pieces when it proposes a split, otherwise with the unreviewed fixes, never with the limit running out" \
  "! grep -q 'The limit ran out' $C/../templates/review-comment.md && grep -q 'Review didn.t settle' $C/../templates/review-comment.md && grep -q 'pass proposes a split, add \"Proposed instead:\"' $C/../templates/review-comment.md && grep -q '\"The latest fixes haven.t been reviewed again.\"' $C/../templates/review-comment.md && grep -q 'never \"tasks\"' $C/../templates/review-comment.md && awk '/^     - no reviewer reported in any review:/ {a=NR} /^     - no reviewer reported in it:/ {l=NR} END {exit !(a && l && a < l)}' $C/../templates/review-comment.md"
check "the goal lead answers a split question, and both leads split a task the one way, in lead.md's Splitting a task: crew split puts the pieces where the task was, a stacked task on the last piece, which crew tick restacks and retargets, a task that needed it on every piece" \
  "grep -q '^- \\*\\*A split question\\*\\*' $A/goal-lead.md && grep -q 'split as proposed' $A/goal-lead.md && grep -q 'then split the task as .Splitting a task. in .lead.md. says, recording the split with .crew split.' $A/goal-lead.md && grep -q 'A split question, a worker proposing smaller pieces' $A/lead.md && grep -q 'the task is split as .Splitting a task. says' $A/lead.md && S=\$(section '## Splitting a task' $A/lead.md) && grep -q 'A task stacked on it is stacked on the last piece: once that branch is on origin, .crew tick. restacks it if it needs to, and retargets its open PR' <<<\"\$S\" && ! grep -q 'crew followup <child>' <<<\"\$S\" && ! grep -q 'gh pr edit --base' $A/lead.md && grep -q 'A task that needed it needs every piece in its place, with its other waits kept' <<<\"\$S\" && grep -q 'A go-ahead on it waits for every piece' <<<\"\$S\" && grep -q 'When a task is stacked on the one you split, make the pieces one stack instead, each on the one before' <<<\"\$S\" && ! grep -q 'the task was dispatched, so its pieces' <<<\"\$S\""
check "lead.md's Splitting a task follows Stacked tasks, and covers a task not yet dispatched as well as a dispatched one" \
  "awk '/^## Stacked tasks\$/ {s=NR} /^## Splitting a task\$/ {p=NR} END {exit !(s && p > s)}' $A/lead.md && S=\$(section '## Splitting a task' $A/lead.md) && grep -q 'or after dispatch, when its worker.s split proposal is taken' <<<\"\$S\" && grep -q 'A task not yet dispatched becomes the first piece: narrow its brief to match' <<<\"\$S\" && grep -q 'A dispatched task.s brief is its worker.s agreement, so it stays as it is and every piece is new' <<<\"\$S\" && grep -q 'Abandon a dispatched task\\*\\* last: .crew set <task> status abandoned.' <<<\"\$S\""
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
check "a worker's split proposal describes each piece by what a person gets" \
  "grep -q 'a title, and what a person gets from it, described as the task.s Goal would' $A/implementer.md"
check "the goal lead writes the simplest design passing the gates to its goal file, not the task file, and the lead passes it on with the PR" \
  "grep -qF '<task>: simplest design passing the gates: ' $A/goal-lead.md && grep -q 'Keep the design out of the task file' $A/goal-lead.md && grep -q 'take the loosest one under which the item would still be met' $A/goal-lead.md && grep -q 'pass on as well the newest .simplest design passing the gates. line for it in its goal file.s Log' $A/lead.md"
check "the goal lead hands an unconverged pass to the user when the cause is a gate, objective or Out of scope line, or it's the task's second such pass" \
  "grep -q 'Hand it on with .crew hand-on., instead of answering it, when either of these holds' $A/goal-lead.md && grep -q 'names as the cause a gate, an objective or an Out of scope line, whoever wrote it' $A/goal-lead.md && grep -q 'An earlier pass of this same task didn.t converge either' $A/goal-lead.md"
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

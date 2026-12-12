#!/usr/bin/env bash
# A machine running a crew home: `crew install` scenarios, each in a fresh fake HOME.
# shellcheck disable=SC2034  # variables read inside check eval strings
. "$(dirname "$0")/lib.sh"

# 1. A fresh install puts this machine's files in place.
isolate_home "$(new_sandbox host)/home"
H=$HOME/crew; make_home "$H"
out=$("$H/bin/crew" install --yes 2>&1)
check "agents installed" '[[ -f $HOME/.claude/agents/lead.md && -f $HOME/.claude/agents/goal-lead.md && -f $HOME/.claude/agents/implementer.md && -f $HOME/.claude/agents/casual-observer.md && -f $HOME/.claude/agents/gardener.md && -f $HOME/.claude/agents/misses.md && -f $HOME/.claude/agents/brief-reviewer.md && -f $HOME/.claude/agents/reviewer.md ]]'
check "agents installed as the home's copies" 'cmp -s "$HOME/.claude/agents/lead.md" "$H/agents/lead.md"'
check "crew and lead linked into ~/.local/bin" '[[ $(readlink "$HOME/.local/bin/crew") == "$H/bin/crew" && $(readlink "$HOME/.local/bin/lead") == "$H/bin/lead" ]]'
check "and the fish completions installed, each command's file among them, and nothing else for fish" '[[ -f $HOME/.config/fish/completions/crew.fish && -f $HOME/.config/fish/completions/crew/new.fish && -f $HOME/.config/fish/completions/lead.fish &&
  $(cd "$HOME/.config/fish" && find . -type f | sort) == "$(cd "$H/fish" && find . -type f | sort)" ]]'
check "install says when ~/.local/bin isn't on PATH, and what to add" '[[ $out == *"~/.local/bin isn'"'"'t on your PATH"*"fish_add_path ~/.local/bin"* ]]'
check "systemd units installed, timers not enabled" '[[ -f $HOME/.config/systemd/user/crew-gardener.timer && -f $HOME/.config/systemd/user/crew-tick.timer ]] && ! grep -q "user enable" "$HOME/systemctl-calls.log"'
check "install says the units are off here, and what turns them on" '[[ $out == *"off on this machine: crew-tick.timer crew-gardener.timer. crew host up turns them on"* ]]'
check "CREW_HOME set for Claude Code sessions" '[[ $(jq -r .env.CREW_HOME "$HOME/.claude/settings.json") == "$H" ]]'
check "AGENTS.md setting applied with --yes" '[[ $(jq -r ".pluginConfigs[\"agents-md@builtin\"].options.instructionFiles" "$HOME/.claude/settings.json") == claude-md-and-agents-md ]]'
check "work root created" '[[ -d $HOME/agent-work ]]'
check "install reports the home's version" '[[ $out == *"Done (crew $(cat "$H/VERSION"))"* ]]'
check "install changes nothing tracked in the home" '[[ -z $(git -C "$H" status --porcelain) ]]'
LL=$H/lead/.claude/settings.local.json
check "the lead's settings for this machine add the home and work root, leave out the home's CLAUDE.md, and approve lead/.mcp.json" '[[ $(jq -c . "$LL") == "{\"permissions\":{\"additionalDirectories\":[\"$H\",\"$HOME/agent-work\"]},\"claudeMdExcludes\":[\"$H/CLAUDE.md\"],\"enableAllProjectMcpServers\":true}" ]]'
check "install writes the leads' MCP servers, none yet, git-ignored and private" '[[ $(jq -c . "$H/lead/.mcp.json") == "{\"mcpServers\":{}}" && $(stat -c %a "$H/lead/.mcp.json") == 600 ]] && git -C "$H" check-ignore -q "$H/lead/.mcp.json"'
check "and they aren't committed" 'git -C "$H" check-ignore -q "$LL"'
doctor_out=$(PATH="$H/bin:$PATH" crew doctor 2>&1 || true)
check "crew doctor shows the home and its version" '[[ $doctor_out == *"crew $(cat "$H/VERSION") at $H"* ]]'
check "crew doctor finds the guard hook in the settings" '[[ $doctor_out == *"ok   lead/.claude/settings.json runs crew-guard"* && $doctor_out == *"ok   config/worker-settings.json runs crew-guard"* ]]'
check "crew doctor finds the commit hook in the settings" '[[ $doctor_out == *"ok   lead/.claude/settings.json commits ledger edits"* && $doctor_out == *"ok   config/worker-settings.json commits ledger edits"* ]]'
check "crew doctor finds the brief reviewer among the agents the home ships" '[[ $doctor_out == *"ok   brief-reviewer"* ]]'
check "crew doctor finds the lead's settings for this machine" '[[ $doctor_out == *"ok   lead/.claude/settings.local.json written for this machine"* ]]'
check "crew doctor finds a git new enough for the evidence check" '[[ $doctor_out == *"ok   git $(git --version | cut -d" " -f3) >= 2.40"* ]]'
mkdir -p "$HOME/old-git" && printf '#!/bin/sh\n[ "$1" = --version ] && { echo "git version 2.39.5 (Apple Git-154)"; exit; }\nexec %s "$@"\n' "$(command -v git)" >"$HOME/old-git/git" && chmod +x "$HOME/old-git/git"
doctor_out=$(PATH="$HOME/old-git:$H/bin:$PATH" crew doctor 2>&1 || true)
check "crew doctor flags a git too old for the evidence check, and says to upgrade it" '[[ $doctor_out == *"FAIL git 2.39.5 >= 2.40 — upgrade git: crew hand-over checks evidence with git merge-tree --merge-base"* && $doctor_out == *"Some required checks failed."* ]]'
mkdir -p "$HOME/old-claude" && printf '#!/bin/sh\n[ "$1" = --version ] && { echo "2.1.292 (Claude Code)"; exit; }\nexec %s "$@"\n' "$(command -v claude)" >"$HOME/old-claude/claude" && chmod +x "$HOME/old-claude/claude"
doctor_out=$(PATH="$HOME/old-claude:$H/bin:$PATH" crew doctor 2>&1 || true)
check "crew doctor flags a Claude Code whose haiku can't run a worker in auto mode" '[[ $doctor_out == *"FAIL claude 2.1.292 >= 2.1.293 — run '"'"'claude update'"'"'"* && $doctor_out == *"Some required checks failed."* ]]'
doctor_out=$(PATH="$H/bin:$PATH" crew doctor 2>&1 || true)
check "crew doctor finds crew and lead linked into the home" '[[ $doctor_out == *"ok   ~/.local/bin/crew links to this home"* && $doctor_out == *"ok   ~/.local/bin/lead links to this home"* ]]'
check "crew doctor flags an untrusted work root as a required check" '[[ $doctor_out == *"FAIL $HOME/agent-work trusted — cd $HOME/agent-work && claude"* && $doctor_out == *"Some required checks failed."* ]]'
jq -n --arg p "$HOME/agent-work" '{projects: {($p): {hasTrustDialogAccepted: true}}}' >"$HOME/.claude.json"
doctor_out=$(PATH="$H/bin:$PATH" crew doctor 2>&1 || true)
check "with only the work root trusted, as after setup, no required check fails" '[[ $doctor_out == *"ok   $HOME/agent-work trusted"* && $doctor_out == *"Required checks passed."* ]]'
check "and so is ~/.local/bin on PATH, with what to add" '[[ $doctor_out == *"FAIL ~/.local/bin on PATH (optional) — add it in your shell'"'"'s startup file: fish_add_path ~/.local/bin"* ]]'
jq -n --arg p "$HOME" '{projects: {($p): {hasTrustDialogAccepted: true}}}' >"$HOME/.claude.json"
doctor_out=$(PATH="$H/bin:$PATH" crew doctor 2>&1 || true)
check "crew doctor finds the work root trusted through a parent folder, where Claude Code records it" '[[ $doctor_out == *"ok   $HOME/agent-work trusted"* ]]'
doctor_out=$(PATH="$HOME/.local/bin:$PATH" crew doctor 2>&1 || true)
check "crew doctor, run through the link, finds ~/.local/bin on PATH" '[[ $doctor_out == *"ok   ~/.local/bin on PATH"* ]]'
ln -sfn "$HOME/other/crew/bin/lead" "$HOME/.local/bin/lead"
doctor_out=$(PATH="$H/bin:$PATH" crew doctor 2>&1 || true)
check "crew doctor flags a link to another home as a required check" '[[ $doctor_out == *"FAIL ~/.local/bin/lead links to this home — run crew install"* && $doctor_out == *"Some required checks failed."* ]]'
ln -sfn "$H/bin/lead" "$HOME/.local/bin/lead"

# 2. An unchanged re-run backs nothing up.
backups() { find "$HOME/.local/share/agent-crew/backups" -type f 2>/dev/null | wc -l; }
n=$(backups); out=$(PATH="$HOME/.local/bin:$PATH" "$H/bin/crew" install --yes 2>&1)
check "an unchanged re-run backs nothing up" '[[ $out != *"backed up"* && $(backups) == "$n" ]]'
check "install says nothing about PATH once ~/.local/bin is on it" '[[ $out != *"isn'"'"'t on your PATH"* ]]'

# 3. An installed agent edited in place is backed up before it's replaced.
echo '# local tweak' >>"$HOME/.claude/agents/lead.md"
"$H/bin/crew" install --yes >/dev/null 2>&1
check "an edited agent is backed up" 'grep -q "local tweak" "$HOME"/.local/share/agent-crew/backups/*/.claude/agents/lead.md'
check "and replaced with the home's copy" 'cmp -s "$HOME/.claude/agents/lead.md" "$H/agents/lead.md"'
rm "$HOME/.local/bin/crew"; echo stray >"$HOME/.local/bin/crew"; ln -sfn "$HOME/other/crew/bin/lead" "$HOME/.local/bin/lead"
"$H/bin/crew" install --yes >/dev/null 2>&1
check "a stray file where crew's link goes is backed up, and replaced by the link" '[[ $(readlink "$HOME/.local/bin/crew") == "$H/bin/crew" ]] && grep -qx stray "$HOME"/.local/share/agent-crew/backups/*/.local/bin/crew'
check "a link to another home is backed up as a link, and replaced" '[[ $(readlink "$HOME/.local/bin/lead") == "$H/bin/lead" && $(readlink "$HOME"/.local/share/agent-crew/backups/*/.local/bin/lead) == "$HOME/other/crew/bin/lead" ]]'

# 4. What the home stops shipping is removed; what it starts shipping is installed.
lead_inode=$(stat -c %i "$HOME/.claude/agents/lead.md")
echo '# new upstream' >>"$H/agents/lead.md"
echo 'complete -c crew-extra' >"$H/fish/completions/crew-extra.fish"
rm "$H/agents/gardener.md" "$H/systemd/crew-gardener.timer"
# An install from before the plan reviewer was renamed the brief reviewer.
echo '# old plan reviewer' >"$HOME/.claude/agents/plan-reviewer.md"
printf 'agents\t%s\n' "$HOME/.claude/agents/plan-reviewer.md" >>"$HOME/.local/share/agent-crew/manifest"
"$H/bin/crew" install --yes >/dev/null 2>&1
check "a changed agent is replaced by rename, not rewritten in place" '[[ $(stat -c %i "$HOME/.claude/agents/lead.md") != "$lead_inode" ]] && cmp -s "$H/agents/lead.md" "$HOME/.claude/agents/lead.md"'
check "a new fish file is installed" '[[ -f $HOME/.config/fish/completions/crew-extra.fish ]]'
check "a dropped agent is removed and backed up" '[[ ! -e $HOME/.claude/agents/gardener.md ]] && ls "$HOME"/.local/share/agent-crew/backups/*/.claude/agents/gardener.md >/dev/null 2>&1'
check "a dropped unit is disabled and removed" '[[ ! -e $HOME/.config/systemd/user/crew-gardener.timer ]] && grep -q "disable --now crew-gardener.timer" "$HOME/systemctl-calls.log"'
# A home upgraded from a version that shipped the lead service and enabled it:
# install disables and removes any unit the home stops shipping, which is how
# it loses crew-lead.
echo '[Service]' >"$H/systemd/crew-lead.service"
"$H/bin/crew" install --yes >/dev/null 2>&1
systemctl --user enable --now crew-lead.service
rm "$H/systemd/crew-lead.service"
"$H/bin/crew" install --yes >/dev/null 2>&1
check "the lead service an older version enabled is turned off and its unit removed" '[[ ! -e $HOME/.config/systemd/user/crew-lead.service ]] && grep -q "disable --now crew-lead.service" "$HOME/systemctl-calls.log" && ! grep -qx crew-lead.service "$HOME/systemctl-enabled"'
check "other agents are left alone" '[[ -f $HOME/.claude/agents/implementer.md ]]'
check "the plan reviewer is replaced by the brief reviewer" '[[ ! -e $HOME/.claude/agents/plan-reviewer.md && -f $HOME/.claude/agents/brief-reviewer.md ]]'
check "workers are denied the brief reviewer by the name it's installed under" \
  'name=$(sed -n "s/^name: //p" "$HOME/.claude/agents/brief-reviewer.md") && [[ $name == brief-reviewer ]] && jq -e --arg a "Agent($name)" ".permissions.deny | index(\$a)" "$H/config/worker-settings.json" >/dev/null'
# An install from before crew lead shipped the lead function and a conf.d snippet.
for f in conf.d/agent-crew.fish functions/lead.fish; do
  mkdir -p "$HOME/.config/fish/${f%/*}"; echo "# old $f" >"$HOME/.config/fish/$f"
  printf 'fish\t%s\n' "$HOME/.config/fish/$f" >>"$HOME/.local/share/agent-crew/manifest"
done
"$H/bin/crew" install --yes >/dev/null 2>&1
check "the fish files an older install shipped are removed and backed up" '[[ ! -e $HOME/.config/fish/conf.d/agent-crew.fish && ! -e $HOME/.config/fish/functions/lead.fish ]] &&
  grep -q "# old conf.d" "$HOME"/.local/share/agent-crew/backups/*/.config/fish/conf.d/agent-crew.fish && grep -q "# old functions" "$HOME"/.local/share/agent-crew/backups/*/.config/fish/functions/lead.fish'

# 5. A skipped component keeps its files.
rm "$H/fish/completions/crew-extra.fish"
"$H/bin/crew" install --yes --no-fish >/dev/null 2>&1
check "--no-fish leaves a dropped fish file alone" '[[ -f $HOME/.config/fish/completions/crew-extra.fish ]]'
"$H/bin/crew" install --yes >/dev/null 2>&1
check "the next run with fish removes it" '[[ ! -e $HOME/.config/fish/completions/crew-extra.fish && -f $HOME/.config/fish/completions/crew.fish ]]'
echo '[Timer]' >"$H/systemd/crew-extra.timer"
"$H/bin/crew" install --yes >/dev/null 2>&1
rm "$H/systemd/crew-extra.timer"
"$H/bin/crew" install --yes --no-services >/dev/null 2>&1
check "--no-services leaves a dropped unit alone" '[[ -f $HOME/.config/systemd/user/crew-extra.timer ]] && ! grep -q "disable --now crew-extra.timer" "$HOME/systemctl-calls.log"'
"$H/bin/crew" install --yes >/dev/null 2>&1
check "the next run with services removes it" '[[ ! -e $HOME/.config/systemd/user/crew-extra.timer ]] && grep -q "disable --now crew-extra.timer" "$HOME/systemctl-calls.log"'

# 6. The AGENTS.md question is asked once. (Without a terminal, `ask` reads EOF,
#    which counts as the default yes, so a repeated question would apply it.)
out=$("$H/bin/crew" install </dev/null 2>&1)
check "not asked again once the setting is on" '[[ $out != *"AGENTS.md loading"* ]]'
isolate_home "$(new_sandbox host)/home"
H=$HOME/crew; make_home "$H"
echo n | "$H/bin/crew" install >/dev/null 2>&1
check "declining leaves the setting off" '! jq -e ".pluginConfigs" "$HOME/.claude/settings.json" >/dev/null 2>&1'
"$H/bin/crew" install </dev/null >/dev/null 2>&1
check "a declined question isn't asked again" '! jq -e ".pluginConfigs" "$HOME/.claude/settings.json" >/dev/null 2>&1'

# 7. A home somewhere other than ~/crew: the files point at it, and re-runs back nothing up.
isolate_home "$(new_sandbox host)/home"
H=$HOME/elsewhere/crew; make_home "$H"
"$H/bin/crew" install --yes >/dev/null 2>&1
out=$("$H/bin/crew" install --yes 2>&1)
check "a re-run with a custom home backs nothing up" '[[ $out != *"backed up"* ]]'
check "CREW_HOME set to the custom home" '[[ $(jq -r .env.CREW_HOME "$HOME/.claude/settings.json") == "$H" ]]'
check "crew and lead are linked into the custom home" '[[ $(readlink "$HOME/.local/bin/crew") == "$H/bin/crew" && $(readlink "$HOME/.local/bin/lead") == "$H/bin/lead" ]]'
for s in gardener tick; do
  check "$s service points at the custom home" 'grep -q "^Environment=CREW_HOME=$H\$" "$HOME/.config/systemd/user/crew-$s.service" && grep -q "^ExecStart=$H/bin/crew " "$HOME/.config/systemd/user/crew-$s.service"'
done

# 8. crew doctor checks that each enabled unit's service can find crew's tools,
#    and that the settings still run crew-guard.
isolate_home "$(new_sandbox host)/home"
H=$HOME/crew; make_home "$H"
"$H/bin/crew" install --yes --skip-agents-md-setting >/dev/null 2>&1
systemctl --user enable --now crew-tick.timer
doctor_out=$(PATH="$H/bin:$PATH" crew doctor 2>&1 || true)
check "crew doctor checks the tick service's PATH" '[[ $doctor_out == *"ok   crew-tick.service finds git"* ]]'
check "crew doctor flags a tool the tick service can't find" '[[ $doctor_out == *"FAIL crew-tick.service finds claude"* ]]'
mkdir -p "$HOME/.local/share/mise/shims"
for c in gh jq claude; do ln -s "$(command -v "$c")" "$HOME/.local/share/mise/shims/$c"; done
doctor_out=$(PATH="$H/bin:$PATH" crew doctor 2>&1 || true)
check "the tick service finds tools installed with mise" '[[ $doctor_out != *"FAIL crew-tick.service"* ]]'
check "crew doctor skips timers that aren't enabled" '[[ $doctor_out != *"crew-gardener.service"* ]]'
check "crew doctor leaves codex off the services' tools while no project reviews with Codex" '[[ $doctor_out != *"finds codex"* ]]'
mkdir -p "$H/projects/demo" && echo 'CODEX_REVIEW=yes' >"$H/projects/demo/project.env"
doctor_out=$(PATH="$H/bin:$PATH" crew doctor 2>&1 || true)
check "with CODEX_REVIEW=yes, crew doctor flags a codex the tick service can't find" '[[ $doctor_out == *"FAIL crew-tick.service finds codex"* ]]'
ln -s "$(command -v codex)" "$HOME/.local/share/mise/shims/codex"
doctor_out=$(PATH="$H/bin:$PATH" crew doctor 2>&1 || true)
check "the tick service finds a codex installed with mise" '[[ $doctor_out == *"ok   crew-tick.service finds codex"* ]]'
rm -r "$H/projects/demo"
jq 'del(.hooks)' "$H/config/worker-settings.json" >"$HOME/ws" && mv "$HOME/ws" "$H/config/worker-settings.json"
doctor_out=$(PATH="$H/bin:$PATH" crew doctor 2>&1 || true)
check "crew doctor flags settings that lack the guard hook" '[[ $doctor_out == *"FAIL config/worker-settings.json runs crew-guard"* ]]'

# 9. One machine runs the crew at a time. Two machines, each with a HOME of its
#    own, share one private origin.
SB=$(new_sandbox lease)
isolate_home "$SB/laptop"; isolate_home "$SB/tower"
tower()  { HOME=$SB/tower CREW_HOST=tower "$@"; }
laptop() { HOME=$SB/laptop CREW_HOST=laptop "$@"; }
origin_host() { git --git-dir="$SB/crew.git" show main:host 2>/dev/null; }
TH=$SB/tower/crew; LH=$SB/laptop/crew
git init -q --bare "$SB/crew.git"
make_home "$TH"; git -C "$TH" remote add origin "$SB/crew.git"; git -C "$TH" push -q -u origin main
git init -q --bare "$SB/webapp.git"; git clone -q "$SB/webapp.git" "$SB/tower/webapp" 2>/dev/null
(cd "$SB/tower/webapp" && echo "# Conventions" >AGENTS.md && git add -A && git commit -qm init && git push -q -u origin main && git remote set-head origin main)

out=$(cd "$SB/tower/webapp" && tower "$TH/bin/crew" project add 2>&1)
check "nothing is changed before a machine runs the crew" '[[ $out == *"no machine runs the crew"* ]]'
out=$(tower "$TH/bin/crew" host up </dev/null 2>&1)
check "host up claims the lease on origin" '[[ $(origin_host) == tower && $(cat "$TH/host") == tower && $out == *"crew runs on tower"* ]]'
check "host up installs, and enables the timers" '[[ -f $SB/tower/.claude/agents/lead.md ]] && grep -qx crew-tick.timer "$SB/tower/systemctl-enabled" && grep -qx crew-gardener.timer "$SB/tower/systemctl-enabled"'
check "without a terminal, host up starts no claude to trust the work root, and leaves it to doctor" '! grep -qx "claude " "$SB/tower/claude-calls.log" && [[ $out != *"Trusting"* && $out == *"FAIL $SB/tower/agent-work trusted"* ]]'
# script gives host up a terminal on stdin, as a person running it has.
out=$(tower script -qec "$TH/bin/crew host up" /dev/null </dev/null 2>&1)
check "on a terminal, host up starts claude to trust the work root, before it enables the services" 'grep -qx "claude " "$SB/tower/claude-calls.log" && [[ ${out%%enabled crew-tick.timer*} == *"Trusting ~/agent-work"* ]]'
for leaving in "INT:a Ctrl+C" "HUP:a closed terminal"; do
  echo "${leaving%%:*}" >"$SB/tower/claude-interrupt"; : >"$SB/tower/systemctl-enabled"
  out=$(tower script -qec "$TH/bin/crew host up" /dev/null </dev/null 2>&1)
  check "${leaving#*:} that ends the trust step doesn't stop host up: it enables the services and runs doctor" 'grep -qx crew-tick.timer "$SB/tower/systemctl-enabled" && [[ $out == *"FAIL $SB/tower/agent-work trusted"* ]]'
done
rm -f "$SB/tower/claude-interrupt"
jq -n --arg p "$SB/tower/agent-work" '{projects: {($p): {hasTrustDialogAccepted: true}}}' >"$SB/tower/.claude.json"
: >"$SB/tower/claude-calls.log"
out=$(tower script -qec "$TH/bin/crew host up" /dev/null </dev/null 2>&1)
check "on a terminal, host up starts no claude once the work root is trusted" '! grep -qx "claude " "$SB/tower/claude-calls.log" && [[ $out != *"Trusting"* && $out == *"ok   $SB/tower/agent-work trusted"* ]]'
(cd "$SB/tower/webapp" && tower "$TH/bin/crew" project add >/dev/null)
P=$(basename "$(ls -d "$TH"/projects/*/)")
tower "$TH/bin/crew" new "Lease test" --project "$P" >/dev/null
# In DIR, run `lead ARGS` in bash, through the link install made, and print the
# claude call it made, with its --settings as {…}: lead_off shows the part of them
# these checks are about, the project servers it switches off.
lead_in() {
  (cd "$1" && tower env -u CREW_HOME bash -c "$SB/tower/.local/bin/lead $2") >/dev/null 2>&1 || return
  tail -n 1 "$SB/tower/claude-env.log" | sed 's/ --settings {.*}\( \|$\)/ --settings {…}\1/'
}
lead_off() { jq -c '.disabledMcpjsonServers' "$SB/tower/claude-settings.last"; }
# Two projects with MCP servers. The second needs no clone here, and is never committed.
mkdir -p "$TH/projects/shop"; touch "$TH/projects/shop/project.env"
echo '{"mcpServers": {"tracker": {"type": "http", "url": "https://tracker.example/shop"}}}' >"$TH/projects/shop/mcp.json"
echo '{"mcpServers": {"tracker": {"type": "http", "url": "https://tracker.example/web"}}}' >"$TH/projects/$P/mcp.json"
check "lead outside a repo works on every project, and gets every project's MCP servers" \
  '[[ $(lead_in "$SB/tower" "hello") == "all claude --name lead --permission-mode auto --settings {…} hello" && $(lead_off) == null && $(jq -c ".mcpServers | keys" "$TH/lead/.mcp.json") == "[\"${P}_tracker\",\"shop_tracker\"]" ]]'
check "lead in a project's repo works on that project, with the other projects' servers off" '[[ $(lead_in "$SB/tower/webapp" "hello") == "$P claude --name lead-$P --permission-mode auto --settings {…} hello" && $(lead_off) == "[\"shop_tracker\"]" ]]'
check "lead --project names the project, and passes the other arguments on" '[[ $(lead_in "$SB/tower" "--project $P -c") == "$P claude --name lead-$P --permission-mode auto --settings {…} -c" && $(lead_off) == "[\"shop_tracker\"]" ]]'
check "lead starts claude in the home's lead/" '[[ $(cat "$SB/tower/claude.cwd") == "$TH/lead" ]]'
rm "$TH/lead/.mcp.json"
echo '{"mcpServers": {"tracker": {"type": "http", "url": "https://tracker.example/shop"}, "wiki": {"type": "http", "url": "https://wiki.example/shop"}}}' >"$TH/projects/shop/mcp.json"
check "a project's lead syncs the servers before it switches the others off" '[[ $(lead_in "$SB/tower" "--project $P") == "$P claude --name lead-$P --permission-mode auto --settings {…}" && $(lead_off) == "[\"shop_tracker\",\"shop_wiki\"]" ]]'
rm -r "$TH/projects/shop" "$TH/projects/$P/mcp.json"
check "lead --project all works on every project, even in a repo" '[[ $(lead_in "$SB/tower/webapp" "--project all") == "all claude --name lead --permission-mode auto --settings {…}" && $(lead_off) == null ]]'
check "a lead starts without what it doesn't use of yours, and keeps Artifact" \
  '[[ $(jq -c "[.disableClaudeAiConnectors, .skillOverrides.simplify, .skillOverrides[\"artifact-design\"], has(\"enableArtifact\")]" "$SB/tower/claude-settings.last") == "[true,\"off\",null,false]" ]]'
echo 'KEEP_LOADED="claude.ai"' >>"$TH/projects/$P/project.env"
lead_in "$SB/tower" "--project $P" >/dev/null; one=$(jq -c "has(\"disableClaudeAiConnectors\")" "$SB/tower/claude-settings.last")
lead_in "$SB/tower" "--project all" >/dev/null; all=$(jq -c "has(\"disableClaudeAiConnectors\")" "$SB/tower/claude-settings.last")
check "a lead keeps what its project's KEEP_LOADED names, and a lead for every project what any project's does" '[[ $one == false && $all == false ]]'
sed -i '/^KEEP_LOADED="claude.ai"$/d' "$TH/projects/$P/project.env"
n=$(wc -l <"$SB/tower/claude-env.log")
check "lead --project with an unknown project starts nothing" '! lead_in "$SB/tower" "--project nope" && ! lead_in "$SB/tower" "--project" && [[ $(wc -l <"$SB/tower/claude-env.log") == "$n" ]]'
check "and so does a CREW_PROJECT that isn't a project" '! (cd "$SB/tower" && tower env CREW_PROJECT=nope "$SB/tower/.local/bin/lead" hello) >/dev/null 2>&1 && [[ $(wc -l <"$SB/tower/claude-env.log") == "$n" ]]'
echo 'LEAD_PERMISSION_MODE=acceptEdits' >>"$TH/projects/$P/local.env"
check "a project's lead runs in that project's LEAD_PERMISSION_MODE" '[[ $(lead_in "$SB/tower" "--project $P") == "$P claude --name lead-$P --permission-mode acceptEdits --settings "* ]]'
sed -i '/^LEAD_PERMISSION_MODE=/d' "$TH/projects/$P/local.env"
wait_for '[[ $(git -C "$TH" rev-parse @) == "$(git --git-dir="$SB/crew.git" rev-parse main)" ]]'

git clone -q "$SB/crew.git" "$LH"
git clone -q "$SB/crew.git" "$SB/laptop/crew-behind"   # it will still say the tower runs the crew once that's no longer so
out=$(laptop "$LH/bin/crew" status 2>&1)
check "a machine that doesn't run the crew reads it" '[[ $out == *"read-only: crew runs on tower"* && $out == *"1 draft(s)"* ]]'
out=$(laptop "$LH/bin/crew" log 1 "from the laptop" 2>&1)
check "and is refused a change, told which machine runs the crew" '[[ $out == *"crew runs on tower; this machine can only read (crew host up --take moves it here)"* && $(git -C "$LH" status --porcelain) == "" ]] && ! grep -q "from the laptop" "$LH"/projects/*/tasks/001-*.md'
# Before crew install there's no unit for t to start, and the view says so in systemctl's words.
live_view "$SB/laptop/live.out" "$LH/bin/crew" laptop
keys t
wait_for 'grep -q "crew tick failed" "$SB/laptop/live.out"'; keys q; live_view_ends
check "t where the tick's unit isn't installed says why, as systemctl does" '[[ $(<"$SB/laptop/live.out") == *"crew tick failed: Failed to start crew-tick.service: Unit crew-tick.service not found."* ]]'
# crew install puts the units on every machine, so t starts the tick's here too, and the tick refuses.
# Only reads may follow t: no session started or stopped, no unit turned on or off, the ledger as it was.
laptop "$LH/bin/crew" install --yes >/dev/null 2>&1
changes() { grep -sv "^claude agents " "$SB/laptop/claude-calls.log"; grep -sE " (enable|disable) " "$SB/laptop/systemctl-calls.log"; git -C "$LH" rev-parse @; git -C "$LH" status --porcelain; }
before=$(changes)
live_view "$SB/laptop/live.out" "$LH/bin/crew" laptop
keys t
wait_for 'grep -q "crew tick failed" "$SB/laptop/live.out"'; keys q; live_view_ends
check "t on a machine that never ran the crew changes nothing there, and the view says why" \
  '[[ $(changes) == "$before" && $(<"$SB/laptop/live.out") == *"crew tick failed: crew runs on tower; this machine can only read (crew host up --take moves it here)"* ]]'
out=$(laptop "$LH/bin/crew" host 2>&1)
check "crew host says who runs the crew, since when, and this machine's name" '[[ $out == *"crew runs on tower (since "*"ago)"* && $out == *"this machine: laptop"* ]]'
out=$(laptop "$LH/bin/crew" host up </dev/null 2>&1)
check "host up is refused while another machine runs the crew" '[[ $out == *"crew runs on tower (since "*"crew host up --take moves it here"* && $(origin_host) == tower ]]'
config=$(stat -c %i "$LH/.git/config")
laptop "$LH/bin/crew" host up --take </dev/null >/dev/null 2>&1
LREPO=$SB/laptop/agent-work/$P/repo
check "host up --take moves the lease" '[[ $(origin_host) == laptop ]] && grep -qx crew-tick.timer "$SB/laptop/systemctl-enabled"'
check "its push leaves the home's git config alone" '[[ $(stat -c %i "$LH/.git/config") == "$config" ]]'
check "and clones each project this machine has no clone of" '[[ $(git -C "$LREPO" remote get-url origin) == "$SB/webapp.git" ]] && grep -q "^REPO=\"$LREPO\"" "$LH/projects/$P/local.env"'
out=$(laptop "$SB/laptop/crew-behind/bin/crew" status 2>&1)
check "status on a home that's behind pulls first, and isn't read-only when the pull hands this machine the lease" '[[ $(cat "$SB/laptop/crew-behind/host") == laptop && $out == "workers running: "* && $out != *"read-only"* ]]'
rm -rf "$SB/laptop/crew-behind"

# The tower hasn't heard yet. Its next commit is refused by origin, so it learns.
echo '[{"id":"job1","name":"crew-x-001","pid":4242,"state":"working","sessionId":"job1-s"}]' >"$SB/tower/agents.json"
tower "$TH/bin/crew" log 1 "a late decision" >/dev/null 2>&1
check "a background push origin rejects for a lease moved elsewhere marks it lost" 'wait_for "[[ -e $TH/.crew-lease-lost ]]" && grep -q "crew runs on laptop now" "$TH/logs/push.log"'
out=$(tower "$TH/bin/crew" log 1 "another" 2>&1)
check "and the next change there is refused" '[[ $out == *"crew has moved to laptop"* ]]'
git -C "$TH" branch lost   # a branch named lost leaves no room for lost/…, so the stand-down fails
out=$(tower "$TH/bin/crew" tick 2>&1)
check "a stand-down that fails on the way leaves the tick on to try again" '[[ $out == *"standing down"* && $out != *"stood down"* ]] && grep -qx crew-tick.timer "$SB/tower/systemctl-enabled" && [[ -e $TH/.crew-lease-lost ]]'
git -C "$TH" branch -q -D lost
out=$(tower "$TH/bin/crew" tick 2>&1)
lost=$(git -C "$TH" branch --list "lost/tower-*" --format="%(refname:short)")
check "the old host's next tick stands down: units off, crew sessions stopped" '[[ $out == *"standing down"* ]] && grep -q "disable --now crew-tick.timer crew-gardener.timer" "$SB/tower/systemctl-calls.log" && ! grep -qx crew-tick.timer "$SB/tower/systemctl-enabled" && grep -qx "claude stop job1" "$SB/tower/claude-calls.log"'
check "it keeps the ledger commit origin never got on a lost/ branch, and resets to origin" '[[ -n $lost ]] && git -C "$TH" log -1 --format=%s "$lost" | grep -q "log 001-lease-test" && [[ $(git -C "$TH" rev-parse @) == "$(git --git-dir="$SB/crew.git" rev-parse main)" && $(cat "$TH/host") == laptop && ! -e $TH/.crew-lease-lost ]]'
# Put the tower back as it was before it heard, so t's tick has the same lease to stand down from.
git -C "$TH" reset -q --hard "$lost" && git -C "$TH" branch -q -D "$lost"
tower systemctl --user enable crew-tick.timer crew-gardener.timer
live_view "$SB/tower/live.out" "$TH/bin/crew" tower
keys t
wait_for 'tower journalctl --user -u crew-tick | grep -q "stood down"'; keys q; live_view_ends; timeout 20 flock "$TH/.crew-tick.lock" true
check "t runs the timer's tick, so it stands down as that would, its lines in the journal and not on the view" '[[ $(tower journalctl --user -u crew-tick) == *"standing down"* && $(<"$SB/tower/live.out") != *"standing down"* && ! -e $TH/logs/crew-tick.log ]] && ! grep -qx crew-tick.timer "$SB/tower/systemctl-enabled" && [[ $(cat "$TH/host") == laptop ]]'
out=$(tower "$TH/bin/crew" log 1 "from a worker still on the tower" 2>&1)
check "a worker's crew log on the stood-down machine fails with the new holder's name" '[[ $out == *"crew runs on laptop; this machine can only read"* ]]'

# A planned handover from the laptop.
WT=$SB/laptop/agent-work/$P/001-lease-test
git -C "$LREPO" worktree add -q --no-track -b agent/lease-test "$WT" origin/main   # as crew makes them
(cd "$WT" && echo x >x && git add x && git commit -qm "work")
laptop "$LH/bin/crew" set 1 worktree "$WT" >/dev/null
out=$(laptop "$LH/bin/crew" host down 2>&1)
check "host down is refused while a worktree's branch was never pushed" '[[ $out == *"001-lease-test: its branch was never pushed"* && $(origin_host) == laptop ]]'
(cd "$WT" && git push -q -u origin HEAD 2>/dev/null && echo y >y && git add y && git commit -qm "more")
out=$(laptop "$LH/bin/crew" host down 2>&1)
check "or has commits it hasn't pushed" '[[ $out == *"001-lease-test: 1 commit(s) not pushed"* && $(origin_host) == laptop ]]'
(cd "$WT" && git push -q)
# The handover's own push meets a commit origin has from elsewhere, and rebases onto it.
git clone -q "$SB/crew.git" "$SB/third"
(cd "$SB/third" && mkdir -p reports && echo n >reports/third.md && git add reports && git commit -qm "from a third clone" && git push -q)
mkdir -p "$LH/reports"; echo l >"$LH/reports/laptop.md"; git -C "$LH" add reports && git -C "$LH" commit -qm "a laptop note"
start=$SECONDS
out=$(laptop "$LH/bin/crew" host down 2>&1)
check "once everything is pushed, host down releases the lease and turns the units off" '[[ $out == *"crew runs on no machine now"* && -z $(origin_host) ]] && ! grep -qx crew-tick.timer "$SB/laptop/systemctl-enabled"'
origin_log=$(git --git-dir="$SB/crew.git" log --format=%s main)
check "its last push takes in what origin has, without waiting on its own lock" '[[ -f $LH/reports/third.md && $out != *"couldn'"'"'t push every ledger commit"* && $((SECONDS - start)) -lt 20 && $origin_log == *"a laptop note"* ]]'
out=$(laptop "$LH/bin/crew" log 1 "after the handover" 2>&1)
check "after a handover no machine takes changes" '[[ $out == *"no machine runs the crew"* ]]'

# 10. A person's own crew, from a clone of the public repo.
SB=$(new_sandbox setup)
isolate_home "$SB/home"
make_home "$SB/public-tree"; git init -q --bare "$SB/public.git"; git -C "$SB/public-tree" push -q "$SB/public.git" main
H=$HOME/crew; git clone -q "$SB/public.git" "$H"
git init -q --bare "$HOME/remotes/isaac/crew.git"
out=$(CREW_HOST=tower "$H/bin/crew" setup </dev/null 2>&1)
check "setup that can't make the private repo leaves the clone as it was, and suggests --name" '[[ $out == *"pick another with crew setup --name"* && $(git -C "$H" remote) == origin && $(git -C "$H" remote get-url --push origin) == "$SB/public.git" && ! -e $H/config/crew.env ]]'
rm -rf "$HOME/remotes/isaac/crew.git"
out=$(CREW_HOST=tower "$H/bin/crew" setup </dev/null 2>&1)
check "setup makes the private repo origin and the public one upstream" '[[ $(git -C "$H" remote get-url origin) == "$HOME/remotes/isaac/crew.git" && $(git -C "$H" remote get-url upstream) == "$SB/public.git" ]]'
check "and nothing can be pushed to the public repo" '! git -C "$H" push -q upstream main 2>/dev/null && [[ -z $(git --git-dir="$SB/public.git" log --oneline main -- config/crew.env) ]]'
check "it commits the person's settings, from the template, to the private repo" '[[ $(git --git-dir="$HOME/remotes/isaac/crew.git" log -1 --format=%s main -- config/crew.env) == "crew: set up for isaac" ]] && cmp -s "$H/config/crew.env" "$H/templates/crew.env"'
check "and runs the crew here: the lease claimed, the units enabled" '[[ $(git --git-dir="$HOME/remotes/isaac/crew.git" show main:host) == tower ]] && grep -qx crew-tick.timer "$HOME/systemctl-enabled" && grep -qx crew-gardener.timer "$HOME/systemctl-enabled"'
check "and its closing text says to put ~/.local/bin on PATH and run lead, and nothing more" '[[ $out == *"With ~/.local/bin on your PATH, run lead."* && $out != *"crew project add"* && $out != *"BRANCH_PREFIX"* ]]'
out=$(CREW_HOST=tower "$H/bin/crew" setup </dev/null 2>&1)
check "setup refuses a home that's set up already" '[[ $out == *"set up already"* ]]'

# 11. A new release from the public repo, merged into a home that has a ledger.
#     The upgrade pauses the crew while it runs, and lifts the pause it made.
up() { CREW_HOST=tower "$H/bin/crew" upgrade "$@" </dev/null 2>&1; }
hcrew() { CREW_HOST=tower "$H/bin/crew" "$@"; }
release() {  # VERSION: commit VERSION in the public repo and tag it as that release
  echo "$1" >"$SB/public-tree/VERSION"; git -C "$SB/public-tree" commit -qam "crew $1"
  git -C "$SB/public-tree" tag -a -m "crew $1" "v$1"; git -C "$SB/public-tree" push -q "$SB/public.git" main "v$1"
}
NL=$'\n'
committed() { git -C "$H" cat-file -e "HEAD:$1" 2>/dev/null; }  # PATH: the home's last commit has it
paused() { compgen -G "$H/projects/*/paused" >/dev/null; }      # some project has a pause mark
mkdir -p "$H/reports"; echo "a note" >"$H/reports/n.md"
# Three projects: one with a worker mid-turn and one idle, one the user pauses,
# and one an upgrade cut short left paused. Each has a clone here, which crew
# migrate reads the commits their evidence names in.
git init -q "$SB/clone"
for p in busy mine left; do mkdir -p "$H/projects/$p"; touch "$H/projects/$p/project.env"; echo "REPO=$SB/clone" >"$H/projects/$p/local.env"; done
BT=$H/projects/busy/tasks/001-busy.md; mkdir -p "${BT%/*}"
printf -- '---\nid: 001-busy\nstatus: working\nworker_job: b0b0b0b0\nworker_session: b0b0b0b0-s\n---\n# Busy\n\n## Log\n' >"$BT"
printf -- '---\nid: 002-wakes\nstatus: working\nworker_job: w0w0w0w0\nworker_session: w0w0w0w0-s\n---\n# Wakes\n\n## Log\n' >"${BT%/*}/002-wakes.md"
hcrew commit "a ledger note" >/dev/null
echo "WRAP_UP_SECONDS=60" >>"$H/config/crew.env"; git -C "$H" commit -qam "a minute to wrap up"
busy() {  # STATE [STATE]: what claude agents says 001-busy's worker is doing, and 002-wakes's (idle)
  echo "[{\"id\":\"b0b0b0b0\",\"kind\":\"background\",\"state\":\"$1\",\"pid\":4242,\"sessionId\":\"b0b0b0b0-s\"},
         {\"id\":\"w0w0w0w0\",\"kind\":\"background\",\"state\":\"${2:-idle}\",\"pid\":4242,\"sessionId\":\"w0w0w0w0-s\"}]" >"$HOME/agents.json"; }
busy working
old=$(cat "$H/VERSION")
echo "# new in v2" >>"$SB/public-tree/agents/lead.md"; release 9.9.9
before=$(git -C "$H" rev-parse @)
out=$(up --yes)
check "upgrade refuses a release whose binary isn't up yet, and changes nothing" '[[ $out == *"couldn'"'"'t get crew 9.9.9'"'"'s binary, so nothing has changed"* && $(git -C "$H" rev-parse @) == "$before" && $(cat "$H/VERSION") == "$old" ]]'
check "and neither asks nor pauses" '[[ $out != *"9.9.9 →"* && $out != *"→ 9.9.9"* ]] && ! paused'
release_binary 9.9.9
echo "unreleased" >>"$SB/public-tree/README.md"; git -C "$SB/public-tree" commit -qam "after 9.9.9" && git -C "$SB/public-tree" push -q "$SB/public.git" main
rc=0; out=$(up) || rc=$?
check "without a terminal or --yes, upgrade says what it will do to the sessions working now, and stops" \
  '[[ $rc == 1 && $out == "crew $old → 9.9.9$NL""Working now: 001-busy. They'"'"'ll be asked to wrap up, and stopped after up to 1 minute.$NL""Workers and goal leads whose instructions changed start fresh"*"crew: nothing has changed; run crew upgrade --yes to go ahead" ]]'
check "and changes nothing" '[[ $(git -C "$H" rev-parse @) == "$before" ]] && ! paused'
(exec 9>"$H/.crew-upgrade.lock"; flock 9; exec sleep 10) & holder=$!
wait_for '! flock -n "$H/.crew-upgrade.lock" true'; rc=0; out=$(up --yes) || rc=$?; kill "$holder"; wait "$holder" 2>/dev/null
check "a second crew upgrade refuses while one runs, and pauses nothing" '[[ $rc == 1 && $out == "crew: another crew upgrade is running" ]] && ! paused'
up --yes >"$HOME/up.out" & upgrading=$!
wait_for '[[ -e $H/projects/busy/paused ]]'
hcrew resume --project busy >/dev/null; rc=0; wait "$upgrading" || rc=$?; out=$(<"$HOME/up.out")
check "a project resumed while the upgrade waits stops it before the merge, and the rest of its pause is lifted" \
  '[[ $rc == 1 && $out == *"busy was resumed while sessions wrapped up, so crew upgrade stopped before merging"* && $(cat "$H/VERSION") == "$old" ]] && ! paused'
up --yes >"$HOME/up.out" & upgrading=$!
wait_for '[[ -e $H/projects/busy/paused ]]'
busy idle working; rc=0; wait "$upgrading" || rc=$?; out=$(<"$HOME/up.out")
check "a session that starts a turn while the upgrade waits stops it before the merge, and its pause is lifted" \
  '[[ $rc == 1 && $out == *"001-busy ended its turn"*"002-wakes started working while sessions wrapped up, so crew upgrade stopped before merging"* && $(cat "$H/VERSION") == "$old" ]] && ! paused'
busy working
up --yes >"$HOME/up.out" & upgrading=$!
wait_for '[[ -e $H/projects/busy/paused ]]'
mkdir "$H/projects/late"; touch "$H/projects/late/project.env"; hcrew commit "add late" >/dev/null; busy idle; rc=0; wait "$upgrading" || rc=$?; out=$(<"$HOME/up.out")
check "a project added while the upgrade waits, which it never paused, stops it before the merge" \
  '[[ $rc == 1 && $out == *"late was added while sessions wrapped up, so crew upgrade stopped before merging"* && $(cat "$H/VERSION") == "$old" ]] && ! paused'
git -C "$H" rm -rq projects/late; git -C "$H" commit -qm "no late"; busy working
printf -- '---\nby: crew upgrade\nat: 2026-11-12T10:00:00Z\nhost: tower\n---\n' >"$H/projects/left/paused"; hcrew commit "an upgrade cut short" >/dev/null
hcrew pause --project mine >/dev/null
doctor_out=$(hcrew doctor 2>&1)
check "crew doctor names a project whose ledger isn't migrated, and says to run crew migrate" \
  '[[ $doctor_out == *"FAIL busy: ledger in this crew'"'"'s format — busy'"'"'s ledger isn'"'"'t migrated to this crew'"'"'s records yet: run crew migrate"* ]]'
up --yes >"$HOME/up.out" & upgrading=$!
wait_for '[[ -e $H/projects/busy/paused ]]'
logged=0; hcrew log "$BT" "noted where I stopped" >/dev/null 2>&1 && kill -0 "$upgrading" 2>/dev/null && logged=1
busy idle; wait "$upgrading"; out=$(<"$HOME/up.out")
check "a session's crew log goes through while the upgrade waits for it to wrap up" '((logged)) && grep -q "noted where I stopped" "$BT"'
check "upgrade pauses every project, and waits for the sessions mid-turn" \
  '[[ $out == *"paused busy"* && $out == *"paused left"* && $out == *"mine was already paused"* && $out == *"waiting up to 1 minute for 1 session(s) to wrap up: 001-busy"*"001-busy ended its turn"* ]]'
check "upgrade merges the newest release into a home with ledger commits, and names it" '[[ $out == *"crew upgraded to 9.9.9"* ]] && git -C "$H" merge-base --is-ancestor "$before" @ && grep -q "# new in v2" "$H/agents/lead.md" && [[ -f $H/reports/n.md ]]'
check "then lifts its pause, also the one an upgrade cut short left, and commits" \
  '[[ ! -e $H/projects/busy/paused && ! -e $H/projects/left/paused ]] && ! committed projects/busy/paused && ! committed projects/left/paused'
check "upgrade runs the new version's crew migrate before it lifts the pause, and commits the migration" \
  '[[ $out == *"busy: moved 0 item(s) still to learn into records"*"resumed busy"* && $out == *"mine: moved 0 item(s)"* ]] && committed projects/busy/ledger-format && committed projects/mine/ledger-format && [[ $(hcrew doctor 2>&1) == *"ok   busy: ledger in this crew'"'"'s format"* ]]'
check "a project the user paused stays paused" '[[ $(sed -n "s/^by: //p" "$H/projects/mine/paused") == "crew pause" ]] && committed projects/mine/paused'
check "a release, not whatever upstream's main has since" '! grep -q unreleased "$H/README.md"'
check "the new version installs itself, with units that are on left unmentioned" '[[ $out == *"Done (crew 9.9.9)"* && $out != *"off on this machine"* ]]'
check "and installs it: the changed agent is copied, the old one backed up" 'grep -q "# new in v2" "$HOME/.claude/agents/lead.md" && compgen -G "$HOME/.local/share/agent-crew/backups/*/.claude/agents/lead.md" >/dev/null && ! grep -q "# new in v2" "$HOME"/.local/share/agent-crew/backups/*/.claude/agents/lead.md'
check "and pushes the merge and the lifted pause to the private repo" \
  'wait_for "[[ \$(git --git-dir=\"$HOME/remotes/isaac/crew.git\" rev-parse main) == \$(git -C \"$H\" rev-parse @) ]]"'
check "only the new version's binary is left" '[[ $(ls "$H/bin/release") == crew-9.9.9 ]]'
head=$(git -C "$H" rev-parse @); out=$(up --yes)
check "run again on the release it has, upgrade pauses nothing, and installs it again" \
  '[[ $out == "crew 9.9.9 is merged into the home already, so nothing is paused"*"Done (crew 9.9.9)"*"crew upgraded to 9.9.9" && $out != *paused\ busy* && $(git -C "$H" rev-parse @) == "$head" ]]'
# A migration that stops at left, after it migrated busy, under the pause an
# upgrade cut short left.
printf -- '---\nby: crew upgrade\nat: 2026-11-12T10:00:00Z\nhost: tower\n---\n' >"$H/projects/busy/paused"
git -C "$H" rm -q projects/busy/ledger-format; echo x >"$H/projects/left/ledger-format"
git -C "$H" add -A projects; git -C "$H" commit -qm "an upgrade cut short, and a ledger format crew can't read"
rc=0; out=$(up --yes) || rc=$?
check "a migration that fails after the install says why, and to run upgrade again" \
  '[[ $rc == 1 && $out == *"holds \"x\", not a format number"*"couldn'"'"'t migrate the ledger, so the crew stays paused; run crew upgrade again to finish" ]]'
check "and keeps the pause, and commits what it migrated before it stopped" \
  '[[ -e $H/projects/busy/paused && -z $(git -C "$H" status --porcelain) ]] && committed projects/busy/ledger-format'
# A migration killed before its commit leaves what it wrote uncommitted.
echo 12 >"$H/projects/left/ledger-format"
out=$(up --yes)
check "so upgrade run again, after a migration killed before its commit, commits what it wrote, finishes, and lifts the pause" \
  '[[ $out == *"Every project'"'"'s ledger is already migrated."*"crew upgraded to 9.9.9" && ! -e $H/projects/busy/paused ]] && ! committed projects/busy/paused && [[ $(git -C "$H" show HEAD:projects/left/ledger-format) == 12 ]]'
echo "an edit" >>"$H/README.md"
out=$(up --yes)
check "upgrade refuses a home with uncommitted changes, and pauses nothing" '[[ $out == *"uncommitted changes"* && ! -e $H/projects/busy/paused ]]'
git -C "$H" checkout -q -- README.md
sed -i '1s/.*/# my own first line/' "$H/agents/gardener.md"; git -C "$H" commit -qam "my gardener"
sed -i '1s/.*/# upstream first line/' "$SB/public-tree/agents/gardener.md"; release 9.9.10; release_binary 9.9.10
out=$(up --yes)
check "a conflict with an edit in the home stops with what to do, and leaves the merge to the person" '[[ $out == *"merge is left in progress"*"merge --abort"* ]] && git -C "$H" rev-parse -q --verify MERGE_HEAD >/dev/null'
check "and leaves the crew paused, and says so, naming the projects to resume after an abort, not the user's own" \
  '[[ $out == *"the crew stays paused until it'"'"'s done"*"'"'"'crew resume --project P'"'"' for each of busy, left." && $(sed -n "s/^by: //p" "$H/projects/busy/paused") == "crew upgrade" ]] && committed projects/busy/paused'
git -C "$H" checkout -q --theirs agents/gardener.md; git -C "$H" add agents/gardener.md; git -C "$H" commit -q --no-edit
chmod a-w "$HOME/.claude/agents"; rc=0; out=$(up --yes) || rc=$?; chmod u+w "$HOME/.claude/agents"
check "an install that fails after the merge keeps the crew paused, and says to run upgrade again" \
  '[[ $rc == 1 && $out == *"couldn'"'"'t install the new version, so the crew stays paused; run crew upgrade again to finish" && -e $H/projects/busy/paused ]]'
release 9.9.11; release_binary 9.9.11
busy idle working; up --yes >"$HOME/up.out" & upgrading=$!
wait_for 'grep -q "waiting up to" "$HOME/up.out"'
busy working idle; rc=0; wait "$upgrading" || rc=$?; out=$(<"$HOME/up.out")
check "a run for a newer release that stops before its merge keeps the pause the failed install left" \
  '[[ $rc == 1 && $out == *"001-busy started working while sessions wrapped up"* && $(sed -n "s/^by: //p" "$H/projects/busy/paused") == "crew upgrade" ]] && committed projects/busy/paused'
busy idle; out=$(up --yes)
check "and a later run that goes through installs the newer release, and lifts the pause" \
  '[[ $out == *"crew upgraded to 9.9.11"* && ! -e $H/projects/busy/paused ]] && ! committed projects/busy/paused && committed projects/mine/paused'

# 12. bin/crew, the launcher, runs the binary for the home's VERSION, and fetches
#     it from the release the first time.
SB=$(new_sandbox launcher)
isolate_home "$SB/home"
H=$HOME/crew; make_home "$H"; rm -rf "$H/bin/release"   # as a fresh clone has it
V=$(cat "$H/VERSION")
out=$("$H/bin/crew" version 2>&1)
check "a missing binary is downloaded from the release for VERSION, and run" '[[ $out == "$V" && -x $H/bin/release/crew-$V ]] && grep -q "releases/download/v$V/$ASSET" "$HOME/curl-calls.log"'
"$H/bin/crew" install --yes --no-services --skip-agents-md-setting >/dev/null 2>&1
out=$("$HOME/.local/bin/crew" version 2>&1)
check "it runs through the link install makes, and downloads only once" '[[ $out == "$V" && $(wc -l <"$HOME/curl-calls.log") == 1 ]]'
release_binary 9.9.7
out=$(CREW_VERSION=9.9.7 "$H/bin/crew" version 2>&1)
check "CREW_VERSION fetches and runs another version" '[[ $out == 9.9.7 && -x $H/bin/release/crew-9.9.7 && -x $H/bin/release/crew-$V ]]'
echo 9.9.6 >"$H/VERSION"
rc=0; out=$("$H/bin/crew" status 2>&1) || rc=$?
check "a version without a release says so and exits 1" '[[ $rc == 1 && $out == *"couldn'"'"'t download crew 9.9.6 from https://github.com/isaacjwilliams/crew/releases/download/v9.9.6/$ASSET"* ]]'
# Contract: guard/G17
rc=0; "$H/bin/crew" guard worker </dev/null >/dev/null 2>&1 || rc=$?
check "and exits 2 for crew guard, so the edit is blocked" '[[ $rc == 2 ]]'

mkdir -p "$RELEASES/v9.9.6"; printf '#!/bin/sh\necho 0.0.1\n' >"$RELEASES/v9.9.6/$ASSET"
rc=0; out=$("$H/bin/crew" version 2>&1) || rc=$?
check "a download that isn't the version asked for is refused, and not kept" '[[ $rc == 1 && $out == *"couldn'"'"'t download crew 9.9.6"* ]] && ! compgen -G "$H/bin/release/crew-9.9.6*" >/dev/null'

# Contract: guard/G17
# A binary that can't start, say one built for another platform, would exit 126 if exec'd.
printf '\177ELF\002\001\001\000not for this machine' >"$H/bin/release/crew-9.9.6"; chmod +x "$H/bin/release/crew-9.9.6"
rc=0; "$H/bin/crew" guard worker </dev/null >/dev/null 2>&1 || rc=$?
check "a guard binary that can't start exits 2 (rc=$rc)" '[[ $rc == 2 ]]'
rc=0; "$H/bin/crew-guard" worker </dev/null >/dev/null 2>&1 || rc=$?
check "and so does crew-guard, through the launcher (rc=$rc)" '[[ $rc == 2 ]]'
rm "$H/bin/release/crew-9.9.6"
# crew-guard with no launcher beside it would exit 127 if it exec'd one.
mkdir -p "$SB/lone"; cp "$REPO_DIR/bin/crew-guard" "$SB/lone/"
rc=0; "$SB/lone/crew-guard" worker </dev/null >/dev/null 2>&1 || rc=$?
check "crew-guard with no launcher to run exits 2 (rc=$rc)" '[[ $rc == 2 ]]'

# 13. A suite reaches no crew home but the ones it makes: not the one a worker's
#     session names, and not when it can't make its own. On 2026-11-20 a run from a
#     copy of the repo with no .git made an empty home, so its crew calls fell
#     through to the crew home it was started from, and wrote to it.
SB=$(new_sandbox suites)
isolate_home "$SB/home"
CH=$SB/session/crew; make_home "$CH"
# A worker's session: crew's settings in its environment and its home's bin/ first on PATH.
session() { CREW_HOME=$CH CREW_PROJECT=webapp CREW_LEAD_FINGERPRINT=f1ngerpr1nt PATH="$CH/bin:$PATH" "$@"; }
in_suite() {  # checkout 'commands': runs them as a suite in that checkout would, started from a worker's session
  session bash -c 'checkout=$1 home=$2 commands=$3; . "$checkout/tests/lib.sh"; isolate_home "$home"; eval "$commands"' \
    _ "$1" "$(mktemp -d "$SB/home.XXXXXX")" "$2" 2>&1
}
# The only CREW_ setting left is lib.sh's own, and with no home of the suite's own on
# PATH, crew is the stub, which refuses rather than name the session's home.
out=$(in_suite "$REPO_DIR" 'compgen -e | grep "^CREW_"; crew config CREW_HOME')
check "a suite started from a worker's session keeps none of its crew settings, and can't run its crew" \
  '[[ $(grep "^CREW_" <<<"$out") == CREW_TEST_RELEASES && $out != *"$CH"* ]]'
# A copy with no .git: make_home stops the suite with exit 2 before any crew runs.
COPY=$SB/copy; mkdir "$COPY"; git -C "$CH" archive HEAD | tar -x -C "$COPY"
out=$(in_suite "$COPY" 'make_home "$HOME/crew"; PATH="$HOME/crew/bin:$PATH" crew config CREW_HOME'); rc=$?
check "a suite run from a copy of the repo with no .git refuses to start, saying why, and reaches no crew home" \
  '((rc == 2)) && [[ $out == *"isn'"'"'t a git checkout"* && $out != *"$CH"* ]]'

# 14. crew status counts the ticks the service runs: the command the unit and the
#     plist give, with their environment and nothing else, on a home that holds
#     the lease. Each starts from a machine whose service never ticked. Whether
#     status calls that dead depends on how long the machine has been up, so
#     it's tested in Go.
SB=$(new_sandbox service)
isolate_home "$SB/home"
H=$HOME/crew; make_home "$H"
git init -q --bare "$SB/crew.git"; git -C "$H" remote add origin "$SB/crew.git"; git -C "$H" push -q -u origin main
"$H/bin/crew" host up </dev/null >/dev/null 2>&1
# The services' PATH reaches ~/.local/bin before the system's: the stubs go
# there, so no tick reaches the real gh or claude. jq keeps the suite's own.
for t in claude codex curl gh systemctl wt; do ln -s "$TESTS_DIR/stubs/$t" "$HOME/.local/bin/$t"; done
printf '#!/bin/sh\nPATH=%q exec jq "$@"\n' "$PATH" >"$HOME/.local/bin/jq"; chmod +x "$HOME/.local/bin/jq"
plain_status() { PATH="$H/bin:$PATH" crew status --plain 2>&1 | head -1; }
check "status gives a service host up just turned on time for its first tick" '[[ $(plain_status) != tick* ]]'
# as_service 'what' ARGV ENV: runs ARGV with only ENV and the HOME the service
# manager gives every service, then checks the record and status.
as_service() {
  local what=$1 argv env; mapfile -t argv <<<"${2//%h/$HOME}"; mapfile -t env <<<"${3//%h/$HOME}"
  rm -f "$H/.crew-tick-service"
  out=$(env -i HOME="$HOME" "${env[@]}" "${argv[@]}" 2>&1)
  check "the tick $what runs counts: the record has it finished, and status says nothing of it ($out)" \
    '[[ $(jq -r .finished.at "$H/.crew-tick-service" 2>&1) == 2* && $(plain_status) != tick* ]]'
}
unit=$REPO_DIR/systemd/crew-tick.service
as_service "the unit" "$(sed -n 's/^ExecStart=//p' "$unit" | tr ' ' '\n')" "$(sed -n 's/^Environment=//p' "$unit")"
plist=$REPO_DIR/launchd/crew-tick.plist
# The plist's values, a <string> a line; its EnvironmentVariables, a <key> line then a <string> line each.
as_service "the plist" \
  "$(sed -n '/<key>ProgramArguments<\/key>/,/<\/array>/s/.*<string>\(.*\)<\/string>/\1/p' "$plist")" \
  "$(sed -n '/<key>EnvironmentVariables<\/key>/,/<\/dict>/{/EnvironmentVariables/d; s/.*<\(key\|string\)>\(.*\)<\/\(key\|string\)>/\2/p}' "$plist" | sed 'N; s/\n/=/')"
# A systemctl that hangs holds plain status up only as long as status's limit
# on its reads.
touch "$HOME/systemctl-hangs"
SECONDS=0; plain_status >/dev/null
check "status doesn't wait for a systemctl that hangs (${SECONDS}s)" '((SECONDS < 15))'
rm -f "$HOME/systemctl-hangs"

summary host

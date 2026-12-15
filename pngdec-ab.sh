#!/usr/bin/env bash
# pngdec-ab: does the superpowers plugin make Claude Code better at a Go coding task?
#
#   ./pngdec-ab.sh setup                  check tools, pull the pinned image, build homes/sp
#   ./pngdec-ab.sh run LABEL --arm sp|nosp [--prompt FILE] [--trials N]
#   ./pngdec-ab.sh summary                one line per results folder (medians)
#   ./pngdec-ab.sh report                 every trial as Markdown tables
#
#   --arm sp|nosp   the agent home: homes/sp has the superpowers plugin, homes/nosp not.
#   --prompt FILE   the task prompt (default prompts/default.md). Use the same prompt
#                   for both arms; prompts/sp-if-available.md makes the agent use
#                   superpowers whenever it is installed.
#   --trials N      trials to run (default 5). Finished trials are skipped, so rerunning
#                   the same command resumes.
#   --task PATH     the pngdec task (VISION.md, anchor/, scorer/). Default ./task.
#
# Env: MODEL (default claude-opus-5-5), MAX_TIME per trial (default 90m),
#      WORK_ROOT where agents work, on local disk (default ~/.cache/pngdec-ab),
#      AB_ROOT where results go (default this script's folder).
set -euo pipefail

SELF_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
AB_ROOT=${AB_ROOT:-$SELF_DIR}
WORK_ROOT=${WORK_ROOT:-$HOME/.cache/pngdec-ab}
MODEL=${MODEL:-claude-opus-5-5}
MAX_TIME=${MAX_TIME:-90m}
HOST=$(hostname -s)
# The superpowers version the published results used; setup warns on any other.
SP_VERSION=7.0.2

die() { echo "pngdec-ab: $*" >&2; exit 1; }

# Options may appear anywhere on the command line.
args=() ARM="" PROMPT_FILE="" TRIALS=5 TASK=${TASK:-}
while [ $# -gt 0 ]; do
  case $1 in
    --arm|--prompt|--trials|--task)
      [ $# -ge 2 ] || { echo "pngdec-ab: $1 needs a value" >&2; exit 2; }
      case $1 in --arm) ARM=$2 ;; --prompt) PROMPT_FILE=$2 ;; --trials) TRIALS=$2 ;; --task) TASK=$2 ;; esac
      shift 2 ;;
    --arm=*) ARM=${1#*=}; shift ;;
    --prompt=*) PROMPT_FILE=${1#*=}; shift ;;
    --trials=*) TRIALS=${1#*=}; shift ;;
    --task=*) TASK=${1#*=}; shift ;;
    *) args+=("$1"); shift ;;
  esac
done
set -- "${args[@]+"${args[@]}"}"

TASK=${TASK:-$AB_ROOT/task}
TASK=$(cd "$TASK" 2>/dev/null && pwd || echo "$TASK")
PROMPT_FILE=${PROMPT_FILE:-$AB_ROOT/prompts/default.md}
BB_BASE=$AB_ROOT/botbrig/base.json
BB_STORE=$AB_ROOT/skills-store

need() { for c in "$@"; do command -v "$c" >/dev/null || die "$c not on PATH"; done; }

# Run the pinned image once: proves this host can pull and run it, and reads the
# Claude Code and Go versions inside it. Sets BB_IMAGE, BB_IMAGE_ID, BB_VERSIONS.
image_check() {
  BB_IMAGE=$(jq -r .image "$BB_BASE")
  local err; err=$(mktemp)
  if ! BB_VERSIONS=$(podman run --rm --pull=missing --entrypoint bash "$BB_IMAGE" \
        -lc 'claude --version; go version' </dev/null 2>"$err"); then
    echo "pngdec-ab: cannot run the image $BB_IMAGE:" >&2
    tail -5 "$err" >&2; rm -f "$err"
    echo "pngdec-ab: check that podman works: podman run --rm $BB_IMAGE true" >&2
    exit 1
  fi
  rm -f "$err"
  # The image ID hashes the image's own config: the same on every host with this image.
  BB_IMAGE_ID=$(podman image inspect --format '{{.Id}}' "$BB_IMAGE" </dev/null)
}

cmd_setup() {
  need botbrig podman jq go python3 make git
  [ -f "$TASK/VISION.md" ] || die "no task at $TASK: put the pngdec task (VISION.md, anchor/, scorer/) there, or pass --task"
  image_check
  echo "image   $BB_IMAGE"
  echo "        id ${BB_IMAGE_ID:0:12}, $(sed -n 1p <<<"$BB_VERSIONS"), $(sed -n 2p <<<"$BB_VERSIONS")"

  local sp=$AB_ROOT/homes/sp
  if [ -f "$sp/.claude/plugins/installed_plugins.json" ]; then
    echo "homes/sp already built (delete it to rebuild)"
  else
    # Install inside the container, so the plugin's recorded paths are the paths the
    # agent sees there. The home starts as a copy of homes/nosp.
    rm -rf "$sp"; mkdir -p "$sp"
    cp -R "$AB_ROOT/homes/nosp/." "$sp/"
    echo "installing superpowers into homes/sp (needs GitHub access)..."
    botbrig -c "$AB_ROOT/botbrig/install-sp.json" -- bash -lc \
      'claude plugin marketplace add anthropics/claude-plugins-official && claude plugin install superpowers@claude-plugins-official' \
      </dev/null || die "superpowers install failed"
    # Keep only the plugin and settings: no session state from the install run.
    find "$sp" -mindepth 1 -maxdepth 1 ! -name .claude -exec rm -rf {} +
    find "$sp/.claude" -mindepth 1 -maxdepth 1 ! -name plugins ! -name settings.json -exec rm -rf {} +
    echo '{}' > "$sp/.claude.json"
  fi
  local v
  v=$(jq -r '.plugins["superpowers@claude-plugins-official"][0].version // empty' "$sp/.claude/plugins/installed_plugins.json")
  [ -n "$v" ] || die "homes/sp has no superpowers plugin; delete homes/sp and rerun setup"
  echo "homes/sp superpowers $v"
  [ "$v" = "$SP_VERSION" ] || echo "note: the published results used superpowers $SP_VERSION; yours differ"
  echo "ready"
}

# The setup a results folder was produced with. A label's later trials must match it.
host_meta() {
  local cdir=$BB_TEMPLATE/.claude
  local plugins=$cdir/plugins/installed_plugins.json sp=absent
  grep -q '"superpowers@' "$plugins" 2>/dev/null && sp=installed
  jq -n \
    --arg host "$HOST" \
    --arg mode "botbrig:$ARM" \
    --arg image "id:${BB_IMAGE_ID:0:12}" \
    --arg image_ref "$BB_IMAGE" \
    --arg claude "$(sed -n 1p <<<"$BB_VERSIONS")" \
    --arg go "$(sed -n 2p <<<"$BB_VERSIONS")" \
    --arg model "$MODEL" \
    --arg max_time "$MAX_TIME" \
    --arg task_commit "$(git -C "$TASK" rev-parse HEAD 2>/dev/null || echo "sha:$(task_sha)")" \
    --arg task_dirty "$(git -C "$TASK" status --porcelain 2>/dev/null | wc -l)" \
    --arg superpowers "$sp" \
    --arg plugins "$(jq -r '.plugins|to_entries|map("\(.key)@\(.value[0].version)")|join(",")' "$plugins" 2>/dev/null)" \
    --arg skills "$(ls -1 "$BB_STORE" | paste -sd, -)" \
    --arg skills_store_sha "$(cd "$BB_STORE" && find . -type f -print0 | sort -z | xargs -0 sha256sum | sha256sum | cut -c1-12)" \
    --arg user_claude_md "$(sha256sum "$cdir/CLAUDE.md" 2>/dev/null | cut -c1-12)" \
    --arg prompt "$(basename "$PROMPT_FILE" .md)" \
    --arg prompt_sha "$(printf %s "$PROMPT" | sha256sum | cut -c1-12)" \
    '$ARGS.named'
}

# A task folder that is not a git checkout is identified by its content.
task_sha() { (cd "$TASK" && find VISION.md anchor scorer -type f -print0 | sort -z | xargs -0 sha256sum | sha256sum | cut -c1-12); }

# One headless claude run with a stream-json transcript. --strict-mcp-config with no
# --mcp-config means no MCP servers at all.
inner_cmd() {
  printf 'claude --dangerously-skip-permissions --strict-mcp-config --model %q --output-format stream-json --verbose -p %q </dev/null' \
    "$MODEL" "$PROMPT"
}

# Leaf tests that passed in a go test -json stream (the anchor suite has 32 leaves).
score() {
  python3 -I - "$1" <<'EOF'
import json, sys, os
f = sys.argv[1]
ev = []
if os.path.exists(f):
    for line in open(f):
        if line.startswith('{'):
            try: ev.append(json.loads(line))
            except ValueError: pass
names = {e['Test'] for e in ev if e.get('Test')}
leaf = {n for n in names if not any(m.startswith(n + '/') for m in names)}
ok = {e['Test'] for e in ev if e.get('Action') == 'pass' and e.get('Test') in leaf}
print(len(ok))
EOF
}

# Turns, cost and skill use from the stream-json transcript.
transcript_stats() {
  python3 -I - "$1" <<'EOF'
import json, sys
res, skills, model = {}, [], None
for line in open(sys.argv[1]):
    try: m = json.loads(line)
    except ValueError: continue
    if m.get('type') == 'result':
        res = m
    elif m.get('type') == 'system' and m.get('subtype') == 'init':
        model = m.get('model')
    elif m.get('type') == 'assistant':
        for c in m.get('message', {}).get('content', []) or []:
            if c.get('type') == 'tool_use' and c.get('name') == 'Skill':
                skills.append(str(c.get('input', {}).get('skill', '')))
print(json.dumps({
    'model': model,
    'turns': res.get('num_turns'),
    'cost_usd': res.get('total_cost_usd'),
    'api_ms': res.get('duration_api_ms'),
    'is_error': res.get('is_error'),
    'skills': skills,
    'superpowers_skills': sum(1 for s in skills if s.startswith('superpowers:')),
}))
EOF
}

cmd_run() {
  local label=${1:?usage: pngdec-ab.sh run LABEL --arm sp|nosp [--prompt FILE] [--trials N]}
  [[ $label =~ ^[A-Za-z0-9_-]+$ ]] || die "label must be letters, digits, - or _"
  [[ $ARM == sp || $ARM == nosp ]] || die "--arm must be sp or nosp"
  [[ $TRIALS =~ ^[0-9]+$ ]] || die "--trials must be a number"
  need botbrig podman jq go python3 make git
  [ -f "$TASK/VISION.md" ] || die "no task at $TASK (see README: Setup)"
  [ -s "$PROMPT_FILE" ] || die "no prompt file at $PROMPT_FILE"
  PROMPT=$(cat "$PROMPT_FILE")
  BB_TEMPLATE=$AB_ROOT/homes/$ARM
  [ -d "$BB_TEMPLATE/.claude" ] || die "no agent home at $BB_TEMPLATE (run ./pngdec-ab.sh setup)"
  [ -d "$BB_STORE" ] || die "no skills store at $BB_STORE"

  # Work from local disk: rootless podman fails ("failed to reexec") when the current
  # directory is on a network mount it cannot see from its user namespace.
  mkdir -p "$WORK_ROOT"; cd "$WORK_ROOT"
  image_check
  # botbrig copies skills with cp -a, which fails reading from an NFS share (ACLs);
  # hand it a plain local copy. host.json hashes the original.
  local store_local=$WORK_ROOT/skills-store
  rm -rf "$store_local"; cp -R "$BB_STORE" "$store_local" || die "cannot copy the skills store"

  local res=$AB_ROOT/results/$label-$HOST
  mkdir -p "$res"
  host_meta > "$res/host.json" || die "could not record the setup in $res/host.json"
  if [ -f "$res/host.json.first" ] && ! cmp -s <(jq -S 'del(.host, .image_ref)' "$res/host.json.first") <(jq -S 'del(.host, .image_ref)' "$res/host.json"); then
    die "setup changed since this label's earlier trials ($res/host.json.first); use a new label"
  fi
  [ -f "$res/host.json.first" ] || cp "$res/host.json" "$res/host.json.first"
  echo "label $label  arm $ARM  superpowers $(jq -r .superpowers "$res/host.json")  prompt $(jq -r .prompt "$res/host.json")  $MODEL  $(jq -r .claude "$res/host.json")"

  local i
  for i in $(seq -w 1 "$TRIALS"); do
    local out=$res/$i work=$WORK_ROOT/$label-$HOST-$i home=$WORK_ROOT/$label-$HOST-$i.home
    if [ -s "$out/trial.json" ]; then echo "trial $i done, skipping"; continue; fi
    rm -rf "$out" "$work" "$home"; mkdir -p "$out" "$work"

    # The agent sees only VISION.md, in a fresh git repo.
    cp "$TASK/VISION.md" "$work/"
    git -C "$work" init -q
    git -C "$work" add VISION.md
    git -C "$work" -c user.name=bench -c user.email=bench@localhost commit -qm vision

    # A fresh copy of the agent home per trial: no history or memory carries over.
    # Plain cp -R: -a (and --preserve=mode) also copy ACLs, which fails from NFS.
    cp -R "$BB_TEMPLATE" "$home" || die "cannot copy the agent home to $home"
    local cfg=$out/botbrig.json
    jq --arg ws "$work" --arg home "$home" --arg store "$store_local" \
      '.workspace.source=$ws | .mounts.agent_folder=$home | .skills.store=$store' \
      "$BB_BASE" > "$cfg"

    echo "== trial $i: running claude ($MAX_TIME cap)"
    local t0 rc=0
    t0=$(date +%s)
    # stdin from /dev/null: timeout puts botbrig in its own process group, and
    # podman run -i reading the terminal from there gets the job stopped (SIGTTIN).
    timeout "$MAX_TIME" botbrig -c "$cfg" -- bash -lc "$(inner_cmd)" \
      < /dev/null > "$out/transcript.jsonl" 2> "$out/claude.err" || rc=$?
    local secs=$(( $(date +%s) - t0 ))
    # Killed by a signal (not timeout's own 124): an aborted run, not a result.
    if [ "$rc" -gt 128 ]; then
      echo "   trial $i aborted (exit $rc); not recorded, rerun to retry" >&2
      continue
    fi

    # Scoring is off the clock. The candidate is built in the container with the
    # image's Go; the anchor suite runs on the host and never enters the workspace.
    local s=0
    if botbrig -c "$cfg" -- bash -lc 'go build -o /work/.pngdec-ab-bin .' </dev/null >/dev/null 2> "$out/build.err" \
         && mv "$work/.pngdec-ab-bin" "$out/pngdec"; then
      make -s -f "$TASK/scorer/Makefile" anchor \
        ANCHOR="$TASK/anchor" BIN="$out/pngdec" OUT="$out" >/dev/null 2>&1 || true
      s=$(score "$out/anchor.json")
    fi
    git -C "$work" add -A >/dev/null 2>&1 || true
    git -C "$work" diff --cached --stat > "$out/files.txt" 2>/dev/null || true
    save_workspace "$work" "$out"

    jq -n --arg label "$label" --arg host "$HOST" --arg trial "$i" \
      --argjson secs "$secs" --argjson exit "$rc" --argjson score "$s" \
      --argjson t "$(transcript_stats "$out/transcript.jsonl")" \
      '{label:$label, host:$host, trial:$trial, secs:$secs, exit:$exit, score:$score} + $t' \
      > "$out/trial.json"
    jq -r '"   score \(.score)/32  \(.secs)s  turns \(.turns)  $\(.cost_usd)  superpowers skills \(.superpowers_skills)  exit \(.exit)"' "$out/trial.json"
  done
}

# Keep what the agent wrote: source and docs (no .git, no binaries) and its commits.
save_workspace() {
  local work=$1 out=$2
  rm -rf "$out/workspace"; mkdir -p "$out/workspace"
  (cd "$work" && find . -path ./.git -prune -o -type f -size -512k -print0 \
     | while IFS= read -r -d '' f; do
         grep -Iq . "$f" 2>/dev/null || [ ! -s "$f" ] || continue   # text files only
         mkdir -p "$out/workspace/$(dirname "$f")"; cp "$f" "$out/workspace/$f"
       done)
  git -C "$work" log --reverse --format='%h %s' > "$out/commits.txt" 2>/dev/null || true
}

# summary: one line per results folder. report: Markdown tables of every trial.
results_py() {
  python3 -I - "$AB_ROOT/results" "$1" <<'EOF'
import json, sys, glob, os, re, statistics as st
root, mode = sys.argv[1], sys.argv[2]
# The five steps prompts/sp-if-available.md requires; a valid sp trial invokes all of them.
REQ = {'superpowers:' + n for n in ('brainstorming', 'writing-plans', 'test-driven-development',
       'verification-before-completion')}
REQ_EXEC = {'superpowers:subagent-driven-development', 'superpowers:executing-plans'}
def all5(t):
    s = set(t.get('skills') or [])
    return REQ <= s and bool(REQ_EXEC & s)

def metrics(tdir):
    """Size of what the agent wrote, from the saved workspace."""
    ws = os.path.join(tdir, 'workspace')
    if not os.path.isdir(ws): return {}
    src = tst = tests = docs = 0
    for dp, _, fs in os.walk(ws):
        for f in fs:
            p = os.path.join(dp, f)
            if f.endswith('.go'):
                lines = [l for l in open(p, errors='replace') if l.strip()]
                if f.endswith('_test.go'):
                    tst += len(lines)
                    tests += sum(1 for l in lines if re.match(r'func (Test|Fuzz)\w*\(', l))
                else:
                    src += len(lines)
            elif f.endswith('.md') and f != 'VISION.md':
                docs += 1
    commits = os.path.join(tdir, 'commits.txt')
    nc = sum(1 for _ in open(commits)) if os.path.exists(commits) else None
    return {'src': src, 'test_lines': tst, 'tests': tests, 'docs': docs, 'commits': nc}

groups = []
for d in sorted(glob.glob(os.path.join(root, '*'))):
    tdirs = sorted(os.path.dirname(f) for f in glob.glob(os.path.join(d, '*', 'trial.json')))
    if not tdirs: continue
    trials = []
    for td in tdirs:
        t = json.load(open(os.path.join(td, 'trial.json')))
        t.update(metrics(td)); trials.append(t)
    meta = json.load(open(os.path.join(d, 'host.json'))) if os.path.exists(os.path.join(d, 'host.json')) else {}
    groups.append((os.path.basename(d), meta, trials))

def med(trials, k, fmt='{:.4g}'):
    v = [t[k] for t in trials if isinstance(t.get(k), (int, float))]
    return fmt.format(st.median(v)) if v else '-'

if mode == 'summary':
    for name, meta, trials in groups:
        sc = [t['score'] for t in trials if isinstance(t.get('score'), int)]
        print(f"{name:24} n={len(trials):<3} pass32={sum(1 for s in sc if s == 32)}/{len(sc)}  "
              f"secs_med={med(trials,'secs')}  turns_med={med(trials,'turns')}  cost_med=${med(trials,'cost_usd','{:.2f}')}  "
              f"tests_med={med(trials,'tests')}  sp_used={sum(1 for t in trials if t.get('superpowers_skills'))}/{len(trials)}  "
              f"sp_all5={sum(1 for t in trials if all5(t))}/{len(trials)}  "
              f"[{meta.get('mode','?')}, prompt {meta.get('prompt','default')}, {meta.get('model','?')}, {meta.get('claude','?')}]")
else:
    print('| Group | Arm | Prompt | Model | Trials | 32/32 | Median s | Median turns | Median $ | Median tests | All 5 sp skills |')
    print('|---|---|---|---|---|---|---|---|---|---|---|')
    for name, meta, trials in groups:
        sc = [t['score'] for t in trials if isinstance(t.get('score'), int)]
        print(f"| {name} | {meta.get('mode','?').split(':')[-1]} | {meta.get('prompt','default')} | {meta.get('model','?')} | "
              f"{len(trials)} | {sum(1 for s in sc if s == 32)}/{len(sc)} | {med(trials,'secs','{:.0f}')} | "
              f"{med(trials,'turns','{:.0f}')} | {med(trials,'cost_usd','{:.2f}')} | {med(trials,'tests','{:g}')} | "
              f"{sum(1 for t in trials if all5(t))}/{len(trials)} |")
    for name, meta, trials in groups:
        print(f"\n#### {name}\n")
        print(f"Arm `{meta.get('mode','?').split(':')[-1]}`, prompt `{meta.get('prompt','default')}`, "
              f"model `{meta.get('model','?')}`, {meta.get('claude','?')}, {meta.get('go','?')}, "
              f"image `{meta.get('image','?')}`, plugins `{meta.get('plugins') or 'none'}`, task `{meta.get('task_commit','?')[:12]}`.\n")
        print('| Trial | Score | Secs | Turns | Cost $ | Src lines | Test lines | Tests | Docs | Commits | Skills invoked |')
        print('|---|---|---|---|---|---|---|---|---|---|---|')
        for t in trials:
            sk = ', '.join(s.replace('superpowers:', '') for s in t.get('skills') or []) or '-'
            c = t.get('cost_usd')
            print(f"| {t.get('trial')} | {t.get('score')}/32 | {t.get('secs')} | {t.get('turns')} | "
                  f"{'-' if c is None else f'{c:.2f}'} | {t.get('src','-')} | {t.get('test_lines','-')} | "
                  f"{t.get('tests','-')} | {t.get('docs','-')} | {t.get('commits') if t.get('commits') is not None else '-'} | {sk} |")
EOF
}

main() {
  case ${1:-} in
    setup) cmd_setup ;;
    run) shift; cmd_run "$@" ;;
    summary) results_py summary ;;
    report) results_py report ;;
    *) sed -n '2,20p' "$0" | sed 's/^# \{0,1\}//'; exit 2 ;;
  esac
}

# On one line so bash has read it whole before running: editing this file while a
# run is in progress cannot change what that run executes next.
main "$@"; exit $?

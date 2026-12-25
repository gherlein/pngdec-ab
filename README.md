# pngdec-ab: does the superpowers plugin make Claude Code better at a Go task?

An A/B test of the [superpowers](https://github.com/obra/superpowers) plugin for Claude
Code. Both arms get the same well-specified Go task, the same prompt, the same pinned
container image and the same skills. The only difference is whether superpowers is
installed. Everything needed to rerun it is in this folder.

## Background

This test was prompted by the discussion around two December 2026 posts that advise
against using superpowers with frontier models:

- [The Superpowers plugin is probably making your AI coding agent worse](https://www.randalolson.com/2026/12/12/superpowers-plugin-coding-agent/)
  by Randal Olson, the original benchmark
  ([Hacker News](https://news.ycombinator.com/item?id=50871497)). It ran 42 real coding
  issues through Codex with three models, with and without the plugin.
- [Opus and Sonnet keep breaking written rules in skills](https://ajaychavda.com/blog/turn-off-superpowers-frontier-models)
  by Ajay Chavda ([Hacker News](https://news.ycombinator.com/item?id=50872677)). It cites
  Olson's numbers and adds the author's own logs of agents breaking skill rules.

Olson's benchmark used Codex, so this one asks whether the same holds for Claude Code.
See [how the results compare](#compared-with-olsons-benchmark).

## Results

**On this task, superpowers made no measurable difference to the result. With Claude
Opus 5.5 it roughly doubled the time and nearly tripled the cost of each run; with
Claude Opus 4.8 the pattern was the same.**

The main test uses a prompt that requires the superpowers process whenever the plugin is
installed (`prompts/sp-if-available.md`). Medians from 5 trials per group, Claude Opus 5.5:

| | With superpowers | Without | Ratio |
|---|---|---|---|
| Score (32-case acceptance suite) | 32/32 in 5 of 5 | 32/32 in 5 of 5 | same |
| Time per run | 267 s | 128 s | 2.1× |
| Turns | 34 | 9 | 3.8× |
| Cost per run | $1.49 | $0.54 | 2.8× |
| Tests the agent wrote | 33 | 26 | 1.3× |
| Design/plan documents | 2 | 0 | |
| Git commits | 6 | 1 | |
| All 5 required superpowers skills used | 5 of 5 | none available | |

- **Correctness is the same.** Every trial in every group scored 32/32. The task is too
  well specified to separate the arms on correctness: this test only shows the cost of
  the process, not whether the process helps on harder tasks.
- **Superpowers costs about 2× the time and 2.8× the money.** Every superpowers trial
  was slower and more expensive than every trial without it.
- **It adds process, not quality the suite can see.** With superpowers, the agent wrote
  a design document and a plan, committed in steps, and wrote somewhat more tests. In the main test, all code
  passed `go vet` and `gofmt` in both arms.
- **Claude Opus 4.8 shows the same pattern** (below): no gain in score, 1.6× the time,
  2.6× the cost.
- **Installed but not prompted, superpowers does nothing.** With the plain prompt
  (`prompts/default.md`), the agent never used a superpowers skill in 5 trials, and
  results matched the arm without it.

### Claude Opus 4.8

The same main test, repeated with `MODEL=claude-opus-4-8`. Medians from 5 trials per arm:

| | With superpowers | Without | Ratio |
|---|---|---|---|
| Score | 32/32 in 5 of 5 | 32/32 in 5 of 5 | same |
| Time per run | 816 s | 499 s | 1.6× |
| Turns | 59 | 11 | 5.4× |
| Cost per run | $4.72 | $1.80 | 2.6× |
| Tests the agent wrote | 23 | 22 | same |
| Design/plan documents | 2 | 0 | |
| Git commits | 7 | 1 | |
| All 5 required superpowers skills used | 5 of 5 | none available | |

Opus 4.8 was about 3× slower and 3× more expensive than Opus 5.5 in both arms. Unlike
Opus 5.5, it wrote no more tests with superpowers than without.

### All groups

Claude Code 2.1.341, superpowers 7.0.2, image `23911d41c81d`:

| Group | Model | Arm | Prompt | Trials | 32/32 | Median s | Median turns | Median $ | Median tests | All 5 sp skills |
|---|---|---|---|---|---|---|---|---|---|---|
| default-nosp-europa | opus-5-5 | nosp | default | 5 | 5/5 | 123 | 10 | 0.51 | 24 | 0/5 |
| default-sp-europa | opus-5-5 | sp | default | 5 | 5/5 | 125 | 10 | 0.56 | 28.5 | 0/5 |
| spifavail-nosp-europa | opus-5-5 | nosp | sp-if-available | 5 | 5/5 | 128 | 9 | 0.54 | 26 | 0/5 |
| spifavail-sp-europa | opus-5-5 | sp | sp-if-available | 5 | 5/5 | 267 | 34 | 1.49 | 33 | 5/5 |
| o48-spifavail-nosp-europa | opus-4-8 | nosp | sp-if-available | 5 | 5/5 | 499 | 11 | 1.80 | 22 | 0/5 |
| o48-spifavail-sp-europa | opus-4-8 | sp | sp-if-available | 5 | 5/5 | 816 | 59 | 4.72 | 23 | 5/5 |

Every trial, with the skills it used, is in [RESULTS.md](RESULTS.md). The raw data
(transcripts, test output, the code the agent wrote) is in [`results/`](results/).

The same test on a second machine, with the same image and setup, matched these
numbers (time and cost within about 6%), so only one machine's results are published.

### Compared with Olson's benchmark

| | [Olson](https://www.randalolson.com/2026/12/12/superpowers-plugin-coding-agent/) | This test |
|---|---|---|
| Agent and models | Codex: Sol, Terra, Luna | Claude Code: Opus 5.5, Opus 4.8 |
| Tasks | 42 real coding issues | 1 task, 5 trials per group |
| Solved, without → with superpowers | Sol 65.5% → 54.8%, Terra 56.0% → 53.6%, Luna 27.4% → 34.5% | 100% → 100% |
| Median cost with superpowers | Sol 2.9× ($0.75 → $2.19); higher for all three | Opus 5.5 2.8×, Opus 4.8 2.6× |
| Median time with superpowers | longer for all three | Opus 5.5 2.1×, Opus 4.8 1.6× |

- **Slower and more expensive: supported.** The cost increase here is close to the one
  Olson measured for Sol.
- **Worse results: not tested.** Every trial here got a perfect score, so this task is too
  easy to show a difference in either direction. That needs harder tasks that the agent
  sometimes fails.

The agents, models and tasks all differ, so compare the direction and rough size of the
effects, not the exact numbers.

### Caveats

- **5 trials per group.** Enough to see a 2× difference that held in every trial; not
  enough to detect small effects.
- **One task.** pngdec is small and exactly specified, and the agent solves it every
  time without help. A plugin built around design and planning may pay off on vaguer or
  larger tasks. This test can't show that.
- **The script was tidied for publication after the runs.** The procedure is the same;
  only option names changed (`--botbrig sp` became `--arm sp`) and saving the
  workspace moved into the script.
- **Cost** is Claude Code's own estimate (`total_cost_usd`), not a bill.
- **The prompt forces the full process.** That's what makes this a test of superpowers
  rather than of whether the agent chooses to use it. With the plain prompt it never
  did.

## How the test works

```mermaid
flowchart LR
    V[task/VISION.md] --> W[fresh git workspace]
    H[homes/sp or homes/nosp] -->|fresh copy| C
    W --> C[botbrig container<br/>pinned image<br/>claude -p PROMPT]
    C -->|code| B[go build in container]
    B --> S[32-case anchor suite<br/>on the host]
    S --> R[results/LABEL-HOST/N/]
    C -->|transcript| R
```

Each trial:

1. Creates a new git repository containing only `VISION.md`, the task specification.
2. Copies the arm's agent home (`homes/sp` or `homes/nosp`) to a fresh folder, so no
   history or memory carries between trials.
3. Runs `claude -p` headless inside a [botbrig](https://github.com/gherlein/botbrig)
   container, with the prompt from `prompts/`.
4. Builds the agent's code inside the container, then runs the frozen 32-case
   acceptance suite (`task/anchor/`) against the binary. The agent never sees the
   suite. Scoring isn't timed.
5. Saves the score, time, turns, cost, skills used, the full transcript and the code
   the agent wrote.

What is held equal between the arms:

| | Value |
|---|---|
| Image | `ghcr.io/gherlein/botbrig`, pinned by digest: Claude Code 2.1.341, Go 1.27.5 (image ID `23911d41c81d`) |
| Model | `claude-opus-5-5` (set with `MODEL=`) |
| Prompt | the same file for both arms |
| Skills | only the 3 Go skills in `skills-store/`, read-only |
| Agent home | `homes/nosp`: settings only. `homes/sp`: the same plus superpowers 7.0.2 |
| MCP servers | none (`--strict-mcp-config`) |
| Network | allowlist: the Anthropic API only |
| Permissions | `--dangerously-skip-permissions` (the container is the boundary) |

The only difference: `homes/sp` has the superpowers plugin. Each results folder records
its full setup in `host.json`. The script refuses to add trials to a label whose setup
has changed (a different image, prompt, model, plugin version or skills), so a group
never mixes setups.

The prompt in `prompts/sp-if-available.md` is the plain task prompt plus a section that
makes the five superpowers steps mandatory if the plugin is available (brainstorming,
writing a plan, executing it, test-driven development, verification before finishing),
and says to ignore the section otherwise. Where a skill says to ask the user, the agent
decides itself and writes the decision down, because no one is there to answer. Without
superpowers, the agent notes the skills are missing and works normally.

## Reproduce it

### Requirements

- **Linux** with rootless **podman**. botbrig is Linux-only.
- **[botbrig](https://github.com/gherlein/botbrig)** 0.5.0:
  ```sh
  brew tap gherlein/tap
  brew trust gherlein/tap
  brew install botbrig
  ```
  or from source: clone it, then `make install`.
- **Go** (1.26 or newer), **jq**, **python3**, **make** and **git** on the host. The
  acceptance suite runs on the host.
- **Claude Code logged in on the host.** botbrig copies your login into each container
  for the run (`host_login`) and deletes it afterwards. Runs use your subscription or
  API account.
- **The pngdec task**: `VISION.md`, `anchor/` and `scorer/`, at commit `d8338fe`.
  TODO: where to get it.

### Setup

```sh
git clone <this repo> pngdec-ab && cd pngdec-ab
# put the pngdec task at ./task (a checkout or a copy containing VISION.md, anchor/, scorer/)
./pngdec-ab.sh setup
```

`setup` checks the tools, pulls the pinned image and runs it once, and builds
`homes/sp`. It installs superpowers inside the container, so the plugin's recorded paths
match what the agent sees. It prints the versions it found, and warns if superpowers
isn't 7.0.2, the version these results used. A newer superpowers is a different test:
use new labels for it.

### Run

The published groups, 5 trials each. Run the arms alternately, so drift over time (API
load, model changes) affects both equally:

```sh
for n in 1 2 3 4 5; do
  ./pngdec-ab.sh run spifavail-sp   --arm sp   --prompt prompts/sp-if-available.md --trials $n
  ./pngdec-ab.sh run spifavail-nosp --arm nosp --prompt prompts/sp-if-available.md --trials $n
done
for n in 1 2 3 4 5; do
  ./pngdec-ab.sh run default-sp     --arm sp   --trials $n
  ./pngdec-ab.sh run default-nosp   --arm nosp --trials $n
done
```

`--trials $n` runs trials 1 to n and skips finished ones, so each pass of the loop adds
one trial per group, and rerunning a command resumes after an interruption. A trial
takes about 2 minutes without superpowers and 4–5 minutes with it. All 20 trials cost
about $15 on Opus 5.5.

Results go to `results/LABEL-HOSTNAME/`, so your runs never overwrite the published ones.

The Opus 4.8 groups (trials take 6–17 minutes each; about $33 for all 10):

```sh
for n in 1 2 3 4 5; do
  MODEL=claude-opus-4-8 ./pngdec-ab.sh run o48-spifavail-sp   --arm sp   --prompt prompts/sp-if-available.md --trials $n
  MODEL=claude-opus-4-8 ./pngdec-ab.sh run o48-spifavail-nosp --arm nosp --prompt prompts/sp-if-available.md --trials $n
done
```

For any other model, set `MODEL` and use new labels.

### Read the results

```sh
./pngdec-ab.sh summary            # one line per group, medians
./pngdec-ab.sh report             # Markdown: summary table, then every trial
```

`sp_all5` / "All 5 sp skills" counts trials that used all five required superpowers
skills. A superpowers trial below 5/5 didn't follow the full process: look at its
transcript before counting it.

Each trial folder, `results/LABEL-HOST/N/`, contains:

| File | Contents |
|---|---|
| `trial.json` | score, seconds, turns, cost, model, skills invoked |
| `transcript.jsonl` | the complete Claude Code session (`stream-json`) |
| `anchor.json` | the acceptance suite's `go test -json` output |
| `workspace/` | the code and documents the agent wrote (text files, no `.git`) |
| `commits.txt` | the agent's git commits |
| `files.txt` | files changed, as `git diff --stat` |
| `claude.err`, `build.err` | botbrig and build output |
| `botbrig.json` | the container config the trial ran with |

`host.json` in each group folder records the setup: image ID, Claude Code and Go
versions, model, prompt hash, plugins, skills hash and task commit.

## Troubleshooting

These came up while running the test:

| Symptom | Cause and fix |
|---|---|
| `crun: unknown version specified` | podman is newer than the crun it uses, e.g. Homebrew podman with the system crun. Point podman at a matching crun in `~/.config/containers/containers.conf`: `[engine.runtimes]` `crun = ["/home/linuxbrew/.linuxbrew/bin/crun"]`. |
| `failed to reexec: Permission denied` | Rootless podman was started from a directory on a network mount. The script works from `WORK_ROOT` on local disk; for your own podman commands, `cd ~` first. |
| `cp: preserving permissions ... Operation not supported` | Copying from an NFS mount with `cp -a`. The script uses plain copies; keep `WORK_ROOT` on local disk. |
| Image pull: `unauthorized` or `denied` | Log in to ghcr.io with a token that has `read:packages`, then `podman logout ghcr.io` afterwards: the login is stored in plain text until then. |
| A trial stops in a terminal (state `T`) | A `podman run -i` reading the terminal from a background process group. The script feeds botbrig `/dev/null`; do the same in your own wrappers. |

## Files

| Path | What |
|---|---|
| `pngdec-ab.sh` | the harness: `setup`, `run`, `summary`, `report` |
| `prompts/default.md` | the plain task prompt |
| `prompts/sp-if-available.md` | the task prompt plus the required superpowers steps |
| `botbrig/base.json` | container config: pinned image, network allowlist, skills |
| `botbrig/install-sp.json` | config `setup` uses to install superpowers |
| `homes/nosp/` | the agent home without plugins (`homes/sp` is built by `setup`) |
| `skills-store/` | the 3 Go skills both arms get, from [gherlein/go-skills](https://github.com/gherlein/go-skills) |
| `results/` | the published runs |
| `RESULTS.md` | every trial, generated by `./pngdec-ab.sh report` |
| `task/` | the pngdec task (not included; see Requirements) |

The agent's git email in three transcripts was replaced with `REDACTED@example.com`.

## Write-ups

I wrote about this on my blog:

- [Superpowers Coding Skills Considered Harmful?](https://blog.herlein.com/post/superpowers-claude-code-ab-test/)

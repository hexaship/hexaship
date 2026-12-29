# Repo check

`hexaship doctor --repo`, run inside your checkout, says what keeps a change in this repo from being proven, most important first:

1. the tests do not run, or the test command finds none;
2. there is no test command;
3. no check runs on pull requests into the main branch, or the checks do not run the tests (read from `.github/workflows` and the 5 pull requests merged last, looked for among the 30 newest);
4. the main branch merges without a review;
5. a web app that is not opened in a browser, or has no browser test of its own;
6. the tests are slow (over half of what a check run allows: 10 minutes, or `box.timeout_minutes` when that is less), or, with `--twice`, flaky;
7. a package manifest with no lockfile;
8. what [OpenSSF Scorecard](https://github.com/ossf/scorecard) says of the repo on GitHub, one finding a check, in this order: Dangerous-Workflow, Token-Permissions, Branch-Protection, Code-Review, CI-Tests, Pinned-Dependencies, Binary-Artifacts;
9. up to two more things an agent found, each with the file and line that show it.

`✓` is fine, `!` needs a look or could not be told, `x` is broken. What could not be read is shown as such, never as fine. The command exits 0 whenever the check ran, whatever it found: read `status` in `--json`. It exits 1 when it could not run or was stopped, and 2 when it was asked wrong.

A workflow counts when it runs on `pull_request` and its `branches` or `branches-ignore` filter lets in a pull request into the main branch. `pull_request_target` is not counted: it runs what the main branch has, not the change.

- It reads the main branch and GitHub only, never a pull request or a job's copy. The check settings are the ones jobs use ([settings](settings.md#check-settings-of-a-repo)).
- The tests run once in the same kind of container a job's checks use. `--quick` skips them; `--twice` runs passing tests a second time.
- One repo check runs at a time, and it takes one of the job slots (`jobs.max_running`). With every slot taken it waits two minutes, then reports what needs no container and says the rest was not run. `hexaship stop --all` stops it.
- A check takes at most 25 minutes; the last 5 are kept for the agent.
- One agent (claude) then reads the main branch in a container that only lets it read, to explain what was measured. It cannot change or remove a finding. Without it you still get the findings.
- The agent is sent the findings without this computer's folders: a settings file saved here goes by its name.
- A Scorecard score of 10 is fine and less needs a look; less than 10 for Dangerous-Workflow is broken. A check with nothing to score, for one of the reasons Scorecard is known to give for that (no workflows, say), is a note, not a finding; any other check without a score could not be told. Where Scorecard and Hexaship look at the same thing, both are shown: ours says whether your tests run on pull requests, Scorecard measures what its page says it measures.
- `--json` gives `{id, rank, status, fact, why, fix, evidence, source, standard}` for each finding; `source` is `hexaship`, `scorecard` or `agent`. Over MCP it is the `doctor` tool with `repo: true`.

## Scorecard runs on your computer

The first repo check downloads Scorecard 5.7.0 (about 30 MB; Apache-2.0, by the OpenSSF) from its GitHub release into `~/.hexaship/tools/scorecard-5.7.0/`. Hexaship carries the sha256 of the release and of the program in it: a download that does not match is not kept, and the saved program is checked again before every run.

Know what you are running:

- It gets your full `gh` sign-in token (`gh auth token`). That token is usually able to write to every repo you can, and is not limited to one repo or an hour. It is put only in Scorecard's environment.
- It runs as you, on this computer, not in a box. Like `gh` and `git` it could read your files, `~/.hexaship`, `~/.config/gh` and `~/.ssh` included. Starting it in an empty folder does not stop that.
- Hexaship trusts the pinned OpenSSF release the way it trusts `gh` and `git`. The pin proves which release runs, not what it does.
- It reads repo content that anyone who can merge to the default branch can shape.

`doctor --repo` is the only command that runs it. If you do not want this, run `hexaship doctor --repo --no-scorecard` (you get the rest, and a note that Scorecard was not run), or skip `doctor --repo`.

The download and the run each get up to 3 minutes. It reads GitHub and needs no job slot, so `--quick` runs it too. Of this computer's environment it gets `PATH` and, if set, `HTTPS_PROXY`, `HTTP_PROXY`, `NO_PROXY` (and their lowercase forms), `SSL_CERT_FILE` and `SSL_CERT_DIR`. When it cannot run (no download, another kind of computer, a wrong hash, out of time) one finding says why.

## Where each finding comes from

| Finding id | Source and standard | Link |
|---|---|---|
| `tests`, `test_command`, `flaky_tests` | Hexaship; DORA capability: test automation | [dora.dev](https://dora.dev/capabilities/test-automation/) |
| `ci`, `slow_tests` | Hexaship; DORA capability: continuous integration | [dora.dev](https://dora.dev/capabilities/continuous-integration/) |
| `review_rule` | Hexaship; DORA code review practice, close to Scorecard Code-Review and Branch-Protection | [dora.dev](https://dora.dev/capabilities/streamlining-change-approval/) |
| `browser_check`, `lockfile` | Hexaship's own | |
| `extra_1`, `extra_2` | the agent; no standard (`standard` is `""`) | |
| `scorecard_dangerous_workflow` | Scorecard Dangerous-Workflow | [checks.md](https://github.com/ossf/scorecard/blob/v5.7.0/docs/checks.md#dangerous-workflow) |
| `scorecard_token_permissions` | Scorecard Token-Permissions | [checks.md](https://github.com/ossf/scorecard/blob/v5.7.0/docs/checks.md#token-permissions) |
| `scorecard_branch_protection` | Scorecard Branch-Protection | [checks.md](https://github.com/ossf/scorecard/blob/v5.7.0/docs/checks.md#branch-protection) |
| `scorecard_code_review` | Scorecard Code-Review | [checks.md](https://github.com/ossf/scorecard/blob/v5.7.0/docs/checks.md#code-review) |
| `scorecard_ci_tests` | Scorecard CI-Tests | [checks.md](https://github.com/ossf/scorecard/blob/v5.7.0/docs/checks.md#ci-tests) |
| `scorecard_pinned_dependencies` | Scorecard Pinned-Dependencies | [checks.md](https://github.com/ossf/scorecard/blob/v5.7.0/docs/checks.md#pinned-dependencies) |
| `scorecard_binary_artifacts` | Scorecard Binary-Artifacts | [checks.md](https://github.com/ossf/scorecard/blob/v5.7.0/docs/checks.md#binary-artifacts) |
| `scorecard` | Scorecard could not run | [OpenSSF Scorecard](https://github.com/ossf/scorecard) |

## Turn findings into issues

`hexaship doctor --repo --suggest` (or `--suggest 5`) writes the top 3 things to fix as a plan of GitHub issues and shows every word of it. An issue's instruction is what was measured; what the agent wrote, and what is quoted from Scorecard and the repo, is under its own heading, to be checked before building. What only the agent noticed is left out unless you add `--suggest-extras`. Nothing is created until your yes, by the same rule as [`hexaship plan`](quickstart.md): at a terminal you are asked, and an agent must run `hexaship plan approve <id> --said "<your words>"`. Each issue can then be built as a normal job. What only a repo admin can change (the review rule, required checks) becomes an issue with the steps; Hexaship never changes repo settings.

# Get help

Report a problem as an issue: https://github.com/hexaship/hexaship/issues

The repo is public: anyone can read an issue, so read it before you post.

## What to attach

Say what you did, what you expected and what happened. Then collect this, from inside your repo's checkout, with the job's id from `hexaship status`:

```sh
mkdir -p ~/hexaship-report && cd <your checkout>
hexaship version > ~/hexaship-report/version.txt
git -C ~/.local/share/hexaship/src log -1 --format='%h %cd' --date=short >> ~/hexaship-report/version.txt
hexaship doctor --json > ~/hexaship-report/doctor.json
hexaship show <id> > ~/hexaship-report/job.txt
cp ~/.hexaship/logs/<id>.log ~/hexaship-report/
```

No job? Skip the last two. `hexaship version` names the commit; a build installed before it did prints `0.1.0-dev` alone, which is what the `git` line is for. For a hand install, use `~/hexaship` in that line. If you set `HEXASHIP_HOME`, the log is in `$HEXASHIP_HOME/logs/`, not `~/.hexaship/logs/`.

| File | Holds |
|---|---|
| `version.txt` | The version, and the commit it was built from. |
| `doctor.json` | Which tools work, with error text for those that do not; the GitHub login in use and the repo's name (with your own login, your GitHub user name too); where the Claude token file is (not the token). With Approve for me on, the words you typed. |
| `job.txt` | Your request and answers, the plan, review findings, history and decisions. It quotes your code. |
| `<id>.log` | What the background worker for the job printed. |

## Check before you post

**The log and `job.txt` are scrubbed of known token shapes, not of every secret. Still read them before you post.** Hexaship writes `[removed]` in place of GitHub tokens, JWTs, private key blocks, `sk-ant-`, `sk-`, Slack (`xox?-`) and AWS (`AKIA`) keys, a user and password inside a link, your saved Claude token and the GitHub App's token. The scrubbing happens as the job log is written and as `hexaship show` prints.

Still not scrubbed:

- `doctor.json`.
- Older entries: what an earlier version wrote to the log stays there, and jobs it stored are cleaned by `show` but not by `status`, `inbox` or the dashboard.
- Crash (panic) traces in the log.
- A token put into a link as the user name alone (`https://TOKEN@host`), unless it has one of the shapes above.

Search all of it:

```sh
grep -rnE 'sk-ant-|sk-[A-Za-z0-9_-]{20,}|xox[a-z]-|gh[pousr]_[A-Za-z0-9]{6,}|github_pat_|eyJ[A-Za-z0-9_-]{8,}\.|AKIA[0-9A-Z]{8,}|PRIVATE KEY' ~/hexaship-report
```

Delete any match. No match does not prove they are clean, so read them too, for passwords, test values, customer data and names you do not want to share.

Never attach the `~/.hexaship` folder (or your `HEXASHIP_HOME` folder) or anything else from it. It holds your Claude token and may hold the GitHub App key.

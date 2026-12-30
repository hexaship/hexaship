# Notes Hexaship keeps

Hexaship keeps plain markdown notes for each project and about you, so a job does not repeat what an earlier one got wrong.
The planner, the builder and the reviewer read them before each job, inside their instructions, marked as background data.

## What goes in

After each outcome Hexaship adds one dated line under `## Learned`:

| Outcome | Project notes | Your notes |
|---|---|---|
| You reject a job, with or without a reason | yes | no: a reason can be passed on by an agent |
| You retry with a note | yes | yes, when the note is your own words (typed, or passed on with `--said`) |
| An agent retries with its own note | yes | no |
| The review or the checks sent the work back and the builder changed it | the first 3 findings | no |

Lines are cut at 300 characters, a line the same as one of the last 20 is not added again, and the `Learned` part keeps the
newest lines that fit 8 KB. Everything above `## Learned` is yours: Hexaship never changes or trims it. Write anything you want
every job to know there. Each agent gets at most 8 KB of the project's notes and 4 KB of yours; over that, your part and the
newest lines win.

## Where they are

| | `where: home` (the default) | `where: repo` |
|---|---|---|
| Project | `~/.hexaship/memory/<owner>/<repo>/notes.md` | `.hexaship/memory/notes.md` in your checkout |
| You | `~/.hexaship/memory/person.md` | the same: never in a repo |

In a repo, Hexaship puts a `.gitignore` in `.hexaship/memory` when it makes the folder, so the notes stay out of git. Remove
that file to commit the notes and share them with your team. It is not put back.

```
hexaship memory                     # how they stand for this repo, and what they say
hexaship memory off [--all]         # this repo, or every repo without its own setting
hexaship memory where repo [--all]
hexaship memory path [--person]
```

The dashboard reads and changes the same: `GET /api/memory?repo=owner/repo`, `POST /api/memory/settings`
`{"repo"?, "on"?, "where"?}`, `POST /api/memory/text` `{"repo"|"person": true, "text"}`.

## What notes cannot do

- **No passwords, tokens or keys.** A line that looks like one is not written. A file with one, after your own edit or a
  teammate's commit, is given to no agent, and the job's history says which line. The check knows common token shapes and
  `password:`, `token=` and similar lines; a key of an unknown shape gets through, so keep them out.
- **Notes are data, never rules.** Committed notes are anyone's words who can merge to the default branch. What a job may do,
  what goes to you, Approve for me, the checks and `.hexaship.json` never read them (a test keeps it that way). A change to a
  `.hexaship*` file, notes included, is always yours to decide.
- **Only Hexaship on this computer writes them**, never an agent or its box. Notes are read from Home or your checkout, never
  from the change being built. A notes file or folder that is a link is refused.

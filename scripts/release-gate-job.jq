# What scripts/release-gate.sh asks of `hexaship show <id> --json` for a job of its live step, run with --arg tool claude or
# codex. It prints one line for each thing that is missing; no output means the job passed.
# internal/cli/releasegate_test.go runs it on what the command really prints.
# The receipt marks a reviewer of the builder's own tool with a closing note in brackets, whatever its wording.
def named: (. // "") | sub(" \\((the )?same tool[^()]*\\)$"; "");

(.receipt // {}) as $r
| ($r.builder | named) as $builder
| ($r.reviewer | named) as $reviewer
| [
    if .state != "needs_you" or .need != "approval"
    then "the job does not wait for approval (state \(.state), need \(.need // "none"))" else empty end,
    # "moved": the pull request is at another version. "unknown": GitHub could not be read, so nobody knows. Its checks still
    # running or failed (pending, failed) is not asked about: the gate does not count the live repo's own.
    if .checks == "moved" or .checks == "unknown"
    then "the pull request is not confirmed to be at the version that was built and reviewed (checks \(.checks))" else empty end,
    if .builder != $tool then "the job's builder is \(.builder), not \($tool)" else empty end,
    if (.pr // 0) <= 0 or (.pr_url // "") == "" then "there is no pull request" else empty end,
    if (.head // "") == "" or $r.head != .head then "there is no receipt for the job's version" else empty end,
    if any($r.checks[]?; .name == "the build" and .status == "passed") | not then "the build did not pass" else empty end,
    if any($r.checks[]?; .status != "passed") then "a check failed" else empty end,
    if any($r.not_checked[]?; startswith("NOT TESTED")) then "a check that is set up did not run" else empty end,
    if $r.review != "passed" then "the review did not pass (\($r.review // "none ran"))" else empty end,
    if $builder | startswith($tool + " (") | not then "the receipt's builder is not \($tool)" else empty end,
    if $reviewer | test("^(claude|codex) \\(") | not then "no reviewer is named"
    elif $reviewer == $builder then "the reviewer is the builder, \($reviewer)"
    elif $reviewer | startswith($tool + " (") then "the reviewer is the same tool as the builder, \($reviewer)" else empty end,
    if any(.open_findings[]?; .severity == "error") then "a blocking finding is open" else empty end
  ]
| .[]

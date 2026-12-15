# Workflow: the gates and the commands that clear them

`idea inbox` lists what is waiting and prints the command for each item. This page is what those
commands mean. Run `idea status` first to see the stage.

## The loop

1. `idea new "<idea>"` frames the idea, researches it, and drafts a PRD that an adversarial
   reviewer checks.
2. The PRD is approved, then the execution plan is drafted, reviewed and approved.
3. Each plan task runs in a coding agent and produces a **change set** (`CHG-n`), which is reviewed
   before it is applied.
4. The verification gate checks every requirement has passing evidence.
5. The finished branch is released (merged, or opened as a pull request).

With autopilot on (the default inside a git repository with a commit), steps 2, 3 and 5 are driven
for you and it stops only at a hard stop or a cap. Without it, `idea run` stops at each human step.

## Questions and decisions

```sh
idea inbox --kind decisions        # open decisions, with numbered options
idea inbox --kind questions        # open questions
idea resolve <id> "<answer>"       # answer a question, or give a decision an option number or text
idea resolve --accept-all          # take every open decision's own recommendation
idea resolve <id> --reopen         # reopen a decision
```

A question marked `[NEEDS CLARIFICATION]` blocks approval until it is answered.

## Approve or reject the PRD and the plan

```sh
idea show prd                      # read it first
idea approve PRD                   # accept the PRD as it stands
idea reject PRD --note "<what to change>"
idea show plan
idea approve PLAN
idea reject PLAN --note "<what to change>"
```

## Review a change set

```sh
idea show change CHG-1 --diff      # the change set and its (redacted) diff
idea inbox --kind reviews          # the reviewer's findings
idea approve CHG-1                 # approve; add --apply to also write it to the working tree
idea approve CHG-1 --accept-findings   # sign off open findings and approve (deny-coded ones still refuse)
idea reject CHG-1 --changes --note "<what to change>"   # request changes
idea review CHG-1 rerun            # re-run an adversarial review that never completed
idea revert CHG-1                  # roll an applied change set back
```

`approve` is refused while the review never completed (use `idea review CHG-1 rerun`) or blocking
findings are open. Approving does not apply anything unless `--apply` is given or autopilot applies
it.

## Verify

```sh
idea gaps                          # what is missing or stale, each with the command that closes it
idea gaps --fail-on high           # exit 5 when a gap at or above that severity exists
idea verify REQ-1 --pass --note "<how you checked>"   # record evidence: the human's word
```

Running `idea run` also runs the verification gate; exit code 5 from `idea verify` means
requirements are still unverified. Never record `--pass` for something you did not observe.

## Release

```sh
idea release show                  # the run report
idea release approve               # merge idea/<slug> into the branch the run started from
idea release approve --pr          # push it and open a pull request instead
idea release discard               # delete the release branch (refused while unmerged)
```

## Stuck or failed

```sh
idea status                        # where it is, and why it stopped
idea watch --log                   # the full daemon log text
idea run --retry                   # re-run the phase that failed (--model <provider/model> to retry elsewhere)
idea cancel                        # interrupt what is running
idea budget                        # the spend cap, when a run stopped on it
```

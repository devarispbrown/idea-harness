# Exit codes

Every `idea` command exits with a code from this table; `--json` commands also print an error
object with a stable `kind`. Branch on the code, then run the command in the last column.

| Code | Kind | Meaning | Next step |
| --- | --- | --- | --- |
| 0 | success | it worked | continue |
| 1 | error | a failure not classified below, including a daemon-side 500 and a client timeout | read the message; `idea doctor` |
| 2 | usage | the command line was wrong: unknown command or flag, missing argument | `idea help`; `idea help <command>` |
| 3 | not_found | a reference named nothing: initiative, change set, decision, question, artifact | `idea status`; `idea show change`; `idea inbox` |
| 4 | conflict | valid request, but the current state does not allow it | `idea status` shows where it is; `idea run` names the move |
| 5 | gate_unmet | a gate is not met, or the run parked on something a person decides | `idea inbox`; `idea verify`; `idea gaps` |
| 6 | daemon_unavailable | the daemon could not be reached or started | `idea daemon status`; `idea logs`; `idea doctor` |
| 7 | unauthorized | the daemon rejected this CLI's token or origin | `idea daemon stop`, then retry |
| 8 | config_invalid | `harness.yaml` is invalid, or no model or key is configured | `idea config validate` |
| 9 | run_failed | work the daemon ran failed or was cancelled (model errors surface here) | `idea status`; `idea watch --log`; `idea run --retry` |

Code 5 from `idea run` or `idea new --autopilot` is not a crash: the run reached a point that needs
a person (a change set waiting for review, a hard stop). Read `idea inbox`, resolve it, and run
`idea run` again.

The authoritative table is in the CLI reference, `docs/cli.md` of the idea-harness repository, and
is generated from the code; a test keeps this copy in step with it.

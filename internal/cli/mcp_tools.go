package cli

import "github.com/devarispbrown/idea-harness/internal/mcp"

// ---------- the tool table ----------

// Every description follows one shape, because a model picks a tool from its
// description alone: what it does, "Use when" it is the right tool (and which
// neighbour is the right one otherwise), and "Returns" what comes back. The
// MCP eval (TestMCPToolDescriptionsAreComplete) holds that shape.

// mcpToolTable is every tool, in the order tools/list reports them. The tier
// decides which ones a given server exposes; the handlers take it so a hint
// can name a tool only when this server actually offers it. Every handler's
// errors are finished with a next step (withActionableErrors).
func mcpToolTable(tier mcpTier) []mcpToolDef {
	return withActionableErrors(mcpToolDefs(tier), tier)
}

func mcpToolDefs(tier mcpTier) []mcpToolDef {
	return []mcpToolDef{
		{tier: mcpTierRead, Tool: mcp.Tool{
			Name: "list_initiatives", Title: "List initiatives",
			Description: "List this project's initiatives (oldest first) with id, title and status. " +
				"Use when you need an initiative id to pass as `initiative` to another tool, or to see what exists; to see where ONE initiative stands use status. " +
				"Returns one line per initiative; the last one is the default every other tool uses when `initiative` is omitted. Structured: {initiatives: [{id, title, status, failure_reason?}]}.",
			InputSchema: mcpObject(map[string]any{}), Annotations: annRead,
			Handler: mcpHandler(func(mcpArgs) (mcp.Result, error) { return mcpListInitiatives() }),
		}},
		{tier: mcpTierRead, Tool: mcp.Tool{
			Name: "status", Title: "Initiative status",
			Description: "One initiative's status, requirement/decision/question counts, the daemon's recommended next move and the next workflow action. " +
				"Use when starting work, or after any change, to learn where the initiative stands; start here. next_step answers only 'what moves it forward'. " +
				"Returns a short text block (title, status, counts, `next action`, `recommended`). Structured: {initiative, counts, next, guidance}.",
			InputSchema: mcpObject(map[string]any{"initiative": mcpInitiativeProp}), Annotations: annRead,
			Handler: mcpHandler(mcpStatus),
		}},
		{tier: mcpTierRead, Tool: mcp.Tool{
			Name: "next_step", Title: "Next step",
			Description: "What the initiative is waiting on next (the same answer `idea run` acts on), with the tool or command that moves it. Reads only; it never runs the step. " +
				"Use when you know the initiative and want to know what to do next (review a change set, answer a question, wait for an operation). " +
				"Returns `next: <action>` and a one-sentence hint naming the tool to call or the command a person runs. Structured: {initiative_id, action, failure_reason, hint}.",
			InputSchema: mcpObject(map[string]any{"initiative": mcpInitiativeProp}), Annotations: annRead,
			Handler: mcpHandler(func(a mcpArgs) (mcp.Result, error) { return mcpNextStep(a, tier) }),
		}},
		{tier: mcpTierRead, Tool: mcp.Tool{
			Name: "show_prd", Title: "Show PRD or another artifact",
			Description: "The latest PRD as markdown -- or, with `kind`, another artifact such as the execution plan (kind \"execution_plan\") or threat model (\"threat_model\"). " +
				"Use when you need the product requirements or another generated document to read before judging or implementing; for tasks use list_tasks instead. " +
				"Returns the markdown (concise caps it at 64 KiB, detailed at 256 KiB, and says so when it cuts; the whole body is the resource_uri in structured output). Structured: {initiative_id, artifact_id, kind, version, status, resource_uri, truncated}.",
			InputSchema: mcpObject(map[string]any{
				"kind":            mcpString("Artifact kind, one of prd, execution_plan, technical_design, design_spec, verification_plan, threat_model, idea_brief, research_brief. Defaults to prd. Example: \"execution_plan\"."),
				"initiative":      mcpInitiativeProp,
				"response_format": mcpFormatProp,
			}), Annotations: annRead,
			Handler: mcpHandler(mcpShowArtifact),
		}},
		{tier: mcpTierRead, Tool: mcp.Tool{
			Name: "list_tasks", Title: "List plan tasks",
			Description: "The execution plan's tasks in order, with code, title, priority and status. " +
				"Use when you need the work breakdown, or a TASK-n code to pass to why/impact/trace; for the plan's prose use show_prd with kind \"execution_plan\". " +
				"Returns one line per task. Structured concise: {tasks: [{id, code, title, status, priority}]}; detailed adds statement, requirement_ids, depends_on, env_vars. Pages at 50 by default; the result says the next offset.",
			InputSchema: mcpObject(withPaging(map[string]any{"initiative": mcpInitiativeProp})), Annotations: annRead,
			Handler: mcpHandler(mcpListTasks),
		}},
		{tier: mcpTierRead, Tool: mcp.Tool{
			Name: "list_findings", Title: "List review findings",
			Description: "The adversarial reviewer's open findings on the PRD, plan and change sets, with severity and recommendation. " +
				"Use when deciding whether to approve something, or why a review was refused or did not converge; read it before review_change_set. " +
				"Returns one entry per finding (`[severity] finding`, with the recommendation). Structured concise: {findings: [{id, severity, finding, recommendation, disposition, code, secret_kind, secret_overridable}]}; detailed adds confidence and category. Pages at 50 by default.",
			InputSchema: mcpObject(withPaging(map[string]any{"initiative": mcpInitiativeProp})), Annotations: annRead,
			Handler: mcpHandler(mcpListFindings),
		}},
		{tier: mcpTierRead, Tool: mcp.Tool{
			Name: "list_questions", Title: "List questions",
			Description: "The initiative's open and answered questions, each with the short ref answer_question accepts. " +
				"Use when the initiative waits on human input, or before answer_question to get a valid `question` ref. " +
				"Returns `<ref> [status] question` per line. Structured: {questions: [{id, ref, status, question, ...}]}.",
			InputSchema: mcpObject(map[string]any{"initiative": mcpInitiativeProp}), Annotations: annRead,
			Handler: mcpHandler(mcpListQuestions),
		}},
		{tier: mcpTierRead, Tool: mcp.Tool{
			Name: "list_decisions", Title: "List decisions",
			Description: "The initiative's decisions with status, recommendation and numbered options. " +
				"Use when the initiative waits on a decision, or before resolve_decision to get a valid code and option number. " +
				"Returns `DEC-n [status] question` with `1. option` lines and the recommendation. Structured: {decisions: [{id, code, question, options, status, recommendation}]}.",
			InputSchema: mcpObject(map[string]any{"initiative": mcpInitiativeProp}), Annotations: annRead,
			Handler: mcpHandler(mcpListDecisions),
		}},
		{tier: mcpTierRead, Tool: mcp.Tool{
			Name: "why", Title: "Why (provenance)",
			Description: "The provenance chain of a requirement, task, decision, artifact, assertion or context doc: what it was derived from. " +
				"Use when asking 'where did this come from / why does this exist'; for what depends on it use impact, for both use trace. " +
				"Returns `from —edge→ to` lines. Structured: {why: [{from_label, edge_type, to_label, ...}]}.",
			InputSchema: mcpGraphSchema(), Annotations: annRead,
			Handler: mcpHandler(func(a mcpArgs) (mcp.Result, error) { return mcpTrace("why", a) }),
		}},
		{tier: mcpTierRead, Tool: mcp.Tool{
			Name: "impact", Title: "Impact (dependents)",
			Description: "What depends on a node, and whether each dependent is stale relative to it. " +
				"Use when about to change a requirement, decision or artifact and you need to know what it would invalidate; for provenance use why. " +
				"Returns `dependent [fresh|stale] via edge` lines. Structured: {impact: [{from_label, staleness, edge_type, ...}]}.",
			InputSchema: mcpGraphSchema(), Annotations: annRead,
			Handler: mcpHandler(func(a mcpArgs) (mcp.Result, error) { return mcpTrace("impact", a) }),
		}},
		{tier: mcpTierRead, Tool: mcp.Tool{
			Name: "trace", Title: "Trace",
			Description: "Both directions at once: a node's provenance (why) and its dependents (impact). " +
				"Use when you want the full picture around one node in a single call; use why or impact alone for a smaller answer. " +
				"Returns the why lines then the impact lines. Structured: {why, impact}.",
			InputSchema: mcpGraphSchema(), Annotations: annRead,
			Handler: mcpHandler(func(a mcpArgs) (mcp.Result, error) { return mcpTrace("trace", a) }),
		}},
		{tier: mcpTierRead, Tool: mcp.Tool{
			Name: "gaps", Title: "Product Graph gaps",
			Description: "What the Product Graph is missing or no longer holds, most severe first: requirements with no task or no applied change set, acceptance criteria with no evidence, failed or stale evidence, unvalidated assumptions, invalidated decisions, orphans, stale artifacts, and the outcome chain (objectives, metrics, drift). Deterministic, no model call. " +
				"Use when asking 'what is left / what is wrong / what should I do next across the whole initiative'; narrow with `kind`. " +
				"Returns one entry per gap (`[severity] kind CODE: why` and `→ the command that closes it`). Structured concise: {gaps: [{kind, severity, why, next, nodes: [{type, code}]}], summary}; detailed adds node ids and labels, state and dependents. Pages at 50 by default.",
			InputSchema: mcpObject(withPaging(map[string]any{
				"kind":       mcpString("Comma-separated gap kinds to keep, e.g. \"unverified_requirement,invalidated_decision\". Defaults to every kind."),
				"initiative": mcpInitiativeProp,
			})), Annotations: annRead,
			Handler: mcpHandler(mcpGaps),
		}},
		{tier: mcpTierRead, Tool: mcp.Tool{
			Name: "changed", Title: "What changed",
			Description: "The initiative's timeline in plain language: what happened since it started, newest last. " +
				"Use when you rejoin an initiative and need to know what happened while you were away. " +
				"Returns the most recent entries (50 by default; `limit` up to 200) as `time  title — detail`, and says how many earlier ones were left out. Structured: {entries: [{at, kind, title, detail}], omitted_earlier}.",
			InputSchema: mcpObject(map[string]any{
				"initiative": mcpInitiativeProp,
				"limit":      mcpLimitProp,
			}), Annotations: annRead,
			Handler: mcpHandler(mcpChanged),
		}},
		{tier: mcpTierRead, Tool: mcp.Tool{
			Name: "list_change_sets", Title: "List change sets",
			Description: "The initiative's change sets (CHG-n) with their review/apply state. " +
				"Use when you need a change set id for show_change_set / review_change_set / apply_change_set, or to see which await review. " +
				"Returns `CHG-n  <state label>` per line; the label tells 'awaiting approval' from 'review never completed'. Structured concise: {change_sets: [{id, human_id, status, label, task_id}]}; detailed adds digests, commit SHA, agent output and timestamps. Pages at 50 by default.",
			InputSchema: mcpObject(withPaging(map[string]any{"initiative": mcpInitiativeProp})), Annotations: annRead,
			Handler: mcpHandler(mcpListChangeSets),
		}},
		{tier: mcpTierRead, Tool: mcp.Tool{
			Name: "show_change_set", Title: "Show change set and diff",
			Description: "One change set's record and its diff (unified patch, secrets redacted). " +
				"Use when you must read what a coding agent changed before review_change_set; list_change_sets first if you do not have the id. " +
				"Returns the header line then the patch: concise cuts the patch at 16 KiB, detailed at 100 KiB, and says so with how to fetch more. Structured: {change_set, label, files, total_files, truncated, patch_truncated}.",
			InputSchema: mcpObject(map[string]any{
				"change_set":      mcpString("Change set human id such as \"CHG-1\" (as list_change_sets shows it), or its raw id."),
				"response_format": mcpFormatProp,
			}, "change_set"),
			Annotations: annRead,
			Handler:     mcpHandler(mcpShowChangeSet),
		}},
		{tier: mcpTierRead, Tool: mcp.Tool{
			Name: "get_operation", Title: "Get operation",
			Description: "The state of a background operation: running, succeeded, failed or cancelled, with its stage and any error. " +
				"Use when new_initiative, review_change_set (rerun), apply_change_set or revert_change_set returned an operation_id; poll it until it is no longer running. " +
				"Returns `operation <id> (<type>): <status>`. Structured: the operation record.",
			InputSchema: mcpObject(map[string]any{"operation_id": mcpString("The operation_id another tool returned, e.g. \"op-3f2a\".")}, "operation_id"),
			Annotations: annRead,
			Handler:     mcpHandler(mcpGetOperation),
		}},

		{tier: mcpTierRead, Tool: mcp.Tool{
			Name: "list_objectives", Title: "List objectives",
			Description: "The initiative's objectives (OBJ-n): the outcome each states, how many requirements serve it and how many metrics measure it. " +
				"Use when checking whether the work serves a stated outcome (needs `experimental.outcomes`); for measured values use list_metrics. " +
				"Returns `OBJ-n [status] statement (counts)` per line. Structured: {objectives: [...]}.",
			InputSchema: mcpObject(map[string]any{"initiative": mcpInitiativeProp}), Annotations: annRead,
			Handler: mcpHandler(mcpListObjectives),
		}},
		{tier: mcpTierRead, Tool: mcp.Tool{
			Name: "list_metrics", Title: "List outcome metrics with drift",
			Description: "The initiative's outcome metrics (MET-n) with their deterministic drift (on_track, off_track, regressed, stale, no_data) and the reasons, plus requirements that are verified but whose objective is failing. " +
				"Use when asking whether shipped work moved its outcome, or before record_metric to get a valid metric code (needs `experimental.outcomes`). " +
				"Returns `MET-n name (OBJ) [drift] detail` per metric. Structured: {metrics, requirement_drift, gaps, summary}.",
			InputSchema: mcpObject(map[string]any{"initiative": mcpInitiativeProp}), Annotations: annRead,
			Handler: mcpHandler(mcpListMetrics),
		}},

		{tier: mcpTierJudgment, Tool: mcp.Tool{
			Name: "new_initiative", Title: "Start a new initiative",
			Description: "Create an initiative from an idea and start its workflow (framing, research, a reviewed PRD). Calls the configured model provider and spends its budget. " +
				"Use when the human asked to start new work; check list_initiatives first so you do not duplicate one. " +
				"Returns at once with an initiative_id and an operation_id; poll get_operation or status. Structured: {initiative_id, operation_id}.",
			InputSchema: mcpObject(map[string]any{
				"idea": mcpString("The idea, in a sentence or a paragraph. Example: \"Bill customers by metered API usage instead of flat seats\"."),
				"from": mcpString("Optional: an initiative id from list_initiatives; its live requirements seed this initiative so the PRD revises them into an added/modified/removed delta (brownfield)."),
			}, "idea"),
			Annotations: mcp.Annotations{OpenWorldHint: true},
			Handler:     mcpHandler(mcpNewInitiative),
		}},
		{tier: mcpTierJudgment, Tool: mcp.Tool{
			Name: "answer_question", Title: "Answer a question",
			Description: "Record the answer to an open question. This is the human's judgment on record: answer as they would, or ask them first. " +
				"Use when list_questions shows an open question you can answer from the human's own words. " +
				"Returns `answered <ref>`. Structured: {initiative_id, question_id, answer}.",
			InputSchema: mcpObject(map[string]any{
				"question":   mcpString("The question's short ref as list_questions shows it, or its id / an unambiguous prefix. Example: \"q-7f3a\"."),
				"answer":     mcpString("The answer, in plain text."),
				"initiative": mcpInitiativeProp,
			}, "question", "answer"),
			Annotations: annJudgment,
			Handler:     mcpHandler(mcpAnswerQuestion),
		}},
		{tier: mcpTierJudgment, Tool: mcp.Tool{
			Name: "resolve_decision", Title: "Resolve a decision",
			Description: "Resolve an open decision by option number or free text. It can be reopened later with `idea resolve --reopen`. " +
				"Use when list_decisions shows an open decision and the human has chosen. " +
				"Returns `resolved DEC-n → <resolution>`. Structured: {initiative_id, decision_id, code, resolution}.",
			InputSchema: mcpObject(map[string]any{
				"decision":   mcpString("Decision code, e.g. \"DEC-1\", or its id."),
				"resolution": mcpString("An option number as list_decisions numbers them (1-based), e.g. \"2\", or the resolution as free text."),
				"initiative": mcpInitiativeProp,
			}, "decision", "resolution"),
			Annotations: annJudgment,
			Handler:     mcpHandler(mcpResolveDecision),
		}},
		{tier: mcpTierJudgment, Tool: mcp.Tool{
			Name: "review_change_set", Title: "Review a change set",
			Description: "Record a verdict on a change set: approve, reject, changes_requested, or rerun (re-run an adversarial review that never completed). Approving does not apply anything. " +
				"Use when show_change_set and list_findings have been read and the human agrees with the verdict. approve is refused when the review never completed (use rerun) or blocking findings are open (accept_findings signs them off). " +
				"Returns the recorded verdict; rerun returns an operation_id to poll with get_operation. Structured: {change_set, verdict, accept_findings, operation_id?}.",
			InputSchema: mcpObject(map[string]any{
				"change_set":      mcpString("Change set human id such as \"CHG-1\", or its raw id."),
				"verdict":         mcpEnum("The verdict: approve, reject, changes_requested, or rerun.", "approve", "reject", "changes_requested", "rerun"),
				"accept_findings": map[string]any{"type": "boolean", "description": "With verdict approve only: sign off the reviewer's open findings and approve. Deny-coded findings still refuse."},
			}, "change_set", "verdict"),
			Annotations: annDestructive,
			Handler:     mcpHandler(mcpReviewChangeSet),
		}},
		{tier: mcpTierJudgment, Tool: mcp.Tool{
			Name: "record_metric", Title: "Record a metric value",
			Description: "Record a measured value for an outcome metric (MET-n), as the human who measured it. Only record a number you or the human actually observed; never estimate one. " +
				"Use when the human reports a measurement for a metric listed by list_metrics. " +
				"Returns the metric's drift after it and how many change sets landed since the previous value. Structured: {initiative_id, observation, status}.",
			InputSchema: mcpObject(map[string]any{
				"metric":     mcpString("Metric code, e.g. \"MET-1\", or its id."),
				"value":      map[string]any{"type": "number", "description": "The observed value, in the metric's own unit. Example: 0.034 for a 3.4% rate if the metric is a ratio."},
				"note":       mcpString("Optional: where the number came from."),
				"initiative": mcpInitiativeProp,
			}, "metric", "value"),
			Annotations: annJudgment,
			Handler:     mcpHandler(mcpRecordMetric),
		}},
		{tier: mcpTierJudgment, Tool: mcp.Tool{
			Name: "verify", Title: "Run the verification gate",
			Description: "Run the verification gate and report per-requirement coverage. It records no evidence: signing a requirement off (`idea verify REQ-n --pass`) is recorded as a human's word and stays a human action. " +
				"Use when implementation looks complete and you need to know which requirements still lack passing checks; with `requirement`, report just that one. " +
				"Returns `verified` or `not verified: <unmet>` plus `REQ-n pass/total` lines (an unmet gate is an answer, not an error). Structured: {status, verified, unmet, coverage}.",
			InputSchema: mcpObject(map[string]any{
				"requirement": mcpString("Optional requirement code, e.g. \"REQ-1\"."),
				"initiative":  mcpInitiativeProp,
			}),
			Annotations: mcp.Annotations{IdempotentHint: true},
			Handler:     mcpHandler(mcpVerify),
		}},

		{tier: mcpTierApply, Tool: mcp.Tool{
			Name: "apply_change_set", Title: "Apply a change set",
			Description: "Apply an approved (or previously reverted) change set to the working tree. Writes files in the user's repository. " +
				"Use when list_change_sets shows the change set approved and the human wants it applied (and only then). " +
				"Returns an operation_id; poll get_operation. Structured: {change_set, action, operation_id}.",
			InputSchema: mcpObject(map[string]any{"change_set": mcpString("Change set human id such as \"CHG-1\", or its raw id.")}, "change_set"),
			Annotations: annDestructive,
			Handler:     mcpHandler(func(a mcpArgs) (mcp.Result, error) { return mcpChangeSetAction("apply", a) }),
		}},
		{tier: mcpTierApply, Tool: mcp.Tool{
			Name: "revert_change_set", Title: "Revert a change set",
			Description: "Roll an applied change set back out of the working tree. Writes files in the user's repository. " +
				"Use when an applied change set must be undone; list_change_sets shows which are applied. " +
				"Returns an operation_id; poll get_operation. Structured: {change_set, action, operation_id}.",
			InputSchema: mcpObject(map[string]any{"change_set": mcpString("Change set human id such as \"CHG-1\", or its raw id.")}, "change_set"),
			Annotations: annDestructive,
			Handler:     mcpHandler(func(a mcpArgs) (mcp.Result, error) { return mcpChangeSetAction("revert", a) }),
		}},
	}
}

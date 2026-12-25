import { tool, zodSchema } from 'ai';
import { toolHooksContext } from './toolHooks';
import { taskInputSchema, taskOutputSchema } from './taskSchema';
import { isSubagentLive } from './subagentControl';
import { createTask, resumeTask, getTask, syncTaskFromDisk, updateTaskMetadata, updateTaskStatus, updateTaskResult, type SubagentType } from './taskManager';
import { executeAgentWithCurrentModel, executeAgentInBackgroundWithCurrentModel, isAgentRunning, promoteForegroundRun } from './agentExecutor';
import { runPromotable, PROMOTED_TASK_MESSAGE, timeoutPromotedTaskMessage } from './foregroundTaskPromotion';
import { getSubagentExecutionInfo } from './subagentContext';
import { resolveTaskInputs } from './taskResolve';
import { DEFAULT_MANAGED_AGENT_PROFILES, normalizeSubagentMaxSteps } from '../../shared/lib/managedAgents';
import { registerTaskCrewContext } from './agentCrewService';
import { runMissionHarness, isHarnessRunning } from './missionHarness';
import { databaseService } from '../database-sqlite';
import { summarizeAgentCrewText } from '../../shared/lib/agentCrew';
import { tagNativeTool } from './nativeTool';
import { taskPromptWithHandoff } from './taskHandoffPrompt';

const builtInManagedAgentsDescription = DEFAULT_MANAGED_AGENT_PROFILES.map(
    profile => `- ${profile.id}: ${profile.name}. ${profile.summary} (execution mode: ${profile.executionMode})`
).join('\n');

const taskDescription = `Launch a new agent to handle complex, multi-step tasks autonomously.

The Task tool launches specialized agents (subprocesses) that autonomously handle complex tasks. Each agent type has specific capabilities and tools available to it.

You can invoke agents in two ways:
- subagent_type: pick a raw execution lane such as coder or Plan
- agent_id: pick a managed specialist profile configured in Alma; the runtime maps it to the right execution lane and injects the role brief

Available agent types and the tools they have access to:
- general-purpose: General-purpose agent for researching complex questions, searching for code, and executing multi-step tasks. When you are searching for a keyword or file and are not confident that you will find the right match in the first few tries use this agent to perform the search for you. (Tools: *)
- statusline-setup: Use this agent to configure the user's status line setting. (Tools: Read, Edit)
- Explore: Fast agent specialized for exploring codebases. Use this when you need to quickly find files by patterns (eg. "src/components/**/*.tsx"), search code for keywords (eg. "API endpoints"), or answer questions about the codebase (eg. "how do API endpoints work?"). When calling this agent, specify the desired thoroughness level: "quick" for basic searches, "medium" for moderate exploration, or "very thorough" for comprehensive analysis across multiple locations and naming conventions. (Tools: All tools)
- Plan: Software architect agent for designing implementation plans. Use this when you need to plan the implementation strategy for a task. Returns step-by-step plans, identifies critical files, and considers architectural trade-offs. (Tools: All tools)
- alma-guide: Use this agent when the user asks questions ("Can Alma...", "Does Alma...", "How do I...", "Can you...", "Do you...") about: (1) Alma (the desktop app) - features, settings, providers, models, workspaces, chat threads; (2) How to configure or use Alma; (3) Alma's architecture and implementation details. **NOTE:** When users say "you" in questions like "Can you do X?" or "Do you support Y?", they are referring to Alma (the app), not the AI assistant. **IMPORTANT:** Before spawning a new agent, check if there is already a running or recently completed alma-guide agent that you can resume using the "resume" parameter. (Tools: Glob, Grep, Read, WebFetch, WebSearch)
- coder: Use this agent to write, fix, or refactor code. This is your go-to agent for implementing bug fixes, adding features, and making code changes. It can read the codebase, make targeted edits, and verify changes by running tests or type-checks. Use this when the user asks you to fix a bug, implement a feature, or make any code modification. (Tools: Bash, Glob, Grep, Read, Edit, Write, Skill)
- alma-operator: Use this agent to read or modify Alma's runtime configuration. This includes: (1) Reading current settings (language, theme, chat options, memory settings, etc.); (2) Updating settings; (3) Managing AI providers (list, create, update, delete, test connection); (4) Fetching available models from providers. **NOTE:** When users say "you" in requests like "Change your theme" or "Update your settings", they are referring to Alma (the app). The agent reads ~/.config/astra-app/api-spec.md for the actual API port. (Tools: Bash, Read)

Built-in managed specialist agents:
${builtInManagedAgentsDescription}

When using the Task tool, you must specify either subagent_type or agent_id.

When NOT to use the Task tool:
- If you want to read a specific file path, use the Read or Glob tool instead of the Task tool, to find the match more quickly
- If you are searching for a specific class definition like "class Foo", use the Glob tool instead, to find the match more quickly
- If you are searching for code within a specific file or set of 2-3 files, use the Read tool instead of the Task tool, to find the match more quickly
- Other tasks that are not related to the agent descriptions above


Usage notes:
- Always include a short description (3-5 words) summarizing what the agent will do
- When delegating specialist-to-specialist work, prefer filling the handoff packet so the receiving agent gets a clear goal, constraints, and deliverable
- handoff must be literal JSON. Never emit placeholder syntax like <parameter name="goal">...</parameter>, and never wrap arrays such as constraints in quotes
- For user-facing specialist work, prefer foreground execution so the user can watch the agent's progress stream inline. Foreground is NOT sequential: several foreground Task calls in one message run concurrently and your turn waits for all of them.
- Launch multiple agents concurrently whenever possible, to maximize performance; to do that, use a single message with multiple tool uses (foreground). Parallelism alone is never a reason to use run_in_background.
- When the agent is done, it will return a single message back to you. The result returned by the agent is not visible to the user. To show the user the result, you should send a text message back to the user with a concise summary of the result.
- Use run_in_background ONLY when (a) the user explicitly asked for background work, or (b) you have independent work of your own to do while the agent runs. A background agent keeps running after your reply ends, and the conversation is resumed automatically when it finishes — but the user sees your turn end with the work still unfinished. If you would just be waiting for the agent, do not end your turn: run it in the foreground instead, or call TaskOutput in blocking mode (block: true) to wait for its result. Never dispatch background agents and then reply "they are running" when you have nothing else to do.
- When an agent runs in the background, you will need to use TaskOutput to retrieve its results once it's done. You can continue to work while background agents run - When you need their results to continue you can use TaskOutput in blocking mode to pause and wait for their results.
- Agents can be resumed using the \`resume\` parameter by passing the agent ID from a previous invocation. When resumed, the agent continues with its full previous context preserved. When NOT resuming, each invocation starts fresh and you should provide a detailed task description with all necessary context.
- A background agent that is still running cannot be resumed. To tell it something mid-run (a change of plan, a missing fact), run \`alma subagent send <id> "<message>"\` with Bash: it reads the message before its next step, without stopping. \`alma subagent stop <id>\` stops one; \`alma subagent list\` shows each agent's real state.
- When the agent is done, it will return a single message back to you along with its agent ID. You can use this ID to resume the agent later if needed for follow-up work.
- Provide clear, detailed prompts so the agent can work autonomously and return exactly the information you need.
- Agents with "access to current context" can see the full conversation history before the tool call. When using these agents, you can write concise prompts that reference earlier context (e.g., "investigate the error discussed above") instead of repeating information. The agent will receive all prior messages and understand the context.
- The agent's outputs should generally be trusted
- Clearly tell the agent whether you expect it to write code or just to do research (search, file reads, web fetches, etc.), since it is not aware of the user's intent
- If the agent description mentions that it should be used proactively, then you should try your best to use it without the user having to ask for it first. Use your judgement.
- If the user specifies that they want you to run agents "in parallel", you MUST send a single message with multiple Task tool use content blocks. For example, if you need to launch both a code-reviewer agent and a test-runner agent in parallel, send a single message with both tool calls.

## Delegation style: on-demand first

The DEFAULT way to use subagents is on-demand, dynamic delegation: spawn an agent the moment a concrete need appears, run independent agents in parallel, react to results, and spawn follow-ups as the work unfolds. Do NOT pre-plan a fixed roster of agents and execute them one by one — that is slower and less adaptive than delegating as needs emerge.

## Sprint Harness Mode (explicit opt-in ONLY)

The sprint harness (a Planner → Generator → Evaluator loop over pre-planned sprints) is available via \`handoff.harness.enabled: true\`, but it is STRICTLY opt-in:

**Enable it ONLY when the user explicitly asks for that working style** — e.g. they mention "sprint", "harness", "先规划再执行 / plan it out first then execute", or ask for a formally planned, phased build with acceptance criteria.

**NEVER enable it on your own judgement of task complexity.** A big build request without those explicit signals still gets normal on-demand delegation (possibly many agents, in parallel, created as needed).

**IMPORTANT**: When harness mode IS enabled, never set run_in_background to true. The harness is a long-running orchestration loop — run it in the foreground and wait for completion before reporting results to the user.

Valid handoff examples:

Simple delegation (no harness):
{
  "agent_id": "developer",
  "description": "Fix login bug",
  "prompt": "Fix the login button that doesn't respond on click.",
  "handoff": {
    "goal": "Fix the login button click handler.",
    "deliverable": "Working login button with proper event binding.",
    "writeBack": "patch"
  }
}

Harness build (ONLY when the user explicitly asked for a planned/sprint-style build):
{
  "agent_id": "product-manager",
  "description": "Build blog system",
  "prompt": "Build a blog system with markdown support, comments, and RSS feeds.",
  "handoff": {
    "goal": "Build a complete blog system.",
    "deliverable": "A working blog application with all requested features.",
    "constraints": ["MVP first", "Clean architecture"],
    "writeBack": "artifact",
    "harness": { "enabled": true }
  }
}

Example usage:

<example_agent_descriptions>
"code-reviewer": use this agent after you are done writing a signficant piece of code
"greeting-responder": use this agent when to respond to user greetings with a friendly joke
</example_agent_description>

<example>
user: "Please write a function that checks if a number is prime"
assistant: Sure let me write a function that checks if a number is prime
assistant: First let me use the Write tool to write a function that checks if a number is prime
assistant: I'm going to use the Write tool to write the following code:
<code>
function isPrime(n) {
  if (n <= 1) return false
  for (let i = 2; i * i <= n; i++) {
    if (n % i === 0) return false
  }
  return true
}
</code>
<commentary>
Since a signficant piece of code was written and the task was completed, now use the code-reviewer agent to review the code
</commentary>
assistant: Now let me use the code-reviewer agent to review the code
assistant: Uses the Task tool to launch the code-reviewer agent
</example>

<example>
user: "Hello"
<commentary>
Since the user is greeting, use the greeting-responder agent to respond with a friendly joke
</commentary>
assistant: "I'm going to use the Task tool to launch the greeting-responder agent"
</example>
`;

export const taskTool = tool({
    description: taskDescription,
    inputSchema: zodSchema(taskInputSchema),
    outputSchema: zodSchema(taskOutputSchema),
    execute: async ({ description, prompt, subagent_type, agent_id, model, reasoning_effort, resume, run_in_background, max_steps, handoff }, options) => {
        // Extract toolCallId from AI SDK options for parent-child linking
        const parentToolCallId = (options as { toolCallId?: string })?.toolCallId;
        const subagentInfo = getSubagentExecutionInfo();
        const {
            managedAgent,
            subagentType,
            model: effectiveModel,
            fromCaller,
        } = await resolveTaskInputs({
            agent_id,
            subagent_type,
            model,
            threadId: toolHooksContext.getContext()?.threadId || subagentInfo?.threadId,
        });
        const effectiveSubagentType = subagentType as SubagentType;
        // The agent reads the handoff too, not only the crew timeline
        // (Discord: jujuxia, #786). A harness run plans from it itself.
        const runPrompt = handoff?.harness?.enabled ? prompt : taskPromptWithHandoff(prompt, handoff);

        let task;

        if (resume) {
            // A resume of a run still going would start a second run over it
            // and cut the first (Discord: SongRenShuo): say so instead.
            // Refresh from tasks.json first in case Go ran and settled this task
            // in a Node-less turn without pushing into Node's in-memory Map.
            const running = syncTaskFromDisk(resume);
            if (running && (isAgentRunning(resume) || (await isSubagentLive(resume)))) {
                return {
                    taskId: running.id,
                    status: 'running' as const,
                    error: 'Agent is still running',
                    createdAt: running.createdAt,
                    updatedAt: running.updatedAt,
                    message: runningResumeMessage(running.id),
                };
            }
            const resumed = resumeTask(resume, runPrompt, run_in_background);
            if (resumed) {
                task = resumed;
                if (max_steps !== undefined) task.maxSteps = normalizeSubagentMaxSteps(max_steps);
                if (reasoning_effort !== undefined) {
                    task.reasoningEffort = reasoning_effort;
                    task.reasoningEffortFromCaller = true;
                }
            }
        }

        if (!task) {
            task = createTask(description, runPrompt, effectiveSubagentType, effectiveModel, undefined, run_in_background, {
                agentProfileId: managedAgent?.id,
                agentProfileName: managedAgent?.name,
                agentExecutionMode: managedAgent?.executionMode as SubagentType | undefined,
                parentThreadId: subagentInfo?.threadId,
                parentMessageId: subagentInfo?.parentMessageId,
                parentToolCallId,
                // The call's own reasoning_effort wins (Discord: youngw). The
                // profile's effort only means something for the profile's own
                // model; an explicit `model` override runs at its default.
                reasoningEffort: reasoning_effort ?? (fromCaller ? undefined : managedAgent?.reasoningEffort),
                reasoningEffortFromCaller: reasoning_effort !== undefined,
                maxSteps: normalizeSubagentMaxSteps(max_steps),
            });
        }

        const crewContext = registerTaskCrewContext({
            taskId: task.id,
            threadId: subagentInfo?.threadId,
            rootMessageId: subagentInfo?.parentMessageId,
            description,
            prompt,
            agentId: managedAgent?.id || effectiveSubagentType,
            agentName: managedAgent?.name || effectiveSubagentType,
            executionMode: managedAgent?.executionMode || effectiveSubagentType,
            model: effectiveModel,
            handoff,
        });

        updateTaskMetadata(task.id, {
            agentProfileId: managedAgent?.id || task.agentProfileId,
            agentProfileName: managedAgent?.name || task.agentProfileName,
            agentExecutionMode: (managedAgent?.executionMode as SubagentType | undefined) || task.agentExecutionMode,
            missionId: crewContext.missionId,
            runId: crewContext.runId,
            handoffId: crewContext.handoffId,
            parentThreadId: subagentInfo?.threadId || task.parentThreadId,
            parentMessageId: subagentInfo?.parentMessageId || task.parentMessageId,
            parentToolCallId: parentToolCallId || task.parentToolCallId,
        });

        // If harness mode is enabled, delegate to the mission harness orchestrator
        if (handoff?.harness?.enabled) {
            // Ensure we have a mission — create one directly if crew context didn't produce one
            let harnessMissionId = crewContext.missionId;
            const harnessThreadId = subagentInfo?.threadId || task.parentThreadId || '';
            const harnessRootMessageId = subagentInfo?.parentMessageId || task.parentMessageId || '';

            // RESUME (explicit opt-in via handoff.harness.resume): if a harness mission for this
            // thread is still in-progress (exited mid-run — process restart, stop, interruption)
            // OR failed mid-plan (generator/evaluator error, sprint out of attempts), continue
            // THAT mission instead of starting a fresh one. Its plan + passed-sprint statuses
            // persist, and the harness's sprint loop already skips passed sprints, so it picks up
            // from the first unfinished sprint.
            //
            // The opt-in matters: this used to auto-resume on EVERY harness invocation in the
            // thread, so a genuinely NEW task silently inherited the previous mission's sprints
            // and could report "passed" without running anything. Only the model knows whether
            // the current turn is "continue that work" or "here's a new task" — so it must say so.
            if (handoff.harness.resume === true && databaseService.getSqlite() && harnessThreadId) {
                try {
                    const resumable = databaseService.getResumableHarnessMissionForThread(harnessThreadId);
                    if (resumable) {
                        harnessMissionId = resumable.id;
                        if (resumable.status === 'failed') {
                            // Reopen: reset the mission and its unfinished sprints so the sprint
                            // loop re-runs them (halting marked the tail 'skipped'; the failing
                            // sprint itself is 'failed' — both must go back to 'pending').
                            databaseService.updateAgentMission(resumable.id, { status: 'running' });
                            for (const sprint of databaseService.getSprintsByMissionId(resumable.id)) {
                                if (sprint.status === 'failed' || sprint.status === 'skipped') {
                                    databaseService.updateMissionSprint(sprint.id, { status: 'pending' });
                                }
                            }
                            console.log(
                                `[Task] Reopening failed harness mission ${resumable.id} for thread ${harnessThreadId} — continuing from its first unfinished sprint`
                            );
                        } else {
                            console.log(`[Task] Resuming in-progress harness mission ${resumable.id} for thread ${harnessThreadId}`);
                        }
                    }
                } catch (err) {
                    console.warn('[Task] Failed to look up resumable harness mission:', err);
                }
            }

            // Starting a FRESH mission: any 'running' harness mission left in this thread that
            // is not actually executing in-process is a stale leftover (crash/restart mid-run).
            // Mark it failed so its status is truthful — it stays resumable via the explicit
            // resume flag, but stops looking like live work.
            if (!harnessMissionId && databaseService.getSqlite() && harnessThreadId) {
                try {
                    const stale = databaseService.getResumableHarnessMissionForThread(harnessThreadId);
                    if (stale && stale.status === 'running' && !isHarnessRunning(stale.id)) {
                        databaseService.updateAgentMission(stale.id, { status: 'failed' });
                        console.log(`[Task] Marked stale running harness mission ${stale.id} as failed (new mission starting in thread ${harnessThreadId})`);
                    }
                } catch (err) {
                    console.warn('[Task] Failed to reconcile stale harness mission:', err);
                }
            }

            if (!harnessMissionId && databaseService.getSqlite() && harnessThreadId && harnessRootMessageId) {
                try {
                    const mission = databaseService.getOrCreateAgentMission({
                        threadId: harnessThreadId,
                        rootMessageId: harnessRootMessageId,
                        title: summarizeAgentCrewText(description, 72) || 'Sprint Harness Mission',
                        objective: prompt.slice(0, 480),
                    });
                    harnessMissionId = mission.id;
                } catch (err) {
                    console.warn('[Task] Failed to create harness mission directly:', err);
                }
            }

            if (!harnessMissionId) {
                // Last resort: create a detached mission with a synthetic ID
                try {
                    const mission = databaseService.getOrCreateAgentMission({
                        threadId: harnessThreadId || 'harness-' + task.id,
                        rootMessageId: harnessRootMessageId || task.id,
                        title: summarizeAgentCrewText(description, 72) || 'Sprint Harness Mission',
                        objective: prompt.slice(0, 480),
                    });
                    harnessMissionId = mission.id;
                } catch (err) {
                    console.warn('[Task] Failed to create fallback harness mission:', err);
                }
            }

            if (!harnessMissionId) {
                console.error(
                    '[Task] Harness mode requested but no mission could be created. threadId:',
                    harnessThreadId,
                    'rootMessageId:',
                    harnessRootMessageId
                );
                updateTaskResult(task.id, {
                    success: false,
                    result: '',
                    error: 'Failed to create mission for harness mode — no database or thread context available.',
                    completedAt: new Date().toISOString(),
                });
                return {
                    taskId: task.id,
                    status: 'failed',
                    error: 'Failed to create mission for harness mode — no database or thread context available.',
                    createdAt: task.createdAt,
                    updatedAt: task.updatedAt,
                    message: 'Harness mode requires a mission context but none could be created.',
                };
            }

            // Guard against duplicate parallel loops: if this mission's harness is still
            // actively running in THIS process (a prior turn that wasn't aborted), don't launch
            // a second loop over the same mission — it's already progressing.
            if (isHarnessRunning(harnessMissionId)) {
                console.log(`[Task] Harness ${harnessMissionId} is already running; not starting a duplicate loop.`);
                const existingTask = getTask(task.id) || task;
                return {
                    taskId: existingTask.id,
                    status: 'running',
                    result: 'The sprint harness for this mission is already running and will continue to completion.',
                    createdAt: existingTask.createdAt,
                    updatedAt: existingTask.updatedAt,
                    message: 'Harness already in progress for this mission.',
                };
            }

            console.log(`[Task] Harness mode activated for mission ${harnessMissionId}, awaiting completion...`);
            updateTaskStatus(task.id, 'running');
            const harnessResult = await runMissionHarness({
                missionId: harnessMissionId,
                threadId: harnessThreadId,
                rootMessageId: harnessRootMessageId,
                userBrief: prompt,
                maxIterationsPerSprint: handoff.harness.maxIterationsPerSprint,
                onStreamProgress: subagentInfo?.onStreamProgress,
                parentToolCallId,
            });

            // Persist the outcome so tasks.json reflects reality — without this the outer
            // task record stayed 'created' forever with no result/error to debug from.
            updateTaskResult(task.id, {
                success: harnessResult.success,
                result: harnessResult.result || '',
                error: harnessResult.error,
                completedAt: new Date().toISOString(),
            });

            const updatedTask = getTask(task.id) || task;
            return {
                taskId: updatedTask.id,
                status: harnessResult.success ? 'completed' : 'failed',
                result: harnessResult.result || undefined,
                error: harnessResult.error || undefined,
                createdAt: updatedTask.createdAt,
                updatedAt: updatedTask.updatedAt,
                message: harnessResult.success
                    ? 'Mission harness completed successfully.'
                    : `Mission harness failed: ${harnessResult.error || 'Unknown error'}`,
            };
        }

        // If running in background, start the agent and return immediately
        if (run_in_background) {
            const started = await executeAgentInBackgroundWithCurrentModel(task, {
                threadId: subagentInfo?.threadId,
                parentMessageId: subagentInfo?.parentMessageId,
                parentToolCallId,
                abortSignal: subagentInfo?.abortSignal,
                onActivity: subagentInfo?.onActivity,
                onStreamProgress: subagentInfo?.onStreamProgress,
            });
            return {
                taskId: task.id,
                status: started ? 'running' : 'failed',
                error: started ? undefined : 'Failed to start background agent - no model available',
                createdAt: task.createdAt,
                updatedAt: task.updatedAt,
                message: started
                    ? 'Agent started in background. If you have nothing else to do meanwhile, wait for it with TaskOutput (block: true) instead of ending your turn; the conversation resumes automatically when it finishes.'
                    : 'Failed to start background agent.',
            };
        }

        // Execute the agent and wait for its result — unless the user steers
        // the turn meanwhile: then the run moves to the background and the
        // turn answers the user (foregroundTaskPromotion.ts). A subagent's
        // own Task calls are not the turn's: they stay foreground.
        const run = executeAgentWithCurrentModel(task, {
            threadId: subagentInfo?.threadId,
            parentMessageId: subagentInfo?.parentMessageId,
            parentToolCallId,
            abortSignal: subagentInfo?.abortSignal,
            onActivity: subagentInfo?.onActivity,
            onStreamProgress: subagentInfo?.onStreamProgress,
        });
        const nested = toolHooksContext.getContext()?.sessionId?.startsWith('subagent:') === true;
        const taskId = task.id;
        const outcome = await runPromotable(nested ? undefined : subagentInfo?.threadId, taskId, run, () => promoteForegroundRun(taskId, run));
        if (outcome.promoted) {
            const promotedTask = getTask(taskId) || task;
            return {
                taskId: promotedTask.id,
                status: 'running',
                createdAt: promotedTask.createdAt,
                updatedAt: promotedTask.updatedAt,
                message: outcome.timedOut ? timeoutPromotedTaskMessage(promotedTask.id) : PROMOTED_TASK_MESSAGE,
            };
        }
        const result = outcome.value;

        // Refresh task to get updated status
        const updatedTask = getTask(task.id) || task;

        return {
            taskId: updatedTask.id,
            status: updatedTask.status,
            result: result.result || undefined,
            error: result.error || undefined,
            createdAt: updatedTask.createdAt,
            updatedAt: updatedTask.updatedAt,
            message: result.success ? 'Agent completed successfully.' : taskFailedMessage(updatedTask.id, result.error || 'Unknown error'),
        };
    },
});

/** The answer to a resume of a run still going. */
export function runningResumeMessage(taskId: string): string {
    return (
        `Agent ${taskId} is still running, so it was not resumed (resume continues an agent that has stopped). ` +
        `To tell it something now, run \`alma subagent send ${taskId} "<message>"\` with Bash: it reads the message before its next step, without stopping. ` +
        `To stop it: \`alma subagent stop ${taskId}\`. To wait for its result: TaskOutput.`
    );
}

/**
 * The failure message. A stopped run keeps its record and transcript, and
 * the message says how to continue it (native_task.go taskFailedMessage).
 */
export function taskFailedMessage(taskId: string, error: string): string {
    if (error === 'Generation stopped') {
        return `Agent failed: ${error}. The subagent was interrupted before it finished; its work so far is saved. Continue it with the Task tool and resume: "${taskId}".`;
    }
    return `Agent failed: ${error}`;
}

// go-bridge(task): a Go turn runs it (native_task.go) where host.nativeTools allows it.
tagNativeTool(taskTool, 'Task');

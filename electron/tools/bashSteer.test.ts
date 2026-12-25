import { afterEach, describe, expect, it } from 'vitest';
import { promoteForegroundTasks, setPendingSteerProbe, STEER_SKIPPED_TOOL_OUTPUT } from './foregroundTaskPromotion';
import { killShell, runForegroundCommand } from './shellManager';
import { bashOutputTool, BASH_OUTPUT_STEERED_MESSAGE } from './bashOutput';
import { toolHooksContext, wrapToolsWithHooks } from './toolHooks';

describe('Bash and BashOutput steer promotion', () => {
    afterEach(() => {
        setPendingSteerProbe(null);
    });

    it('promotes a foreground command with explicit timeout to background on steer and cuts BashOutput early', async () => {
        let onStarted!: () => void;
        const started = new Promise<void>(resolve => {
            onStarted = resolve;
        });

        const runPromise = runForegroundCommand(
            'echo ready; sleep 5; echo done',
            60_000,
            chunk => {
                if (chunk.stdout?.includes('ready')) onStarted();
            },
            {
                originThreadId: 'th-bash-steer',
                steerThreadId: 'th-bash-steer',
                disableStallGuard: true,
            }
        );

        await started;
        expect(promoteForegroundTasks('th-bash-steer', 'steer').length).toBe(1);

        const res = await runPromise;
        expect('promoted' in res && res.promoted).toBe(true);
        if (!('promoted' in res)) return;
        expect(res.promotedBySteer).toBe(true);

        const bashId = res.snapshot.id;
        try {
            const outPromise = toolHooksContext.runWithContext({ threadId: 'th-bash-steer', messageId: 'm1', sessionId: 'main' }, () =>
                bashOutputTool.execute!({ bash_id: bashId, block: true, timeout: 10_000 }, { toolCallId: 'c1', messages: [] } as any)
            );
            await new Promise<void>(resolve => queueMicrotask(resolve));
            expect(promoteForegroundTasks('th-bash-steer', 'steer').length).toBe(1);
            const out = (await outPromise) as any;
            expect(out.running).toBe(true);
            expect(out.steered).toBe(true);
            expect(out.notice).toBe(BASH_OUTPUT_STEERED_MESSAGE);
        } finally {
            killShell(bashId);
        }
    });

    it('skips launching a new top-level tool when a steer is already queued, while preserving AttemptCompletion and subagents', async () => {
        let bashRan = 0;
        let completionRan = 0;
        setPendingSteerProbe(tid => tid === 'th-steer-skip');
        const wrapped = wrapToolsWithHooks({
            Bash: {
                execute: async () => {
                    bashRan++;
                    return 'ran';
                },
            },
            AttemptCompletion: {
                execute: async () => {
                    completionRan++;
                    return 'completed';
                },
            },
        });

        const skipped = await toolHooksContext.runWithContext({ threadId: 'th-steer-skip', messageId: 'm1' }, () =>
            (wrapped.Bash as any).execute({ command: 'astra-app lead wait' }, { toolCallId: 'c1' })
        );
        expect(skipped).toBe(STEER_SKIPPED_TOOL_OUTPUT);
        expect(bashRan).toBe(0);

        const comp = await toolHooksContext.runWithContext({ threadId: 'th-steer-skip', messageId: 'm1' }, () =>
            (wrapped.AttemptCompletion as any).execute({ result: 'done' }, { toolCallId: 'c2' })
        );
        expect(comp).toBe('completed');
        expect(completionRan).toBe(1);

        const subRes = await toolHooksContext.runWithContext({ threadId: 'th-steer-skip', messageId: 'm1', sessionId: 'subagent:s1' }, () =>
            (wrapped.Bash as any).execute({ command: 'echo ok' }, { toolCallId: 'c3' })
        );
        expect(subRes).toBe('ran');
        expect(bashRan).toBe(1);
    });
});

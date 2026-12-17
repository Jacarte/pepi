import { spawnSync } from 'node:child_process';
import { readFileSync, writeFileSync } from 'node:fs';
import { homedir } from 'node:os';
import { run } from './run.mjs';

const read = file => JSON.parse(readFileSync(file, 'utf8'));

async function replay([cases, profile, trials, split, lessons]) {
  const settings = read(homedir() + '/.pi/agent/settings.json');
  const agents = settings.subagents;
  const reviewer = agents?.agentOverrides?.reviewer;
  const provider = reviewer?.provider ?? agents?.defaultProvider ?? settings.defaultProvider;
  const model = reviewer?.model ?? agents?.defaultModel ?? settings.defaultModel;
  const effort = reviewer?.thinking ?? agents?.defaultThinking ?? settings.defaultThinkingLevel;
  if (!provider || !model || !effort) throw new Error('Missing reviewer model settings');
  // Provider packages must load for their provider to resolve; every other package stays off.
  const providerExtensions = (settings.packages ?? [])
    .filter(source => /^npm:(@[^/]+\/)?pi-provider-/.test(source))
    .flatMap(source => ['--extension', source]);
  const flags = ['--print', '--no-tools', '--no-session', '--no-mcp', '--no-extensions', ...providerExtensions,
    '--no-skills', '--no-prompt-templates', '--no-context-files', '--no-approve',
    '--provider', provider, '--model', model, '--thinking', effort];
  const report = await run(read(cases), {
    profile: `${profile}:${provider}/${model}:${effort}`, trials: Number(trials), split,
    lessons: lessons ? read(lessons) : [],
    datasetHash: process.env.REVIEW_EVAL_DATASET_HASH || undefined,
    invoke(prompt) {
      const result = spawnSync('pi', flags, { input: prompt, encoding: 'utf8', timeout: 300_000, killSignal: 'SIGKILL' });
      if (result.error || result.status !== 0) throw new Error('Pi invocation failed');
      return result.stdout;
    },
  });
  writeFileSync('report.json', JSON.stringify(report, null, 2) + '\n', { mode: 0o600 });
}

replay(process.argv.slice(2)).catch(error => {
  // Avoid surfacing case data, provider output or parser excerpts in CI logs.
  console.error(error.message === 'Pi invocation failed' ? error.message : 'Review replay failed. Check fixtures and Pi JSON responses.');
  process.exitCode = 1;
});

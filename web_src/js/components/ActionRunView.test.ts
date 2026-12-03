import {createLogLineMessage, parseLogLineCommand, stepLogsAfter, stepParentIndexes, stepTreeKeys} from './ActionRunView.ts';
import {AnsiLineRenderer} from '../render/ansi.ts';

test('LogLineMessage', () => {
  const cases = {
    'normal message': '<span class="log-msg">normal message</span>',
    '##[group] foo': '<span class="log-msg log-cmd-group"> foo</span>',
    '::group::foo': '<span class="log-msg log-cmd-group">foo</span>',
    '##[endgroup]': '<span class="log-msg log-cmd-endgroup"></span>',
    '::endgroup::': '<span class="log-msg log-cmd-endgroup"></span>',

    '##[error] foo': '<span class="log-msg log-cmd-error"><span class="log-msg-label">Error:</span><span> foo</span></span>',
    '##[warning] foo': '<span class="log-msg log-cmd-warning"><span class="log-msg-label">Warning:</span><span> foo</span></span>',
    '##[notice] foo': '<span class="log-msg log-cmd-notice"><span class="log-msg-label">Notice:</span><span> foo</span></span>',
    '##[debug] foo': '<span class="log-msg log-cmd-debug"><span class="log-msg-label">Debug:</span><span> foo</span></span>',
    '::error::foo': '<span class="log-msg log-cmd-error"><span class="log-msg-label">Error:</span><span> foo</span></span>',
    '::warning file=test.js,line=1::foo': '<span class="log-msg log-cmd-warning"><span class="log-msg-label">Warning:</span><span> foo</span></span>',
    '::error::foo%0Abar': '<span class="log-msg log-cmd-error"><span class="log-msg-label">Error:</span><span> foo\nbar</span></span>',
    '::error::foo%0D%0Abar': '<span class="log-msg log-cmd-error"><span class="log-msg-label">Error:</span><span> foo\nbar</span></span>',
    '::error::100%25 done%250A': '<span class="log-msg log-cmd-error"><span class="log-msg-label">Error:</span><span> 100% done%0A</span></span>',
    '::error::keep%5Dsemi%3B': '<span class="log-msg log-cmd-error"><span class="log-msg-label">Error:</span><span> keep%5Dsemi%3B</span></span>',
    '::group::foo%0Abar': '<span class="log-msg log-cmd-group">foo\nbar</span>',
    '##[error]foo%0Abar%3B%5D': '<span class="log-msg log-cmd-error"><span class="log-msg-label">Error:</span><span> foo\nbar;]</span></span>',
    '##[command]foo%0Abar': '<span class="log-msg log-cmd-command">foo%0Abar</span>',
    '::notice::foo': '<span class="log-msg log-cmd-notice"><span class="log-msg-label">Notice:</span><span> foo</span></span>',
    '::debug::foo': '<span class="log-msg log-cmd-debug"><span class="log-msg-label">Debug:</span><span> foo</span></span>',
    '##[command] foo': '<span class="log-msg log-cmd-command"> foo</span>',
    '[command] foo': '<span class="log-msg log-cmd-command"> foo</span>',

    // hidden is special, it is actually skipped before creating
    '##[add-matcher]foo': '<span class="log-msg log-cmd-hidden">foo</span>',
    '::add-matcher::foo': '<span class="log-msg log-cmd-hidden">foo</span>',
    '::remove-matcher foo::': '<span class="log-msg log-cmd-hidden"> foo::</span>', // not correctly parsed, but we don't need it
  };
  const ansi = new AnsiLineRenderer();
  for (const [input, html] of Object.entries(cases)) {
    const line = {index: 0, timestamp: 0, message: input};
    const cmd = parseLogLineCommand(line);
    const el = createLogLineMessage(ansi, line, cmd);
    expect(el.outerHTML).toBe(html);
  }
});

test('stepParentIndexes, stepTreeKeys and stepLogsAfter', () => {
  const steps = [
    {summary: 'Set up job', depth: 0},
    {summary: 'Run ./build', depth: 0},
    {summary: 'Install', depth: 1},
    {summary: 'Run ./nested', depth: 1},
    {summary: 'Compile', depth: 2},
    {summary: 'Test', depth: 1},
    {summary: 'Complete job', depth: 0},
  ];
  const parents = stepParentIndexes(steps);
  expect(parents).toEqual([-1, -1, 1, 1, 3, 1, -1]);
  expect(stepTreeKeys(steps, parents)[4]).toBe('Run ./build\nRun ./nested\nCompile');
  // the log of ./nested continues after Compile, that of ./build after Install, ./nested and Test
  expect(stepLogsAfter(parents)).toEqual([[], [], [[1, 2]], [], [[3, 4], [1, 3]], [[1, 5]], []]);
});

import {createElementFromAttrs} from '../utils/dom.ts';
import type {AnsiLineRenderer} from '../render/ansi.ts';
import {reactive} from 'vue';
import type {ActionsArtifact, ActionsJob, ActionsRun, ActionsStatus} from '../modules/gitea-actions.ts';
import type {IntervalId} from '../types.ts';
import {ExclusiveFetch} from '../modules/fetch.ts';
import {showErrorToast} from '../modules/toast.ts';

// How GitHub Actions logs work:
// * Workflow command outputs log commands like "::group::the-title", "::add-matcher::...."
// * Workflow runner parses and processes the commands to "##[group]", apply "matchers", hide secrets, etc.
// * The reported logs are the processed logs.
// HOWEVER: Gitea cannot, a decoded message may contain newlines and FormatLog drops them,
// so the commands arrive here still escaped and the frontend decodes them.
const LogLinePrefixCommandMap: Record<string, LogLineCommandName> = {
  '::group::': 'group',
  '##[group]': 'group',
  '::endgroup::': 'endgroup',
  '##[endgroup]': 'endgroup',

  '##[error]': 'error',
  '##[warning]': 'warning',
  '##[notice]': 'notice',
  '##[debug]': 'debug',
  '##[command]': 'command',
  '[command]': 'command',

  // https://github.com/actions/toolkit/blob/master/docs/commands.md
  // https://github.com/actions/runner/blob/main/docs/adrs/0276-problem-matchers.md#registration
  '::add-matcher::': 'hidden',
  '##[add-matcher]': 'hidden',
  '::remove-matcher': 'hidden', // it has arguments
};

// Pattern for ::cmd:: and ::cmd args:: format (args are stripped for display)
const LogLineCmdPattern = /^::(error|warning|notice|debug)(?:\s[^:]*)?::/;

export type LogLine = {
  index: number;
  timestamp: number;
  message: string;
  afterStep?: number; // the step of the composite action logged before the line, which shows after it
};

export type LogLineCommandName = 'group' | 'endgroup' | 'command' | 'error' | 'warning' | 'notice' | 'debug' | 'hidden';
export type LogLineCommand = {
  name: LogLineCommandName,
  prefix: string,
};

export function parseLogLineCommand(line: LogLine): LogLineCommand | null {
  // TODO: in the future it can be refactored to be a general parser that can parse arguments, drop the "prefix match"
  for (const [prefix, commandName] of Object.entries(LogLinePrefixCommandMap)) {
    if (line.message.startsWith(prefix)) {
      return {name: commandName, prefix};
    }
  }
  // Handle ::cmd:: and ::cmd args:: format (runner may pass these through raw)
  const match = LogLineCmdPattern.exec(line.message);
  if (match) {
    return {name: match[1] as LogLineCommandName, prefix: match[0]};
  }
  return null;
}

const LogLineLabelMap: Partial<Record<LogLineCommandName, string>> = {
  'error': 'Error',
  'warning': 'Warning',
  'notice': 'Notice',
  'debug': 'Debug',
};

function decodeLineMessage(line: LogLine, cmd: LogLineCommand | null): string {
  // TODO: for some commands (::group::), the "prefix removal" works well, for some commands with "arguments" (::remove-matcher ...::),
  // it needs to do further processing in the future (fortunately, at the moment we don't need to handle these commands)
  if (!cmd) return line.message;
  let msg = line.message.substring(cmd.prefix.length);
  if (cmd.name === 'command') return msg; // "command" is only an output tag, do not parse or escape it
  // "##[cmd]" also escapes ";" and "]" which delimit its header, "::cmd::" does not
  if (!cmd.prefix.startsWith('::')) msg = msg.replace(/%3B/g, ';').replace(/%5D/g, ']');
  // a line breaks per "\r" when rendered, so "%0D%0A" is one break. "%25" last keeps "%250A" literal
  return msg.replace(/(?:%0D)?%0A/g, '\n').replace(/%0D/g, '\r').replace(/%25/g, '%');
}

export function createLogLineMessage(ansi: AnsiLineRenderer, line: LogLine, cmd: LogLineCommand | null) {
  const logMsgAttrs = {class: 'log-msg'};
  if (cmd?.name) logMsgAttrs.class += ` log-cmd-${cmd.name}`; // make it easier to add styles to some commands like "error"

  const msgContent = decodeLineMessage(line, cmd);
  const logMsg = createElementFromAttrs('span', logMsgAttrs);
  const label = cmd ? LogLineLabelMap[cmd.name] : null;
  if (label) {
    logMsg.append(createElementFromAttrs('span', {class: 'log-msg-label'}, `${label}:`));
    const msgSpan = document.createElement('span');
    ansi.renderLine(msgSpan, ` ${msgContent.trimStart()}`);
    logMsg.append(msgSpan);
  } else {
    ansi.renderLine(logMsg, msgContent);
  }
  return logMsg;
}

// buildJobsByParentJobID groups jobs by their parentJobID (0 = top level).
// Useful for rendering the reusable-workflow caller/child tree in the sidebar.
export function buildJobsByParentJobID(jobs: ActionsJob[]): Map<number, ActionsJob[]> {
  const childrenByParent = new Map<number, ActionsJob[]>();
  for (const job of jobs) {
    const parentID = job.parentJobID || 0;
    const existing = childrenByParent.get(parentID);
    if (existing) {
      existing.push(job);
    } else {
      childrenByParent.set(parentID, [job]);
    }
  }
  return childrenByParent;
}

// stepParentIndexes returns for each step the index of the composite action step enclosing it, -1 for a step of the workflow file.
// A step follows its enclosing step, so that is the nearest earlier step one level up.
export function stepParentIndexes(steps: Array<{depth: number}>): number[] {
  const enclosing: number[] = [];
  return steps.map((step, idx) => {
    enclosing.length = Math.min(enclosing.length, step.depth);
    const parent = enclosing.at(-1) ?? -1;
    enclosing.push(idx);
    return parent;
  });
}

// stepLogsAfter returns for each step the [enclosing step, step] pairs whose last nested step it is, innermost first,
// as the log of a composite action continues after each of its steps and the steps nested in it
export function stepLogsAfter(parents: number[]): Array<Array<[number, number]>> {
  const lastNested = parents.map((_, idx) => idx);
  for (const [idx, parent] of parents.entries()) {
    for (let p = parent; p >= 0; p = parents[p]) lastNested[p] = idx;
  }
  return parents.map((_, idx) => {
    const pairs: Array<[number, number]> = [];
    for (let step = idx; parents[step] >= 0 && lastNested[step] === idx; step = parents[step]) {
      pairs.push([parents[step], step]);
    }
    return pairs;
  });
}

// stepTreeKeys identifies each step by its summary and those of its enclosing steps, which survive steps inserted before it
export function stepTreeKeys(steps: Array<{summary: string}>, parents: number[]): string[] {
  const keys: string[] = [];
  for (const [idx, step] of steps.entries()) {
    keys.push(parents[idx] < 0 ? step.summary : `${keys[parents[idx]]}\n${step.summary}`);
  }
  return keys;
}

export function createEmptyActionsRun(): ActionsRun {
  return {
    repoId: 0,
    index: 0,
    link: '',
    viewLink: '',
    title: '',
    titleHTML: '',
    status: '' as ActionsStatus, // do not show the status before initialized, otherwise it would show an incorrect "error" icon
    canCancel: false,
    canApprove: false,
    canRerun: false,
    canRerunFailed: false,
    canDeleteArtifact: false,
    done: false,
    workflowID: '',
    workflowLink: '',
    canViewWorkflowFile: true,
    isSchedule: false,
    runAttempt: 0,
    attempts: [],
    duration: '',
    triggeredAt: 0,
    triggerEvent: '',
    pullRequest: null,
    jobs: [] as Array<ActionsJob>,
    jobSummaries: [],
    commit: {
      localeCommit: '',
      localePushedBy: '',
      shortSHA: '',
      link: '',
      pusher: {
        displayName: '',
        link: '',
        avatarLink: '',
      },
      branch: {
        name: '',
        link: '',
        isDeleted: false,
      },
    },
  };
}

export function createActionRunViewStore(viewUrl: string) {
  let intervalID: IntervalId | null = null;
  const exclusiveFetch = new ExclusiveFetch();
  const viewData = reactive({
    currentRun: createEmptyActionsRun(),
    runArtifacts: [] as Array<ActionsArtifact>,
  });

  const stopPollingCurrentRun = () => {
    if (!intervalID) return;
    clearInterval(intervalID);
    intervalID = null;
  };

  const loadCurrentRun = async (force = false) => {
    if (exclusiveFetch.isInFlight() && !force) return;
    const resp = exclusiveFetch.request(viewUrl, {method: 'POST', data: {}});
    resp.onResponseError((details) => {
      if (details.response?.status === 404) stopPollingCurrentRun();
      showErrorToast(`Failed to load current job run data: ${details.message}`, {duration: 2500});
    });
    await resp.fetchJson((runResp: any) => {
      viewData.runArtifacts = runResp.artifacts || [];
      viewData.currentRun = runResp.state.run;
      if (viewData.currentRun.done) stopPollingCurrentRun();
    });
  };

  return {
    viewData,

    async startPollingCurrentRun() {
      intervalID = setInterval(() => loadCurrentRun(), 1000);
      await loadCurrentRun();
    },
    async forceReloadCurrentRun() {
      await loadCurrentRun(true);
    },
    stopPollingCurrentRun,
  };
}

export type ActionRunViewStore = ReturnType<typeof createActionRunViewStore>;

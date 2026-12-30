import type {SvgName} from '../svg.ts';
import type {Issue} from '../types.ts';

// the logic should be kept the same as "templates/shared/issueicon.tmpl"
export function getIssueIcon(issue: Issue): {name: SvgName, class: string} {
  if (issue.pull_request) {
    if (issue.state === 'open') {
      if (issue.pull_request.in_merge_queue) {
        return {name: 'octicon-git-merge-queue', class: 'tw-text-yellow'};
      }
      if (issue.pull_request.draft) {
        return {name: 'octicon-git-pull-request-draft', class: 'tw-text-text-light'}; // WIP PR
      }
      return {name: 'octicon-git-pull-request', class: 'tw-text-green'}; // Open PR
    } else if (issue.pull_request.merged) {
      return {name: 'octicon-git-merge', class: 'tw-text-purple'}; // Merged PR
    }
    return {name: 'octicon-git-pull-request-closed', class: 'tw-text-red'}; // Closed PR
  }

  if (issue.state === 'open') {
    return {name: 'octicon-issue-opened', class: 'tw-text-green'}; // Open Issue
  }
  if (issue.state_reason === 'completed') {
    return {name: 'octicon-issue-closed', class: 'tw-text-purple'}; // Closed Issue
  }
  return {name: 'octicon-skip', class: 'tw-text-text-light'}; // Issue closed as not planned or duplicate
}

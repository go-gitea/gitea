import {createTippy} from '../modules/tippy.ts';
import {fomanticQuery} from '../modules/fomantic/base.ts';
import {hideModal, showModal} from '../modules/modal.ts';
import {addDelegatedEventListener} from '../utils/dom.ts';
import {parseIssuePageInfo} from '../utils.ts';
import {initIssueSearchDropdown} from './repo-issue-sidebar.ts';
import type {Issue} from '../types.ts';

const {appSubUrl} = window.config;

export function initIssueStatusMenu(commentForm: HTMLFormElement, onStatusChange: () => void) {
  const menuButton = commentForm.querySelector('#status-menu-button');
  if (!menuButton) return;
  const statusButton = commentForm.querySelector<HTMLButtonElement>('#status-button')!;
  const reasonInput = commentForm.querySelector<HTMLInputElement>('input[name="state_reason"]')!;
  const duplicateInput = commentForm.querySelector<HTMLInputElement>('input[name="duplicate_issue_id"]')!;
  const menu = commentForm.querySelector('#status-menu')!;
  const modal = commentForm.querySelector<HTMLDialogElement>('#duplicate-issue-modal')!;
  const duplicateDropdown = modal.querySelector('.ui.dropdown')!;
  const {repoId} = parseIssuePageInfo();

  const choose = (item: Element, duplicate?: Issue) => {
    for (const el of menu.querySelectorAll('.item')) el.setAttribute('aria-checked', String(el === item));
    statusButton.value = item.getAttribute('data-status')!;
    reasonInput.value = item.getAttribute('data-state-reason') ?? '';
    duplicateInput.value = duplicate ? String(duplicate.id) : '';

    let text = item.getAttribute('data-text')!, textWithComment = item.getAttribute('data-text-with-comment')!;
    if (duplicate) {
      const isSameRepo = duplicate.repository.id === repoId;
      text = modal.getAttribute('data-button-text')!.replace('{issue}', () => `${isSameRepo ? '' : duplicate.repository.full_name}#${duplicate.number}`);
      textWithComment = text;
    }
    statusButton.setAttribute('data-status', text);
    statusButton.setAttribute('data-status-and-comment', textWithComment);
    statusButton.querySelector('.status-button-icon')!.replaceWith(item.querySelector('.status-button-icon')!.cloneNode(true));
    onStatusChange();
  };

  const menuTippy = createTippy(menuButton, {
    content: menu,
    getReferenceClientRect: () => menuButton.parentElement!.getBoundingClientRect(),
    theme: 'menu',
    arrow: false,
    placement: 'bottom-end',
    trigger: 'click',
    interactive: true,
    hideOnClick: true,
  });
  addDelegatedEventListener(menu, 'click', '.item', (item) => {
    menuTippy.hide();
    if (item.getAttribute('data-state-reason') !== 'duplicate') {
      choose(item);
      return;
    }
    showModal(modal, {
      onApprove: () => choose(item),
      onHidden: () => fomanticQuery(duplicateDropdown).dropdown('clear'),
    });
  });
  initIssueSearchDropdown(duplicateDropdown, `${appSubUrl}/issues/search?q={query}&type=issues&state=all&priority_repo_id=${repoId}`, {
    selectOnKeydown: false,
    forceSelection: false,
    onSelect(issue) {
      choose(menu.querySelector('.item[data-state-reason="duplicate"]')!, issue);
      hideModal(modal);
    },
  });
}

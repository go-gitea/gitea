import {performFetchActionRequest} from '../modules/fetch-action.ts';

/**
 * Toggle a task list checkbox in markdown content.
 * `position` is the byte offset of the space, `x` or `X` character inside `[ ]`.
 * Returns the updated content, or null if the position is invalid.
 */
export function toggleTasklistCheckbox(content: string, position: number, checked: boolean): string | null {
  const buffer = new TextEncoder().encode(content);
  // Indexes may fall off the ends and return undefined.
  if (buffer[position - 1] !== '['.charCodeAt(0) ||
    !' xX'.includes(String.fromCharCode(buffer[position])) ||
    buffer[position + 1] !== ']'.charCodeAt(0)) {
    return null;
  }
  buffer[position] = checked ? 'x'.charCodeAt(0) : ' '.charCodeAt(0);
  return new TextDecoder().decode(buffer);
}

/**
 * Attaches `input` handlers to markdown rendered tasklist checkboxes in comments.
 *
 * When a checkbox value changes, the corresponding [ ] or [x] in the markdown string
 * is set accordingly and sent to the server. On success, it updates the raw-content on
 * error it resets the checkbox to its original value.
 */
export function initMarkupTasklist(elMarkup: HTMLElement): void {
  if (!elMarkup.matches('[data-can-edit=true]')) return;

  const container = elMarkup.parentNode!;
  const checkboxes = elMarkup.querySelectorAll<HTMLInputElement>(`input[type=checkbox][data-source-position]`);

  for (const checkbox of checkboxes) {
    if (checkbox.hasAttribute('data-editable')) {
      return;
    }

    checkbox.setAttribute('data-editable', 'true');
    checkbox.addEventListener('input', async () => {
      const position = parseInt(checkbox.getAttribute('data-source-position')!) + 1;

      const rawContent = container.querySelector('.raw-content')!;
      const newContent = toggleTasklistCheckbox(rawContent.textContent, position, checkbox.checked);
      if (newContent === null) {
        // Position is probably wrong. Revert and don't allow change.
        checkbox.checked = !checkbox.checked;
        throw new Error(`Expected position to be space, x or X and surrounded by brackets, but it's not: position=${position}`);
      }

      const editContentZone = container.querySelector('.edit-content-zone')!;
      const requestBody = new FormData();
      requestBody.append('ignore_attachments', 'true');
      requestBody.append('content', newContent);
      requestBody.append('context', editContentZone.getAttribute('data-context')!);
      requestBody.append('content_version', editContentZone.getAttribute('data-content-version')!);
      const response = await performFetchActionRequest(elMarkup, {
        method: 'POST',
        url: editContentZone.getAttribute('data-update-url')!,
        data: requestBody,
      });
      const data = await response?.json();
      if (data?.contentVersion === undefined) { // not saved, or another update is in progress
        checkbox.checked = !checkbox.checked;
        return;
      }

      editContentZone.setAttribute('data-content-version', data.contentVersion);
      rawContent.textContent = newContent;
    });

    // Enable the checkboxes as they are initially disabled by the markdown renderer
    for (const checkbox of checkboxes) {
      checkbox.disabled = false;
    }
  }
}

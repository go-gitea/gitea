import {createSortable} from '../modules/sortable.ts';
import {performFetchActionRequest} from '../modules/fetch-action.ts';
import {registerGlobalInitFunc} from '../modules/observer.ts';
import type {SortableEvent} from 'sortablejs';

async function movePinnedRepo({item, from, oldIndex, newIndex}: SortableEvent) {
  const resp = await performFetchActionRequest(item, {
    method: 'POST',
    url: item.getAttribute('data-move-url')!,
    data: new URLSearchParams({position: String(newIndex! + 1)}),
  });
  if (resp) return;
  item.remove();
  from.insertBefore(item, from.children[oldIndex!]);
}

export function initRepoPin() {
  registerGlobalInitFunc('initRepoPinSort', (elPins) => {
    createSortable(elPins, {
      handle: '.drag-handle',
      onUpdate: movePinnedRepo,
    });
  });
}

import {emojiHTML, emojiString} from './emoji.ts';
import {html, htmlRaw} from '../utils/html.ts';
import {fetchMentions, matchEmoji} from '../utils/match.ts';
import Tribute, {type TributeCollection} from 'tributejs';
import type {Mention} from '../types.ts';

export function attachTribute(element: HTMLElement) {
  const mentionsUrl = element.closest('[data-mentions-url]')?.getAttribute('data-mentions-url');

  const emojiCollection: TributeCollection<string> = { // emojis
    trigger: ':',
    requireLeadingSpace: true,
    values: (query, cb) => cb(matchEmoji(query)),
    searchOpts: {pre: '', post: '', skip: true}, // keep the matchEmoji results and order
    selectTemplate: (item) => {
      if (item === undefined) return '';
      return emojiString(item.original);
    },
    menuItemTemplate: (item) => {
      return html`<div class="tribute-item">${htmlRaw(emojiHTML(item.original))}<span>${item.original}</span></div>`;
    },
  };

  const mentionCollection: TributeCollection<Mention> = {
    values: async (_query: string, cb: (matches: Mention[]) => void) => {
      cb(mentionsUrl ? await fetchMentions(mentionsUrl) : []);
    },
    requireLeadingSpace: true,
    menuItemTemplate: (item) => {
      const fullNameHtml = item.original.fullname && item.original.fullname !== '' ? html`<span class="fullname">${item.original.fullname}</span>` : '';
      return html`
        <div class="tribute-item">
          <img alt src="${item.original.avatar}" width="21" height="21"/>
          <span class="name">${item.original.name}</span>
          ${htmlRaw(fullNameHtml)}
        </div>
      `;
    },
  };

  const tribute = new Tribute({
    collection: [
      emojiCollection,
      mentionCollection,
    ] as TributeCollection<any>[],
    noMatchTemplate: () => '',
  });
  tribute.attach(element);
  return tribute;
}

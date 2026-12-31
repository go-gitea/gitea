import emojis from '../../../public/assets/emoji.json' with {type: 'json'};
import {html, htmlRaw} from '../utils/html.ts';

const {assetUrlPrefix, customEmojis} = window.config;

const emojiMap: Record<string, string> = {};
for (const {emoji, aliases} of emojis) {
  for (const alias of aliases) emojiMap[alias] = emoji;
}

// retrieve HTML for given emoji name
export function emojiHTML(name: string) {
  let inner;
  if (Object.hasOwn(customEmojis, name)) {
    inner = htmlRaw`<img alt=":${name}:" src="${assetUrlPrefix}/img/emoji/${name}.png">`;
  } else {
    inner = emojiString(name);
  }
  return html`<span class="emoji" title=":${name}:">${inner}</span>`;
}

// retrieve string for given emoji name
export function emojiString(name: string) {
  return emojiMap[name] || `:${name}:`;
}

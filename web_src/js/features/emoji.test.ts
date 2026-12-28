import {emojiHTML} from './emoji.ts';

test('emojiHTML', () => {
  window.config.customEmojis.gitea = ':gitea:';
  expect(emojiHTML('gitea')).toEqual('<span class="emoji" title=":gitea:"><img alt=":gitea:" src="/assets/img/emoji/gitea.png"></span>');
  expect(emojiHTML('heart')).toEqual('<span class="emoji" title=":heart:">❤️</span>');
  expect(emojiHTML('<b>')).toEqual('<span class="emoji" title=":&lt;b&gt;:">:&lt;b&gt;:</span>');
});

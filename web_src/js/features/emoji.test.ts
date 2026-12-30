import {emojiHTML} from './emoji.ts';

test('emojiHTML custom', () => {
  expect(emojiHTML('Gitea_Logo')).toEqual('<span class="emoji" title=":Gitea_Logo:"><img alt=":Gitea_Logo:" src="/assets/img/emoji/Gitea_Logo.png"></span>');
});

import {initTextExpander} from './TextExpander.ts';
import type TextExpanderElement from '@github/text-expander-element';
import type {TextExpanderResult} from '@github/text-expander-element';

test('emoji suggestions', () => {
  window.config.customEmojis.gitea = ':gitea:';
  const expander = document.createElement('text-expander') as TextExpanderElement;
  expander.append(document.createElement('textarea'));
  initTextExpander(expander);

  const suggest = (text: string) => {
    const provide = vi.fn<(result: TextExpanderResult) => void>();
    expander.dispatchEvent(new CustomEvent('text-expander-change', {detail: {key: ':', text, provide}}));
    return provide.mock.calls[0][0].fragment!.querySelector('li')!;
  };

  const custom = suggest('gitea');
  expect(custom.getAttribute('data-value')).toEqual(':gitea:');
  expect(custom.textContent).toEqual('gitea');
  expect(custom.querySelector('img')!.getAttribute('src')).toEqual('/assets/img/emoji/gitea.png');

  const builtin = suggest('heart');
  expect(builtin.getAttribute('data-value')).toEqual('❤️');
  expect(builtin.textContent).toEqual('❤️heart');
});

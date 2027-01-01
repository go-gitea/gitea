import {initAccessTokenScopes} from './AccessTokenScopes.ts';

test.each([
  ['public-only,read:issue', ['public-only', 'read:issue', '']],
  ['all', ['', 'write:issue', 'write:user']],
])('selects the scopes "%s"', (scopes, expected) => {
  const radios = (name: string, values: string[]) => values.map((value) => `<input type="radio" name="${name}" value="${value}" ${value ? '' : 'checked'}>`).join('');
  document.body.innerHTML = `
    <div>
      <input type="hidden" name="scopes" value="${scopes}">
      ${radios('scope-public-only', ['public-only', ''])}
      ${radios('scope-issue', ['', 'read:issue', 'write:issue'])}
      ${radios('scope-user', ['', 'read:user', 'write:user'])}
    </div>`;
  initAccessTokenScopes(document.querySelector('div')!);
  expect(Array.from(document.querySelectorAll<HTMLInputElement>('input:checked'), (el) => el.value)).toEqual(expected);
});

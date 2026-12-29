export function initAccessTokenScopes(el: HTMLElement) {
  const scopes = el.querySelector<HTMLInputElement>('input[name=scopes]')!.value.split(',').filter(Boolean);
  for (const radio of el.querySelectorAll<HTMLInputElement>('input[type=radio]')) {
    if (scopes.includes(radio.value) || (scopes.includes('all') && radio.value.startsWith('write:'))) radio.checked = true;
  }
}

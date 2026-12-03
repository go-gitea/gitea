export function initOAuth2SettingsDisableCheckbox() {
  for (const el of document.querySelectorAll<HTMLInputElement>('.disable-setting')) {
    el.addEventListener('change', (e) => {
      const target = e.target as HTMLInputElement;
      const dataTarget = target.getAttribute('data-target')!;
      for (const elTarget of document.querySelectorAll(dataTarget)) {
        elTarget.classList.toggle('disabled', target.checked);
      }
    });
  }
}

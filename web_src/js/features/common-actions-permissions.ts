import {registerGlobalInitFunc} from '../modules/observer.ts';
import {toggleElem, toggleElemClass} from '../utils/dom.ts';

export function initActionsPermissionsForm(): void {
  registerGlobalInitFunc('initRepoActionsPermissionsForm', initRepoActionsPermissionsForm);
  registerGlobalInitFunc('initOwnerActionsPermissionsForm', initOwnerActionsPermissionsForm);
  registerGlobalInitFunc('initRepoForkPullRequestForm', initRepoForkPullRequestForm);
  registerGlobalInitFunc('initForkPullRequestSettings', initForkPullRequestSettings);
}

export function initForkPullRequestSettings(container: HTMLElement) {
  const runWorkflows = container.querySelector<HTMLInputElement>('input[name=run_fork_pull_request_workflows]')!;
  const fields = container.querySelector<HTMLFieldSetElement>('fieldset')!;
  const update = () => {
    fields.disabled = !runWorkflows.checked;
  };
  update();
  runWorkflows.addEventListener('change', update);
  container.closest('form')!.addEventListener('formdata', (event) => {
    for (const input of fields.querySelectorAll<HTMLInputElement>('input:checked')) {
      event.formData.set(input.name, input.value);
    }
  });
}

function initRepoForkPullRequestForm(form: HTMLFormElement) {
  const override = form.querySelector<HTMLInputElement>('input[name=override_fork_pull_request_config]')!;
  const fields = form.querySelector<HTMLFieldSetElement>('fieldset')!;
  const update = () => {
    fields.disabled = !override.checked;
  };
  update();
  override.addEventListener('change', update);
}

function initRepoActionsPermissionsForm(form: HTMLFormElement) {
  initActionsOverrideOwnerConfig(form);
  initActionsPermissionTable(form);
}

function initOwnerActionsPermissionsForm(form: HTMLFormElement) {
  initActionsPermissionTable(form);
}

function initActionsPermissionTable(form: HTMLFormElement) {
  // show or hide permissions table based on enable max permissions checkbox (aka: whether you use custom permissions or not)
  const permTable = form.querySelector<HTMLTableElement>('.js-permissions-table')!;
  const enableMaxCheckbox = form.querySelector<HTMLInputElement>('input[name=enable_max_permissions]')!;
  const onEnableMaxCheckboxChange = () => toggleElem(permTable, enableMaxCheckbox.checked);
  onEnableMaxCheckboxChange();
  enableMaxCheckbox.addEventListener('change', onEnableMaxCheckboxChange);
}

function initActionsOverrideOwnerConfig(form: HTMLFormElement) {
  // enable or disable repo token permissions config section based on override owner config checkbox
  const overrideOwnerConfig = form.querySelector<HTMLInputElement>('input[name=override_owner_config]')!;
  const repoTokenPermConfigSection = form.querySelector('.js-repo-token-permissions-config')!;
  const onOverrideOwnerConfigChange = () => toggleElemClass(repoTokenPermConfigSection, 'container-disabled', !overrideOwnerConfig.checked);
  onOverrideOwnerConfigChange();
  overrideOwnerConfig.addEventListener('change', onOverrideOwnerConfigChange);
}

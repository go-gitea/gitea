import {initForkPullRequestSettings} from './common-actions-permissions.ts';

test('fork workflow children follow the run switch and retain their submitted values', () => {
  document.body.innerHTML = `
    <form>
      <div data-global-init="initForkPullRequestSettings">
        <input type="checkbox" name="run_fork_pull_request_workflows" checked>
        <fieldset>
          <input type="checkbox" name="send_write_tokens_to_fork_pull_requests" checked>
          <input type="checkbox" name="send_secrets_to_fork_pull_requests" checked>
          <input type="checkbox" name="require_fork_pull_request_approval">
        </fieldset>
      </div>
    </form>
  `;
  const form = document.querySelector('form')!;
  const container = form.querySelector<HTMLElement>('[data-global-init]')!;
  const runWorkflows = container.querySelector<HTMLInputElement>('input')!;
  const fields = container.querySelector('fieldset')!;
  initForkPullRequestSettings(container);
  expect(fields.disabled).toBe(false);

  runWorkflows.click();
  expect(fields.disabled).toBe(true);
  expect(Object.fromEntries(new FormData(form))).toEqual({
    send_write_tokens_to_fork_pull_requests: 'on',
    send_secrets_to_fork_pull_requests: 'on',
  });

  runWorkflows.click();
  expect(fields.disabled).toBe(false);
  expect(Object.fromEntries(new FormData(form))).toEqual({
    run_fork_pull_request_workflows: 'on',
    send_write_tokens_to_fork_pull_requests: 'on',
    send_secrets_to_fork_pull_requests: 'on',
  });
});

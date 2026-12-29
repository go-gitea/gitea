import {env} from 'node:process';
import {mkdtempSync, readFileSync, rmSync, statSync} from 'node:fs';
import {createServer} from 'node:http';
import {tmpdir} from 'node:os';
import {join, normalize} from 'node:path';
import {test, expect} from '@playwright/test';
import {createBareGitRepo, login, randomString} from './utils.ts';

// A tiny Gerrit: the REST API of project "team/demo" with one change of two patch sets, and its git repository over the dumb HTTP protocol.
async function startFakeGerrit() {
  const root = mkdtempSync(join(tmpdir(), 'e2e-gerrit-'));
  const repoDir = join(root, 'team', 'demo');
  const shas = createBareGitRepo(repoDir, [
    {ref: 'refs/heads/main', file: 'a.txt', content: 'l1\nl2\nl3\n'},
    {ref: 'refs/changes/01/1/1', file: 'a.txt', content: 'l1\nfirst\nl3\n'},
    {ref: 'refs/changes/01/1/2', file: 'a.txt', content: 'l1\nsecond\nl3\n'},
  ]);
  const [base, patchSet1, head] = ['refs/heads/main', 'refs/changes/01/1/1', 'refs/changes/01/1/2'].map((ref) => shas[ref]);

  const account = (id: number, name: string) => ({_account_id: id, name, email: `${name}@example.com`});
  const revision = (number: number, ref: string) => ({
    _number: number, ref,
    commit: {parents: [{commit: base}], message: 'Change one\n\nDescription\n\nChange-Id: I1\n'},
  });
  const change = {
    project: 'team/demo', branch: 'main', change_id: 'I1', subject: 'Change one', status: 'NEW',
    created: '2024-02-01 10:00:00.000000000', updated: '2024-02-02 10:00:00.000000000',
    owner: account(1000, 'alice'), _number: 1, current_revision: head,
    revisions: {[patchSet1]: revision(1, 'refs/changes/01/1/1'), [head]: revision(2, 'refs/changes/01/1/2')},
    messages: [{id: 'm1', author: account(1001, 'bob'), date: '2024-02-02 10:00:00.000000000', message: 'Patch Set 2: Code-Review+2\n\nLooks good', _revision_number: 2}],
  };
  const comments = {
    'a.txt': [
      {id: 'c1', patch_set: 2, line: 2, message: 'nice', updated: '2024-02-02 10:00:00.000000000', author: account(1001, 'bob')},
      {id: 'c2', patch_set: 1, line: 2, message: 'old', updated: '2024-02-01 12:00:00.000000000', author: account(1001, 'bob')},
    ],
  };
  const rest: Record<string, unknown> = {
    '/gerrit/projects/team/demo': {name: 'team/demo', description: 'from gerrit'},
    '/gerrit/projects/team/demo/HEAD': 'refs/heads/main',
    '/gerrit/changes/': [{_number: 1}],
    '/gerrit/changes/team/demo~1': change,
    '/gerrit/changes/team/demo~1/comments': comments,
  };

  const server = createServer((req, res) => {
    const path = decodeURIComponent(new URL(req.url!, 'http://localhost').pathname);
    if (path in rest) {
      res.end(`)]}'\n${JSON.stringify(rest[path])}`);
      return;
    }
    const file = normalize(join(root, path.replace(/^\/gerrit\//, '')));
    try {
      if (!path.startsWith('/gerrit/team/demo/') || !file.startsWith(repoDir) || !statSync(file).isFile()) throw new Error('not found');
      res.end(readFileSync(file));
    } catch {
      res.statusCode = 404;
      res.end();
    }
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
  const {port} = server.address() as {port: number};
  return {
    cloneAddr: `http://127.0.0.1:${port}/gerrit/team/demo`,
    close() {
      server.close();
      rmSync(root, {recursive: true, force: true});
    },
  };
}

test('migrate a Gerrit project with its changes', async ({page}) => {
  const gerrit = await startFakeGerrit();
  const repoName = `gerrit-${randomString(8)}`;
  try {
    await login(page);
    await page.goto('/repo/migrate');
    await page.getByRole('link', {name: 'Gerrit'}).click();

    // public projects are read anonymously, so the items can be chosen without credentials
    const pullRequests = page.getByRole('checkbox', {name: 'Pull Requests'});
    await expect(pullRequests).toBeEnabled();
    await page.getByLabel('Migrate / Clone From URL').fill(gerrit.cloneAddr);
    await page.getByLabel('Repository Name').fill(repoName);
    await pullRequests.check();
    await page.getByRole('button', {name: 'Migrate Repository'}).click();
    await expect(page).toHaveURL(new RegExp(`/${env.GITEA_TEST_E2E_USER}/${repoName}$`));
    // the page reloads itself when the migration task is done
    await expect(page.getByRole('link', {name: 'a.txt'})).toBeVisible();

    await page.goto(`/${env.GITEA_TEST_E2E_USER}/${repoName}/pulls/1`);
    await expect(page.getByRole('heading', {name: /Change one/})).toContainText('Change one');
    await expect(page.getByRole('main')).toContainText('alice');
    await expect(page.getByRole('main')).toContainText('Code-Review+2');

    await page.goto(`/${env.GITEA_TEST_E2E_USER}/${repoName}/pulls/1/files`);
    await expect(page.getByRole('main')).toContainText('second');
    await expect(page.getByRole('main')).toContainText('nice');
  } finally {
    gerrit.close();
  }
});

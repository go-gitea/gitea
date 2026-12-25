import {test, expect} from '@playwright/test';
import {login, apiCreateOrg, apiCreateTeam, apiCreateUser, apiDeleteOrg, apiHeaders, baseUrl, randomString} from './utils.ts';

test('create an organization', async ({page}) => {
  const orgName = `e2e-org-${randomString(8)}`;
  await login(page);
  await page.goto('/org/create');
  await page.getByLabel('Organization Name').fill(orgName);
  await page.getByRole('button', {name: 'Create Organization'}).click();
  await expect(page).toHaveURL(new RegExp(`/org/${orgName}`));
  // delete via API because of issues related to form-fetch-action
  await apiDeleteOrg(page.request, orgName);
});

test('add team member search', async ({page, request}) => {
  const orgName = `team-add-${randomString(8)}`;
  const teamName = `team-add-${randomString(8)}`;
  const userName = `team-add-${randomString(8)}`;

  await Promise.all([
    (async () => {
      await apiCreateOrg(request, orgName);
      await apiCreateTeam(request, orgName, teamName);
    })(),
    apiCreateUser(request, userName),
    login(page),
  ]);

  await page.goto(`/org/${orgName}/teams/${teamName}`);
  const input = page.locator('#search-user-box input.prompt');
  await input.fill(userName.slice(-6));
  const result = page.locator('#search-user-box .results .result').first();
  await expect(result).toContainText(userName);
});

test('delete team via confirm modal', async ({page, request}) => {
  const orgName = `e2e-del-team-${randomString(8)}`;
  const teamName = `team-${randomString(8)}`;
  await Promise.all([
    (async () => {
      await apiCreateOrg(request, orgName);
      await apiCreateTeam(request, orgName, teamName);
    })(),
    login(page),
  ]);

  await page.goto(`/org/${orgName}/teams/${teamName}/edit`);
  await page.getByRole('button', {name: 'Delete Team'}).click();
  await page.getByRole('button', {name: 'Yes'}).click();
  await expect(page).toHaveURL(new RegExp(`/org/${orgName}/teams$`));
  await expect(page.getByText('The team has been deleted.')).toBeVisible();
});

test('org label issue link points to the org issue list', async ({page, request}) => {
  const orgName = `e2e-org-label-${randomString(8)}`;
  let labelId = 0;
  await Promise.all([
    (async () => {
      await apiCreateOrg(request, orgName);
      const resp = await request.post(`${baseUrl()}/api/v1/orgs/${orgName}/labels`, {
        headers: apiHeaders(),
        data: {name: 'e2e-org-label', color: '#abcdef'},
      });
      expect(resp.ok()).toBeTruthy();
      labelId = (await resp.json()).id;
    })(),
    login(page),
  ]);

  await page.goto(`/org/${orgName}/settings/labels`);
  const link = page.locator('.issue-label-list .label-issues a.open-issues');
  await expect(link).toHaveAttribute('href', new RegExp(`/org/${orgName}/issues\\?labels=${labelId}$`));
  await link.click();
  await expect(page).toHaveURL(new RegExp(`/org/${orgName}/issues\\?labels=${labelId}$`));
  await apiDeleteOrg(request, orgName);
});

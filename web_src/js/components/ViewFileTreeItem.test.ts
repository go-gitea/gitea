import ViewFileTreeItem from './ViewFileTreeItem.vue';
import {createApp} from 'vue';
import {createViewFileTreeStore} from './ViewFileTreeStore.ts';

function renderSubmodule(submoduleUrl: string) {
  const root = document.createElement('div');
  createApp(ViewFileTreeItem, {
    item: {entryName: 'sub', entryMode: 'commit', entryIcon: '', entryIconOpen: '', fullPath: 'sub', submoduleUrl},
    store: createViewFileTreeStore({repoLink: '/user/repo', treePath: '', currentRefNameSubURL: 'branch/main'}),
  }).mount(root);
  return root.querySelector('a')!;
}

test('ViewFileTreeItem submodule links', () => {
  const external = renderSubmodule('https://example.com/user/sub/tree/abc');
  expect(external.getAttribute('href')).toBe('https://example.com/user/sub/tree/abc');
  expect(external.querySelector('.octicon-link-external')).toBeTruthy();

  const internal = renderSubmodule('/user/sub/tree/abc');
  expect(internal.getAttribute('href')).toBe('/user/sub/tree/abc');
  expect(internal.querySelector('.octicon-link-external')).toBeNull();
});

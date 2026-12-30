import ViewFileTreeItem from './ViewFileTreeItem.vue';
import {createApp} from 'vue';

test('ViewFileTreeItem submodule links', () => {
  for (const [submoduleUrl, external] of [['https://example.com/user/sub', true], ['/user/sub', false]]) {
    const root = document.createElement('div');
    createApp(ViewFileTreeItem, {item: {submoduleUrl}, store: {}}).mount(root);
    expect(root.querySelector('a')!.getAttribute('href')).toBe(submoduleUrl);
    expect(Boolean(root.querySelector('.octicon-link-external'))).toBe(external);
  }
});

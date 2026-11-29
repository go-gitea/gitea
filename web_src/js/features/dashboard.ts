import {createApp} from 'vue';
import DashboardRepoList from '../components/DashboardRepoList.vue';
import {registerGlobalInitFunc} from '../modules/observer.ts';

export function initDashboardRepoList() {
  const el = document.querySelector('#dashboard-repo-list');
  if (el) {
    createApp(DashboardRepoList).mount(el);
  }
}

export function initDashboardNavbar() {
  registerGlobalInitFunc('initDashboardNavbarLinks', (el: HTMLElement) => {
    el.querySelector('a.active')!.scrollIntoView({block: 'nearest', inline: 'nearest'}); // the links scroll horizontally on narrow screens
  });
}

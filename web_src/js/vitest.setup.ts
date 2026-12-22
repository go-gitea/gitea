import './globals.ts';

window.config = {
  appUrl: `${window.location.origin}/`,
  appSubUrl: '',
  assetUrlPrefix: '/assets',
  sharedWorkerUri: '',
  mermaidFrameUri: '',
  mermaidAllowImages: true,
  runModeIsProd: true,
  customEmojis: {},
  pageData: {},
  notificationSettings: {MinTimeout: 0, TimeoutStep: 0, MaxTimeout: 0},
  mermaidMaxSourceCharacters: 5000,
  i18n: {},
  frontendInited: false,
};

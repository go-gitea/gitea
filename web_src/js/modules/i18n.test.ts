import {createApp, h} from 'vue';
import {trPlural, trSlots, trString} from './i18n.ts';

test('trPlural', () => {
  const en = {lang: 'en-US', one: '{{count}} job', other: '{{count}} jobs'};
  expect(trPlural(0, en)).toEqual('0 jobs');
  expect(trPlural(1, en)).toEqual('1 job');
  expect(trPlural(2, en)).toEqual('2 jobs');
  expect(trPlural(1000, en)).toEqual('1000 jobs');
  expect(trPlural(0, {...en, zero: 'no jobs'})).toEqual('no jobs');
  // languages without a distinct singular always use the `other` form
  expect(trPlural(1, {...en, lang: 'zh-CN'})).toEqual('1 jobs');

  const ru = {lang: 'ru-RU', one: '{{count}} задача', few: '{{count}} задачи', many: '{{count}} задач', other: '{{count}} задачи'};
  const ruCases: Array<[number, string]> = [[1, '1 задача'], [2, '2 задачи'], [5, '5 задач'], [11, '11 задач'], [21, '21 задача'], [22, '22 задачи'], [25, '25 задач']];
  for (const [count, expected] of ruCases) expect(trPlural(count, ru)).toEqual(expected);

  // a missing category falls back to `other`
  expect(trPlural(5, {lang: 'ru-RU', other: '%d jobs'})).toEqual('5 jobs');
});

test('trString', () => {
  expect(trString('from %s to %d', 'main', 12)).toBe('from main to 12');
  expect(trString('from %[1]s to %[2]d', 'main', 12)).toBe('from main to 12');
  expect(trString('from %s to %[2]d', 'main', 12)).toBe('from main to 12');
  expect(trString('from %s to %[3]d', 'main', 12)).toBe('from main to %[3]d');
});

test('trSlots', () => {
  const root = document.createElement('div');
  const slots = {1: () => h('a', {href: '/queue'}, 'merge queue'), 2: () => 'main'};
  createApp({render: () => h(trSlots, {text: '%[2]s uses the %[1]s, 100%%, %[3]s'}, slots)}).mount(root);
  expect(root.innerHTML).toBe('main uses the <a href="/queue">merge queue</a>, 100%, %[3]s');
});

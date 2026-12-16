import {orgGroupDropdownResults} from './OrgGroupDropdown.ts';

test('orgGroupDropdownResults', () => {
  expect(orgGroupDropdownResults([{id: 0, full_path: ''}, {id: 2, full_path: 'a/<b>'}], 'Top level')).toEqual({
    results: [
      {name: 'Top level', value: '0'},
      {name: 'a/&lt;b&gt;', value: '2'},
    ],
  });
});

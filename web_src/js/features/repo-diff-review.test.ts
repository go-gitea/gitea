import {parseDiffLineHash} from './repo-diff-review.ts';

test('parses a diff line hash with a mixed-side range', () => {
  const fileId = `diff-${'a'.repeat(40)}`;
  expect(parseDiffLineHash(`#${fileId}L6-R7`)).toEqual({fileId, start: -6, end: 7});
});

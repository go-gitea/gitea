import globTestData from './glob.test.txt';
import {globCompile, globMatch} from './glob.ts';

function loadGlobTestData(): {caseNames: string[], caseDataMap: Record<string, string>} {
  const fileLines = globTestData.split('\n');
  const caseDataMap: Record<string, string> = {};
  const caseNameMap: Record<string, boolean> = {};
  for (let line of fileLines) {
    line = line.trim();
    if (!line || line.startsWith('#')) continue;
    const parts = line.split('=', 2);
    if (parts.length !== 2) throw new Error(`Invalid test case line: ${line}`);

    const key = parts[0].trim();
    let value = parts[1].trim();
    value = value.substring(1, value.length - 1); // remove quotes
    value = value.replace(/\\\//g, '/').replace(/\\\\/g, '\\');
    caseDataMap[key] = value;
    if (key.startsWith('pattern_')) caseNameMap[key.substring('pattern_'.length)] = true;
  }
  return {caseNames: Object.keys(caseNameMap), caseDataMap};
}

function loadGlobGolangCases() {
  // https://github.com/gobwas/glob/blob/master/glob_test.go
  function glob(matched: boolean, pattern: string, input: string, separators: string = '') {
    return {matched, pattern, input, separators};
  }
  return [
    glob(true, '* ?at * eyes', 'my cat has very bright eyes'),

    glob(true, '', ''),
    glob(false, '', 'b'),

    glob(true, '*ä', 'åä'),
    glob(true, 'abc', 'abc'),
    glob(true, 'a*c', 'abc'),
    glob(true, 'a*c', 'a12345c'),
    glob(true, 'a?c', 'a1c'),
    glob(true, 'a.b', 'a.b', '.'),
    glob(true, 'a.*', 'a.b', '.'),
    glob(true, 'a.**', 'a.b.c', '.'),
    glob(true, 'a.?.c', 'a.b.c', '.'),
    glob(true, 'a.?.?', 'a.b.c', '.'),
    glob(true, '?at', 'cat'),
    glob(true, '?at', 'fat'),
    glob(true, '*', 'abc'),
    glob(true, `\\*`, '*'),
    glob(true, '**', 'a.b.c', '.'),

    glob(false, '?at', 'at'),
    glob(false, '?at', 'fat', 'f'),
    glob(false, 'a.*', 'a.b.c', '.'),
    glob(false, 'a.?.c', 'a.bb.c', '.'),
    glob(false, '*', 'a.b.c', '.'),

    glob(true, '*test', 'this is a test'),
    glob(true, 'this*', 'this is a test'),
    glob(true, '*is *', 'this is a test'),
    glob(true, '*is*a*', 'this is a test'),
    glob(true, '**test**', 'this is a test'),
    glob(true, '**is**a***test*', 'this is a test'),

    glob(false, '*is', 'this is a test'),
    glob(false, '*no*', 'this is a test'),
    glob(true, '[!a]*', 'this is a test3'),

    glob(true, '*abc', 'abcabc'),
    glob(true, '**abc', 'abcabc'),
    glob(true, '???', 'abc'),
    glob(true, '?*?', 'abc'),
    glob(true, '?*?', 'ac'),
    glob(false, 'sta', 'stagnation'),
    glob(true, 'sta*', 'stagnation'),
    glob(false, 'sta?', 'stagnation'),
    glob(false, 'sta?n', 'stagnation'),

    glob(true, '{abc,def}ghi', 'defghi'),
    glob(true, '{abc,abcd}a', 'abcda'),
    glob(true, '{a,ab}{bc,f}', 'abc'),
    glob(true, '{*,**}{a,b}', 'ab'),
    glob(false, '{*,**}{a,b}', 'ac'),

    glob(true, '/{rate,[a-z][a-z][a-z]}*', '/rate'),
    glob(true, '/{rate,[0-9][0-9][0-9]}*', '/rate'),
    glob(true, '/{rate,[a-z][a-z][a-z]}*', '/usd'),

    glob(true, '{*.google.*,*.yandex.*}', 'www.google.com', '.'),
    glob(true, '{*.google.*,*.yandex.*}', 'www.yandex.com', '.'),
    glob(false, '{*.google.*,*.yandex.*}', 'yandex.com', '.'),
    glob(false, '{*.google.*,*.yandex.*}', 'google.com', '.'),

    glob(true, '{*.google.*,yandex.*}', 'www.google.com', '.'),
    glob(true, '{*.google.*,yandex.*}', 'yandex.com', '.'),
    glob(false, '{*.google.*,yandex.*}', 'www.yandex.com', '.'),
    glob(false, '{*.google.*,yandex.*}', 'google.com', '.'),

    glob(true, '*//{,*.}example.com', 'https://www.example.com'),
    glob(true, '*//{,*.}example.com', 'http://example.com'),
    glob(false, '*//{,*.}example.com', 'http://example.com.net'),

    glob(true, '.gitea/**', '.gitea/workflows/a\nb.yml', './'),
  ];
}

test('GlobCompiler', () => {
  const {caseNames, caseDataMap} = loadGlobTestData();
  expect(caseNames.length).toBe(10); // should have 10 test cases
  for (const caseName of caseNames) {
    const pattern = caseDataMap[`pattern_${caseName}`];
    const regexp = caseDataMap[`regexp_${caseName}`];
    expect(globCompile(pattern).regexpPattern).toBe(regexp);
  }

  const golangCases = loadGlobGolangCases();
  expect(golangCases.length).toBe(61);
  for (const c of golangCases) {
    const compiled = globCompile(c.pattern, c.separators);
    const msg = `pattern: ${c.pattern}, input: ${c.input}, separators: ${c.separators || '(none)'}, compiled: ${compiled.regexpPattern}`;
    expect(compiled.regexp.test(c.input), msg).toBe(c.matched);
  }

  // then our cases
  expect(globCompile('*/**/x').regexpPattern).toBe('^.*/.*/x$');
  expect(globCompile('*/**/x', '/').regexpPattern).toBe('^[^/]*/.*/x$');
  expect(globCompile('[a-b][!-\\]]', '/').regexpPattern).toBe('^[a-b][^-\\]]$');
  expect(globCompile('.+^$()|', '/').regexpPattern).toBe('^\\.\\+\\^\\$\\(\\)\\|$');
});

test('GlobCompiler character class escapes', () => {
  for (const {pattern, matches, misses} of [
    {pattern: 'ci[\\-_]linux', matches: ['ci-linux', 'ci_linux'], misses: ['cixlinux']},
    {pattern: 'ci[!\\-_]linux', matches: ['cixlinux'], misses: ['ci-linux', 'ci_linux']},
    {pattern: '[a\\-c]', matches: ['a', '-', 'c'], misses: ['b']},
    {pattern: '[a\\-]', matches: ['a', '-'], misses: [']']},
    {pattern: '[\\\\x]', matches: ['\\', 'x'], misses: ['/']},
    {pattern: '[\\]x]', matches: [']', 'x'], misses: ['[']},
    {pattern: '[\\d]', matches: ['d'], misses: ['5']},
    {pattern: '[^a]', matches: ['^', 'a'], misses: ['b']},
    {pattern: '[!^a]', matches: ['b'], misses: ['^', 'a']},
  ]) {
    const compiled = globCompile(pattern, '/');
    for (const input of matches) {
      expect(compiled.regexp.test(input), `${pattern}: ${input}`).toBe(true);
      expect(globMatch(input, pattern, '/'), `${pattern}: ${input}`).toBe(true);
    }
    for (const input of misses) {
      expect(compiled.regexp.test(input), `${pattern}: ${input}`).toBe(false);
      expect(globMatch(input, pattern, '/'), `${pattern}: ${input}`).toBe(false);
    }
  }
  for (const pattern of ['[\\', '[a\\', '[\\]']) {
    expect(() => globCompile(pattern)).toThrow();
    expect(globMatch('a', pattern)).toBe(false);
  }
});

test('GlobCompiler escaped letters are literals, not regexp classes', () => {
  expect(globMatch('d', '\\d')).toBe(true);
  expect(globMatch('5', '\\d')).toBe(false);
  expect(globMatch('w', '\\w')).toBe(true);
  expect(globMatch('a', '\\w')).toBe(false);
  expect(globMatch('s', '\\s')).toBe(true);
  expect(globMatch(' ', '\\s')).toBe(false);
  expect(globCompile('\\d').regexpPattern).toBe('^d$');
});

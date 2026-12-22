import {defineConfig, globalIgnores} from 'eslint/config';
import json from '@eslint/json';

export default defineConfig([
  globalIgnores([
    'public',
    'custom/public',
    'data',
    '.venv',
  ]),
  {
    files: ['**/*.json'],
    plugins: {json},
    language: 'json/json',
    extends: ['json/recommended'],
  },
  {
    files: ['options/locale/locale_en-US.json'],
    rules: {
      'no-restricted-syntax': ['error', {
        selector: String.raw`Member:not([name.value=/^(mail\.issue\.action\.push|repo\.activity\.active_(prs|issues)_count)_[1n]$/]) > String.value[value=/<\u002F?[a-z][a-z0-9]*(\s[^>]*)?\u002F?>|&#?\w+;/i]`,
        message: 'Translations must not contain HTML, use {name} placeholders and add the markup in the caller',
      }],
    },
  },
  {
    files: ['**/*.json5'],
    plugins: {json},
    language: 'json/json5',
    extends: ['json/recommended'],
  },
  {
    files: [
      'tsconfig.json',
      '.devcontainer/*.json',
      '.vscode/*.json',
      'contrib/development/vscode/*.json',
    ],
    plugins: {json},
    language: 'json/jsonc',
    languageOptions: {
      allowTrailingCommas: true,
    },
    extends: ['json/recommended'],
  },
]);

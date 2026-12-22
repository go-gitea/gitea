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
        selector: String.raw`String[value=/<\W?\w+[\s>]/]`,
        message: 'Use {name} placeholders instead of HTML',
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

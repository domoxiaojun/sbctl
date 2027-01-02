import js from '@eslint/js'
import globals from 'globals'
import tseslint from 'typescript-eslint'
import reactHooks from 'eslint-plugin-react-hooks'
import reactRefresh from 'eslint-plugin-react-refresh'

export default [
  { ignores: ['dist/**', 'src/api/generated/**', 'playwright-report/**', 'test-results/**'] },
  js.configs.recommended,
  ...tseslint.configs.recommended,
  { languageOptions: { globals: { ...globals.browser, ...globals.node } } },
  {
    files: ['src/**/*.{ts,tsx}'],
    plugins: { 'react-hooks': reactHooks, 'react-refresh': reactRefresh },
    rules: {
      ...reactHooks.configs.recommended.rules,
      'react-refresh/only-export-components': ['warn', { allowConstantExport: true }],
      'no-restricted-properties': ['error', {
        object: 'crypto',
        property: 'randomUUID',
        message: 'Use generateIdempotencyKey() from @/shared/lib/format so non-HTTPS LAN sessions do not crash.',
      }],
      'no-restricted-imports': ['error', {
        paths: [
          {
            name: 'lucide-react',
            message: 'lucide-react has been removed. Import Phosphor Duotone icons from @/shared/ui/icons.',
          },
          {
            name: 'class-variance-authority',
            message: 'class-variance-authority has been removed. Use typed variant records or antd v6.',
          },
          {
            name: '@/shared/ui/button',
            message: 'Use Ant Design Button instead of legacy @/shared/ui/button.',
          },
          {
            name: '@/shared/ui/dialog',
            message: 'Use Ant Design Modal instead of legacy @/shared/ui/dialog.',
          },
        ],
        patterns: [
          {
            group: ['@/components/*', '@/components/**'],
            message: 'Legacy @/components/* directory is retired. Import from @/features/<slice> or @/shared/ui/*.',
          },
          {
            group: ['@/lib/*', '@/hooks/*', '@/locales/*'],
            message: 'Import shared utilities from @/shared/{lib,hooks,locales}/* instead of legacy flat paths.',
          },
          {
            group: ['@/features/*/*'],
            message: 'Cross-feature deep private imports are forbidden. Import from the public barrel @/features/<slice>.',
          },
        ],
      }],
    },
  },
  {
    files: ['src/shared/lib/format.ts'],
    rules: {
      'no-restricted-properties': 'off',
    },
  },
  {
    files: ['src/shared/**/*.{ts,tsx}'],
    rules: {
      'no-restricted-imports': ['error', {
        paths: [
          {
            name: 'lucide-react',
            message: 'lucide-react has been removed. Import Phosphor Duotone icons from @/shared/ui/icons.',
          },
          {
            name: 'class-variance-authority',
            message: 'class-variance-authority has been removed.',
          },
        ],
        patterns: [
          {
            group: ['@/features/*', '@/features/**', '@/routes/*', '@/routes/**'],
            message: 'shared/* must never depend upward on features/* or routes/*.',
          },
          {
            group: ['@/components/*', '@/components/**', '@/lib/*', '@/hooks/*', '@/locales/*'],
            message: 'Legacy flat paths are retired.',
          },
        ],
      }],
    },
  },
]

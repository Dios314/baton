import { defineConfig } from 'vite'

export default defineConfig({
  build: {
    rolldownOptions: {
      output: {
        codeSplitting: {
          includeDependenciesRecursively: true,
          groups: [
            { name: 'react', priority: 3, test: /node_modules\/(react|react-dom|scheduler)\// },
            { name: 'antd', priority: 1, test: /node_modules\/antd\// },
            {
              name: 'components',
              priority: 2,
              test: /node_modules\/(@rc-component|rc-|@ant-design\/(cssinjs|icons))/,
            },
          ],
        },
      },
      // Browser-only build. Ant Design also marks modules for React Server Components.
      onwarn(warning, show) {
        if (warning.code === 'MODULE_LEVEL_DIRECTIVE' && warning.message.includes('use client')) return
        show(warning)
      },
    },
  },
})

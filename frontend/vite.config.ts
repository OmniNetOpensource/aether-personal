// 本文件配置 Vite+ 构建、TanStack Router 文件路由、本地开发代理，以及统一的格式化与静态检查规则。

import { defineConfig } from 'vite-plus';
import type { Plugin } from 'vite';
import tailwindcss from '@tailwindcss/vite';
import { tanstackRouter } from '@tanstack/router-plugin/vite';
import react from '@vitejs/plugin-react';

// 在 Vite 内置预加载代码注入完成后，向每个生产 JS chunk 首行写入 V8 显式编译提示，避免被 __vite__mapDeps 顶到第二行而失效。
function v8CompileHintsPlugin(): Plugin {
  const hint = '//# allFunctionsCalledOnLoad';
  return {
    name: 'v8-compile-hints',
    apply: 'build',
    enforce: 'post',
    augmentChunkHash() {
      return hint;
    },
    generateBundle: {
      order: 'post',
      handler(_options, bundle) {
        for (const item of Object.values(bundle)) {
          if (item.type === 'chunk') {
            item.code = `${hint}\n${item.code}`;
          }
        }
      },
    },
  };
}

export default defineConfig({
  plugins: [
    // TanStack Router 插件必须在 React 插件之前运行，以完成文件路由生成与按路由自动拆包。
    tanstackRouter({
      target: 'react',
      autoCodeSplitting: true,
      semicolons: true,
    }),
    tailwindcss(),
    react(),
    v8CompileHintsPlugin(),
  ],
  build: {
    outDir: 'build/web',
    emptyOutDir: true,
  },
  server: {
    port: 3000,
    proxy: {
      '/api': { target: 'http://127.0.0.1:8080', ws: true },
    },
  },
  fmt: {
    singleQuote: true,
    printWidth: 100,
    ignorePatterns: ['build/**', 'src/routeTree.gen.ts', 'README.md'],
  },
  lint: {
    ignorePatterns: ['build/**', 'src/routeTree.gen.ts', 'README.md'],
    plugins: ['typescript', 'react'],
    options: {
      typeAware: true,
      typeCheck: true,
    },
  },
});

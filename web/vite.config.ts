import {defineConfig} from 'vitest/config';
export default defineConfig({
  server:{host:'127.0.0.1',proxy:{'/admin':{target:'http://127.0.0.1:8766',changeOrigin:false}}},
  // Local archive directories are never built or tested.
  test:{exclude:['archive/**','node_modules/**','dist/**']},
});

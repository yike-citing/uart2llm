# Dashboard correctness finish

This bounded pass covers the dashboard range/telemetry/status correctness fixes requested for S5. Changes are limited to the web dashboard model, state refresh flow, dashboard rendering, styles, and focused web contracts; supplier configuration and `pages.tsx` are outside this pass.

Validated with `web/npm test` (4 files, 129 tests, including SSR dashboard contracts) and `web/npm run build` (TypeScript check and Vite production build). No gateway, firmware, runtime, COM4, browser, or hardware checks were run; visual layout remains unverified without the browser workflow.

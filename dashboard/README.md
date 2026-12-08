# Dashboard

The API Analytics dashboard, built with SvelteKit 3 and Svelte 5. Dependencies are managed with pnpm.

## Developing

```bash
pnpm install
pnpm dev
```

## Checks

```bash
pnpm check   # svelte-check type checking
pnpm lint    # prettier and eslint
```

## Building

```bash
pnpm build                # adapter-auto, for the hosted deploy
ADAPTER=node pnpm build   # standalone Node server (`node build`), used by the Dockerfile
```

Set `SERVER_URL` at build time to point a self-hosted dashboard at your own backend.

# syntax=mirror.gcr.io/docker/dockerfile:1.7
# admin/ — independent Next.js 15 admin console (EPIC #422 Phase 1).
# Mirrors web/Dockerfile shape; built and pushed to
# ghcr.io/iogrid/admin by .github/workflows/admin-ci.yml.

# ---------- deps ----------
FROM mirror.gcr.io/library/node:22-alpine AS deps
RUN corepack enable && corepack prepare pnpm@9.15.0 --activate
WORKDIR /app
COPY package.json pnpm-lock.yaml ./
RUN pnpm install --frozen-lockfile

# ---------- build ----------
FROM mirror.gcr.io/library/node:22-alpine AS build
RUN corepack enable && corepack prepare pnpm@9.15.0 --activate
WORKDIR /app
COPY --from=deps /app/node_modules ./node_modules
COPY . .
ENV NEXT_TELEMETRY_DISABLED=1
RUN pnpm build

# ---------- runtime ----------
FROM mirror.gcr.io/library/node:22-alpine AS runtime
WORKDIR /app
ENV NODE_ENV=production
ENV NEXT_TELEMETRY_DISABLED=1
ENV PORT=3000

RUN addgroup -S iogrid && adduser -S iogrid -G iogrid

COPY --from=build /app/public ./public
COPY --from=build /app/.next/standalone ./
COPY --from=build /app/.next/static ./.next/static
# Takes the secrets from mounted files, before the app is loaded.
COPY --from=build /app/settings-from-files.cjs ./
# Gives every request a size and a time, below the app.
COPY --from=build /app/request-size.cjs /app/larger-bodies.cjs ./

USER iogrid
EXPOSE 3000
CMD ["node", "-r", "./settings-from-files.cjs", "-r", "./request-size.cjs", "server.js"]

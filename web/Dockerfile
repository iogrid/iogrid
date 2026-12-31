# syntax=mirror.gcr.io/docker/dockerfile:1.7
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
# Apple Developer Team ID for the AASA (Universal Links / Ping Direction-B,
# #629). NEXT_PUBLIC_* must be present at build time — next bakes it into the
# AASA route's APP_ID. Defaults to PLACEHOLDER_TEAMID when unset (dev builds);
# web-ci passes the real value from the APPLE_TEAM_ID secret as a build-arg.
ARG NEXT_PUBLIC_APPLE_TEAM_ID=PLACEHOLDER_TEAMID
ENV NEXT_PUBLIC_APPLE_TEAM_ID=$NEXT_PUBLIC_APPLE_TEAM_ID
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
# For the operator: makes a ready sign-in link (docs/RUNBOOKS.md, "Closed website").
COPY --from=build /app/sign-in-link.cjs ./

# The commit that the image is from, for /healthz. Last, so that the layers above stay in the cache.
ARG IOGRID_COMMIT=
ENV IOGRID_COMMIT=$IOGRID_COMMIT

USER iogrid
EXPOSE 3000
CMD ["node", "-r", "./settings-from-files.cjs", "-r", "./request-size.cjs", "server.js"]

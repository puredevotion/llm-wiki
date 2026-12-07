# syntax=docker/dockerfile:1
FROM node:22-bookworm-slim AS build
WORKDIR /app
COPY package.json package-lock.json ./
RUN npm ci --ignore-scripts
COPY tsconfig.json tsconfig.build.json ./
COPY src ./src
RUN npm run build && npm prune --omit=dev --ignore-scripts

FROM node:22-bookworm-slim
ENV NODE_ENV=production \
    WA_AUTH_DIR=/data/auth \
    WA_BRIDGE_HOST=0.0.0.0 \
    WA_BRIDGE_PORT=8787
WORKDIR /app
COPY --from=build --chown=node:node /app/node_modules ./node_modules
COPY --from=build --chown=node:node /app/dist ./dist
COPY --chown=node:node package.json ./
RUN mkdir -p /data/auth && chown -R node:node /data
USER node
VOLUME ["/data"]
EXPOSE 8787
# WA_BRIDGE_TOKEN must be provided. Reach the port only from the kbase pod (NetworkPolicy) or localhost.
CMD ["node", "dist/main.js"]

FROM node:24-alpine AS build
WORKDIR /web
# Dependencies first, so this layer is reused until the lock file changes.
COPY package.json package-lock.json ./
RUN npm ci
COPY . .
RUN npm run build

# "standalone" output (next.config.mjs) is a server plus only the packages it
# needs, so the final image carries no node_modules folder of its own.
FROM node:24-alpine
WORKDIR /web
# HOSTNAME: listen on every address of the container, not only its loopback.
ENV NODE_ENV=production HOSTNAME=0.0.0.0 PORT=3000
COPY --from=build /web/.next/standalone ./
COPY --from=build /web/.next/static ./.next/static
USER node
CMD ["node", "server.js"]

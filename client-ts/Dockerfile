# The Node demo service. There is no build step and no npm install: Node runs
# the TypeScript files as they are, and the client uses only what Node ships with.
FROM node:26-alpine
WORKDIR /app
# package.json says "type": "module", which is how Node reads these files.
COPY package.json ./
COPY src ./src
COPY demo ./demo
# Not root. In the pod the user ID is set to the agent's, see k8s/demo-node.yaml.
USER node
ENTRYPOINT ["node", "demo/server.ts"]

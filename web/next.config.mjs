export default {
  // Build a self-contained server for the Docker image (see Dockerfile).
  output: "standalone",
  // next dev otherwise writes an AGENTS.md of notes for coding assistants into this folder.
  agentRules: false,
  experimental: { agentUpgrade: false },
};

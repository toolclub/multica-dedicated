import { createMDX } from "fumadocs-mdx/next";

const withMDX = createMDX();

/** @type {import('next').NextConfig} */
const config = {
  reactStrictMode: true,
  ...(process.env.MULTICA_NEXT_BUILD_CPUS
    ? { experimental: { cpus: Number(process.env.MULTICA_NEXT_BUILD_CPUS) } }
    : {}),
  // Otherwise `next dev` writes a generic apps/docs/AGENTS.md; agent guidance
  // lives in the root AGENTS.md.
  agentRules: false,
  basePath: "/docs",
  // Static export: this deployment serves the docs from the web app's public
  // directory (/docs), so there is no second Node service to run. The legacy
  // redirects() are dropped — Next forbids them with output: "export".
  // Next dev serves these routes directly. The static export is served by
  // the web docs handler, which sets the same Vary header on its responses.
  async headers() {
    return [{ source: "/((?!_next|api)[^.]*)", headers: [{ key: "Vary", value: "Accept" }] }];
  },
  output: "export",
  trailingSlash: true,
  images: { unoptimized: true },
};

export default withMDX(config);

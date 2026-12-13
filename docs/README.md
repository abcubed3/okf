<p align="center">
  <img src="../logo.png" alt="OKF-go Logo" width="180" />
</p>

# OKF-go Documentation

Welcome to the detailed documentation for the Open Knowledge Format (OKF) Go tool suite.

This directory provides in-depth guides on using the `okf` CLI for various tasks, including harvesting metadata, assembling context for LLMs, and setting up proper authentication for cloud resources.

## Table of Contents

1. [Authentication Guide](authentication.md) - Learn how to authenticate with Google Cloud services like BigQuery and Cloud Spanner.
2. [Harvesting Data](harvesting.md) - Detailed examples of how to extract metadata from databases, Git repositories, and web pages.
3. [Context Assembly](assembly.md) - Learn how `okf` builds a knowledge graph from your OKF bundle and assembles deterministic context for AI agents.
4. [Model Context Protocol (MCP)](mcp.md) - Serve your OKF bundle to MCP clients over Standard I/O or Streamable HTTP.
5. [MCP Apps Interactive UI Plan](mcp-apps-plan.md) - Implementation plan for adding an `io.modelcontextprotocol/ui` interactive UI extension alongside `okf`'s MCP tools.
6. [Inspecting Bundles](inspect.md) - CLI reference for `okf inspect` summary metrics and metadata filtering.
7. [Marketplace Publishing Guide](MARKETPLACE_PUBLISHING.md) - Guide for publishing `okf lint` to GitHub Marketplace and GitLab CI Catalog.

---

**Tip:** Run `okf help` in your terminal for a quick reference of all available commands and flags.

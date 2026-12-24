# Changelog

## Unreleased · 开发预览

- Added CI for pull requests and pushes to main, covering both Go modules, configuration replay and offline evaluation.
- Added explicit YAML, environment and flag settings to `collect`, a source-aware configuration preview, and an in-memory replay provider.
- Added read-only incident replay with eleven fictional snapshots, ordered evidence and follow-up checks.
- Added a loopback HTTP service, task history, tracing and offline evaluation.
- Added opt-in experiments for model-assisted tool selection, retrieval and hypothesis review.
- Added an in-process Go SDK for offline diagnosis and a single-window metric provider interface.
- Added a standalone Go module demonstrating registration and replacement of simulated metric sources.

The SDK and CLI are in development. The monitoring examples use synthetic data. There is no tagged release yet. See the [roadmap](ROADMAP.md) for planned work.
